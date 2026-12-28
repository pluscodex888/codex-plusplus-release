package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const teamTaskReadyPolicy = "team-task-ready/v1"

type teamTaskReadySource struct{ Kind, ID, TaskID, ReceiptID string }

// Gate-off hot paths do not query, write or require the new fact table. Call
// only inside the original transaction, after all state-changing continuation
// logic. This helper deliberately does not allocate a TeamRunEvent sequence.
func recordTeamTaskReadyTx(tx *gorm.DB, run model.TeamRun, task model.TeamTask, source teamTaskReadySource) error {
	if !common.GetEnvOrDefaultBool("TEAM_WAIT_SUPERVISOR_ENABLED", false) {
		return nil
	}
	if task.State != "ready" || task.RunID != run.ID || task.PlanVersion != run.Version || task.WorkerEpoch != run.WorkerEpoch || source.Kind == "" || source.ID == "" {
		return errors.New("invalid task ready fact scope")
	}
	row := model.TeamTaskReadyFact{OwnerKey: run.OwnerKey, UserID: run.UserID, AnswerUserID: run.AnswerUserID, RunID: run.ID, TaskID: task.ID, RunVersion: task.PlanVersion, TaskRevision: task.Version, WorkerEpoch: task.WorkerEpoch, SessionID: run.SessionID, WorkspaceEpoch: run.WorkspaceEpoch, PolicyVersion: teamTaskReadyPolicy, ReadyAt: time.Now().Unix(), SourceKind: source.Kind, SourceID: source.ID, SourceTaskID: source.TaskID, ReceiptID: source.ReceiptID}
	return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error
}

func recordTeamPlanReadyTx(tx *gorm.DB, run model.TeamRun, tasks []model.TeamTask, candidateID, receiptID string) error {
	if !common.GetEnvOrDefaultBool("TEAM_WAIT_SUPERVISOR_ENABLED", false) {
		return nil
	}
	ids := make([]string, 0, len(tasks))
	for _, task := range tasks {
		ids = append(ids, task.ID)
	}
	if len(ids) == 0 {
		return nil
	}
	var ready []model.TeamTask
	if err := tx.Where("run_id = ? AND id IN ? AND state = ? AND plan_version = ? AND worker_epoch = ?", run.ID, ids, "ready", run.Version, run.WorkerEpoch).Find(&ready).Error; err != nil {
		return err
	}
	for _, task := range ready {
		if err := recordTeamTaskReadyTx(tx, run, task, teamTaskReadySource{Kind: "accepted_plan", ID: candidateID, ReceiptID: receiptID}); err != nil {
			return err
		}
	}
	return nil
}

type TeamReadyDispatchBlock struct {
	TaskID         string
	Code           string
	RunVersion     int64
	WorkerEpoch    int64
	TaskRevision   int64
	SessionID      string
	WorkspaceEpoch string
}

