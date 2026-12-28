package controller

import (
	"context"
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

type teamDispatchPreparation struct {
	DispatchIDs []string                   `json:"dispatch_ids"`
	Deferred    []teamDispatchPrepareError `json:"deferred"`
}

type teamDispatchPrepareError struct {
	TaskID string `json:"task_id"`
	Code   string `json:"code"`
}

// A committed plan must be visible in the durable inbox before the client
// journals its first grant request. This authenticated control operation only
// freezes inputs and queues delivery: it grants no authority, sends no model
// request, and consumes no assistant expert-help slot. Patrol admission uses
// its separate rolling-hour limit before the first delivery is queued.
// Read-only run/status/watch handlers never call it.
func prepareTeamReadyDispatches(c *gin.Context, runID string) (*teamDispatchPreparation, error) {
	result := &teamDispatchPreparation{DispatchIDs: []string{}, Deferred: []teamDispatchPrepareError{}}
	if !common.GetEnvOrDefaultBool("TEAM_EXECUTION_ENABLED", false) {
		return result, nil
	}
	owner := teamRuntimeOwner(c)
	// Persist only stable preparation failure codes, once per solicited pass.
	// Diagnosis must not change the original response or turn up to 33 failures
	// into 33 independent waits on storage. No model/network work runs here.
	var blocked []service.TeamReadyDispatchBlock
	defer func() {
		if len(blocked) == 0 {
			return
		}
		observe, cancel := context.WithTimeout(context.WithoutCancel(c.Request.Context()), time.Second)
		defer cancel()
		if recordErr := (service.TeamWaitService{DB: model.DB}).RecordReadyDispatchBlocks(observe, owner, runID, blocked); recordErr != nil {
			common.SysError("team_ready_block_observation_deferred run=" + runID)
		}
	}()
	s := teamRuntimeRunService(c.Request.Context())
	run, err := s.Read(c.Request.Context(), owner, runID)
	if err != nil {
		return result, err
	}
	if run.State != "running" {
		return result, nil
	}
	recordBlock := func(task model.TeamTask, code string) {
		blocked = append(blocked, service.TeamReadyDispatchBlock{
			TaskID: task.ID, Code: code, RunVersion: run.Version,
			WorkerEpoch: run.WorkerEpoch, TaskRevision: task.Version,
			SessionID: run.SessionID, WorkspaceEpoch: run.WorkspaceEpoch,
		})
	}
	// Only authenticated control may replace an unsent, stale patrol. The
	// service preserves the original hourly audit and admission count; GET
	// remains observational and already issued work is never replayed here.
	if err = s.RefreshTeamPatrolReservation(c.Request.Context(), owner, run.ID, run.ClientInstanceID, func(modelName string) error {
		return service.ValidateTeamModelToken(c, modelName)
	}); err != nil {
		var protocol *dto.TeamProtocolError
		if !errors.As(err, &protocol) || protocol.Code != "team_model_access_denied" {
			return result, err
		}
		// Losing access to the expert cannot withhold ordinary permitted work.
		result.Deferred = append(result.Deferred, teamDispatchPrepareError{Code: protocol.Code})
	}
	var tasks []model.TeamTask
	// Accepted plans have at most 32 tasks. Include an admitted patrol while
	// bounding one solicited pass; repeated passes use the same dispatch key.
	if err = model.DB.WithContext(c.Request.Context()).Where("run_id = ? AND plan_version = ? AND worker_epoch = ? AND state = ?", run.ID, run.Version, run.WorkerEpoch, "ready").Order("CASE WHEN purpose = 'goal_patrol' THEN 0 ELSE 1 END").Order("created_at, id").Limit(33).Find(&tasks).Error; err != nil {
		return result, err
	}
	// GET projects patrol reservations without persisting tasks. Inbox clients
	// cannot request a grant until a dispatch exists, so this authenticated
	// control pass must admit the eligible reservation before preparing it.
	patrolTasks, err := s.PendingTeamPatrolTasks(c.Request.Context(), owner, run.ID, func(modelName string) error {
		return service.ValidateTeamModelToken(c, modelName)
	})
	if err != nil {
		return result, err
	}
	if len(patrolTasks) != 0 {
		if run.PatrolOrdinaryYieldPending {
			// Existing admitted patrol rows are already first above. Only a new
			// reservation yields while ordinary preparation tries to form a real
			// executable opportunity; missing/denied inputs cannot starve patrol.
			tasks = append(tasks, patrolTasks[0])
		} else {
			tasks = append(patrolTasks[:1], tasks...)
		}
	}
	needsGapProgress := false
	for _, task := range tasks {
		if err = c.Request.Context().Err(); err != nil {
			return result, err
		}
		// Recheck token access even for an already frozen bundle. Its existence
		// does not authorize a different token to queue this role.
		err = service.ValidateTeamModelToken(c, task.Model)
		var patrol *model.TeamGoalPatrolReport
		if err == nil && task.Purpose == "goal_patrol" {
			patrol, err = s.AdmitTeamPatrolReservation(c.Request.Context(), owner, run.ID, task.ID, run.ClientInstanceID, func(modelName string) error {
				return service.ValidateTeamModelToken(c, modelName)
			})
		}
		if err == nil {
			err = PrepareTeamRoleBundle(c, run.ID, task.ID)
		}
		if err == nil && patrol != nil {
			err = s.BindTeamGoalPatrolExpertTask(c.Request.Context(), owner, run.ID, patrol.ID, task.ID)
		}
		if err == nil {
			var dispatch *model.TeamDispatchRecord
			dispatch, err = s.EnqueueTaskDispatch(c.Request.Context(), owner, run.ID, task.ID, run.ClientInstanceID, "", nil)
			if err == nil {
				result.DispatchIDs = append(result.DispatchIDs, dispatch.ID)
				if task.Purpose == "goal_patrol" {
					// An admitted patrol owns this idle boundary. Issuing the
					// finalizer first would make it wait for the patrol while
					// its active grant prevents that patrol from starting.
					return result, nil
				}
				if run.PatrolOrdinaryYieldPending {
					opportunity, checkErr := s.HasTeamPatrolOrdinaryOpportunity(c.Request.Context(), owner, run.ID, func(modelName string) error {
						return service.ValidateTeamModelToken(c, modelName)
					})
					if checkErr != nil {
						return result, checkErr
					}
					if opportunity {
						return result, nil
					}
				}
				continue
			}
		}
		if patrol != nil {
			// Failed preparation must not strand an unissued patrol as ready
			// and block ordinary project completion. Cleanup refuses any grant
			// or model step that might already be in use, and retains the hourly
			// admission history rather than refunding a retry slot.
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(c.Request.Context()), 5*time.Second)
			cleanupErr := s.AbandonUnsentTeamPatrolAdmission(cleanup, owner, run.ID, task.ID)
			cancel()
			if cleanupErr != nil {
				common.SysError("team patrol preparation cleanup deferred run=" + run.ID + ": " + cleanupErr.Error())
			}
		}
		var protocol *dto.TeamProtocolError
		if !errors.As(err, &protocol) {
			recordBlock(task, "team_storage_unavailable")
			return result, err
		}
		recordBlock(task, protocol.Code)
		result.Deferred = append(result.Deferred, teamDispatchPrepareError{TaskID: task.ID, Code: protocol.Code})
		needsGapProgress = needsGapProgress || protocol.Code == "team_task_not_ready"
	}
	if needsGapProgress {
		// Bundle preparation can register missing inputs. Give those gaps to
		// the existing assistant coordinator rather than stranding ready work.
		if _, err = advanceTeamGapCoordinator(c, run.ID); err != nil {
			return result, err
		}
	}
	return result, nil
}