// RecordReadyDispatchBlocks records one bounded batch of actual preparation
// rejections. The caller keeps its original response. Codes are retained as
// historical observations; a code is not a new current authorization decision.
func (s TeamWaitService) RecordReadyDispatchBlocks(ctx context.Context, owner TeamOwner, runID string, blocks []TeamReadyDispatchBlock) error {
	if !common.GetEnvOrDefaultBool("TEAM_WAIT_SUPERVISOR_ENABLED", false) || len(blocks) == 0 {
		return nil
	}
	if s.DB == nil {
		return errors.New("team ready observation database is required")
	}
	work, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	if len(blocks) > 33 {
		blocks = blocks[:33]
	}
	ownerKey, err := dispatchOwner(owner)
	if err != nil {
		return err
	}
	var run model.TeamRun
	if err = s.DB.WithContext(work).Where("id = ? AND owner_key = ? AND user_id = ? AND answer_user_id = ?", runID, ownerKey, owner.UserID, owner.AnswerUserID).First(&run).Error; err != nil {
		return err
	}
	ids := make([]string, 0, len(blocks))
	observations := map[string]TeamReadyDispatchBlock{}
	for _, block := range blocks {
		if !validTeamIdentifier(block.TaskID) {
			continue
		}
		if !validTeamIdentifier(block.Code) {
			block.Code = "team_storage_unavailable"
		}
		ids = append(ids, block.TaskID)
		observations[block.TaskID] = block
	}
	if len(ids) == 0 {
		return nil
	}
	var facts []model.TeamTaskReadyFact
	if err = s.DB.WithContext(work).Where("owner_key = ? AND run_id = ? AND task_id IN ? AND run_version = ? AND worker_epoch = ? AND workspace_epoch = ? AND session_id = ?", ownerKey, runID, ids, run.Version, run.WorkerEpoch, run.WorkspaceEpoch, run.SessionID).Where("EXISTS (SELECT 1 FROM team_tasks current_task WHERE current_task.id = team_task_ready_facts.task_id AND current_task.run_id = team_task_ready_facts.run_id AND current_task.version = team_task_ready_facts.task_revision AND current_task.plan_version = team_task_ready_facts.run_version AND current_task.worker_epoch = team_task_ready_facts.worker_epoch)").Limit(33).Find(&facts).Error; err != nil {
		return err
	}
	var tasks []model.TeamTask
	if err = s.DB.WithContext(work).Select("id,plan_version,worker_epoch,version").Where("run_id = ? AND id IN ?", runID, ids).Find(&tasks).Error; err != nil {
		return err
	}
	current := map[string]model.TeamTask{}
	for _, task := range tasks {
		current[task.ID] = task
	}
	now := s.now().Unix()
	for _, fact := range facts {
		block, ok := observations[fact.TaskID]
		task, present := current[fact.TaskID]
		if !ok || !present || block.RunVersion != fact.RunVersion || block.WorkerEpoch != fact.WorkerEpoch || block.TaskRevision != fact.TaskRevision || block.SessionID != fact.SessionID || block.WorkspaceEpoch != fact.WorkspaceEpoch || task.Version != fact.TaskRevision || task.PlanVersion != fact.RunVersion || task.WorkerEpoch != fact.WorkerEpoch {
			continue
		}
		row := teamReadyWaitRecord(fact, now)
		if err = s.DB.WithContext(work).Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error; err != nil {
			return err
		}
		if err = s.DB.WithContext(work).Model(&model.TeamWaitRecord{}).Where("id = ? AND state <> ?", row.ID, "resolved").Updates(map[string]any{"last_block_code": block.Code, "last_block_at": now}).Error; err != nil {
			return err
		}
	}
	return nil
}

func teamReadyWaitRecord(fact model.TeamTaskReadyFact, now int64) model.TeamWaitRecord {
	run := model.TeamRun{ID: fact.RunID, OwnerKey: fact.OwnerKey, UserID: fact.UserID, AnswerUserID: fact.AnswerUserID, SessionID: fact.SessionID, WorkspaceEpoch: fact.WorkspaceEpoch, Version: fact.RunVersion, WorkerEpoch: fact.WorkerEpoch}
	row := teamWaitBase(run, "task_ready_dispatch", fact.TaskID, now)
	row.ID = teamScopeKey(TeamWaitPolicyVersion, "task-ready", fact.ID)
	row.ReadyFactID = fact.ID
	row.TaskRevision = fact.TaskRevision
	row.SourceKind, row.SourceID, row.SourceTaskID, row.SourceReceiptID = fact.SourceKind, fact.SourceID, fact.SourceTaskID, fact.ReceiptID
	row.StartedAt, row.DeadlineAt, row.NextCheckAt = fact.ReadyAt, fact.ReadyAt+60, now
	row.EvidenceRef = fmt.Sprintf("team-task-ready:%d", fact.ID)
	row.ReasonCode = "ready_dispatch_unconfirmed"
	row.NextAction = "verify_original_dispatch_and_unchecked_gates"
	return row
}

func (s TeamWaitService) observeReadyFact(db *gorm.DB, fact model.TeamTaskReadyFact, now int64) error {
	row := teamReadyWaitRecord(fact, now)
	return db.Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error
}

func (s TeamWaitService) refreshReadyDispatch(db *gorm.DB, row model.TeamWaitRecord, now int64) error {
	var fact model.TeamTaskReadyFact
	if err := db.First(&fact, "id = ? AND owner_key = ? AND run_id = ?", row.ReadyFactID, row.OwnerKey, row.RunID).Error; err != nil {
		return err
	}
	state, reason, nextAction, evidence, resolved := "pending", "ready_dispatch_unconfirmed", "verify_original_dispatch_and_unchecked_gates", row.EvidenceRef, int64(0)
	if now >= row.DeadlineAt {
		state = "overdue"
	}
	var run model.TeamRun
	runErr := db.Select("id,owner_key,user_id,answer_user_id,version,worker_epoch,workspace_epoch,session_id,state").Where("id = ? AND owner_key = ? AND user_id = ? AND answer_user_id = ?", fact.RunID, fact.OwnerKey, fact.UserID, fact.AnswerUserID).First(&run).Error
	if runErr != nil && !errors.Is(runErr, gorm.ErrRecordNotFound) {
		return runErr
	}
	if errors.Is(runErr, gorm.ErrRecordNotFound) {
		state, reason = "unknown", "ready_source_unavailable"
	} else if run.Version != fact.RunVersion || run.WorkerEpoch != fact.WorkerEpoch || run.WorkspaceEpoch != fact.WorkspaceEpoch || run.SessionID != fact.SessionID {
		state, reason = "unknown", "ready_scope_changed"
	} else {
		var dispatch model.TeamDispatchRecord
		err := db.Select("id,state,created_at").Where("owner_key = ? AND user_id = ? AND answer_user_id = ? AND run_id = ? AND task_id = ? AND session_id = ? AND workspace_epoch = ? AND run_version = ? AND worker_epoch = ? AND task_revision = ?", fact.OwnerKey, fact.UserID, fact.AnswerUserID, fact.RunID, fact.TaskID, fact.SessionID, fact.WorkspaceEpoch, fact.RunVersion, fact.WorkerEpoch, fact.TaskRevision).Order("created_at,id").First(&dispatch).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if err == nil {
			state, reason, nextAction, evidence, resolved = "resolved", "original_dispatch_queue_observed", "observe_original_dispatch_execution", "team-dispatch:"+dispatch.ID, dispatch.CreatedAt
		} else {
			var task model.TeamTask
			err = db.Select("id,state,plan_version,worker_epoch,version").First(&task, "id = ? AND run_id = ?", fact.TaskID, fact.RunID).Error
			if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
			if errors.Is(err, gorm.ErrRecordNotFound) {
				state, reason = "unknown", "ready_task_unavailable"
			} else if task.PlanVersion != fact.RunVersion || task.WorkerEpoch != fact.WorkerEpoch || task.Version != fact.TaskRevision {
				state, reason = "unknown", "ready_scope_changed"
			} else if task.State != "ready" {
				reason = "ready_task_state_changed"
				nextAction = "reconcile_original_task_state_without_redispatch"
			}
			if state != "unknown" && run.State != "running" {
				reason = "ready_run_not_running"
				nextAction = "reconcile_original_run_control_state"
			}
		}
	}
	next := now + 15
	if state == "resolved" {
		next = 0
	}
	return db.Model(&model.TeamWaitRecord{}).Where("id = ? AND revision = ?", row.ID, row.Revision).Updates(map[string]any{"state": state, "reason_code": reason, "next_action": nextAction, "evidence_ref": evidence, "resolved_at": resolved, "observed_at": now, "next_check_at": next, "revision": row.Revision + 1}).Error
}
