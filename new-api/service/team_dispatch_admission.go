package service

import (
	"context"
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// TeamDispatchEnvelope references server-frozen inputs; delivery is never an
// alternate source of model or workspace authority.
type TeamDispatchEnvelope struct {
	ProtocolVersion      int    `json:"protocol_version"`
	RunID                string `json:"run_id"`
	TaskID               string `json:"task_id"`
	ClientInstanceID     string `json:"client_instance_id"`
	SessionID            string `json:"session_id"`
	WorkspaceEpoch       string `json:"workspace_epoch"`
	RunVersion           int64  `json:"run_version"`
	WorkerEpoch          int64  `json:"worker_epoch"`
	TaskRevision         int64  `json:"task_revision"`
	RoleKey              string `json:"role_key"`
	Model                string `json:"model"`
	ReasoningEffort      string `json:"reasoning_effort"`
	BundleID             string `json:"bundle_id"`
	BundleDigest         string `json:"bundle_digest"`
	InputSnapshotID      string `json:"input_snapshot_id"`
	ConfigSnapshotDigest string `json:"config_snapshot_digest"`
	GoalAnchorDigest     string `json:"goal_anchor_digest"`
}

func taskDispatchPayload(prepared *VerifiedRoleBundle) ([]byte, error) {
	run, task := prepared.Run, prepared.Task
	return common.Marshal(TeamDispatchEnvelope{ProtocolVersion: 1, RunID: run.ID, TaskID: task.ID, ClientInstanceID: run.ClientInstanceID, SessionID: run.SessionID, WorkspaceEpoch: run.WorkspaceEpoch, RunVersion: run.Version, WorkerEpoch: run.WorkerEpoch, TaskRevision: task.Version, RoleKey: task.RoleKey, Model: task.Model, ReasoningEffort: task.ReasoningEffort, BundleID: prepared.Record.ID, BundleDigest: prepared.Record.Digest, InputSnapshotID: prepared.Record.InputSnapshotID, ConfigSnapshotDigest: run.ConfigSnapshotDigest, GoalAnchorDigest: run.GoalAnchorDigest})
}

// EnqueueTaskDispatch uses only verified server inputs. A caller payload, if
// present, asserts equality; it cannot override the role, model or context.
func (s TeamRunService) EnqueueTaskDispatch(ctx context.Context, owner TeamOwner, runID, taskID, clientID, dispatchKey string, payload []byte) (*model.TeamDispatchRecord, error) {
	run, err := s.Read(ctx, owner, runID)
	if err != nil {
		return nil, err
	}
	if run.ClientInstanceID != clientID || run.State != "running" {
		return nil, teamProtocolError("team_dispatch_binding_conflict", 409, "dispatch client does not match the run")
	}
	var task model.TeamTask
	if err = s.DB.WithContext(ctx).Where("id = ? AND run_id = ?", taskID, runID).First(&task).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, teamProtocolError("team_dispatch_not_found", 404, "dispatch task was not found")
		}
		return nil, err
	}
	if task.State != "ready" {
		return nil, teamProtocolError("team_task_not_ready", 409, "task is not ready for dispatch")
	}
	prepared, err := s.ReadRoleBundle(ctx, owner, runID, taskID)
	if err != nil {
		return nil, err
	}
	canonical, err := taskDispatchPayload(prepared)
	if err != nil {
		return nil, err
	}
	digest, err := dispatchDigest(canonical)
	if err != nil {
		return nil, err
	}
	if len(payload) > 0 {
		if len(payload) > 2*1024*1024 || common.ValidateJSONNoDuplicateObjectKeys(payload) != nil {
			return nil, teamProtocolError("team_dispatch_invalid", 400, "invalid dispatch assertion")
		}
		asserted, digestErr := dispatchDigest(payload)
		if digestErr != nil || asserted != digest {
			return nil, teamProtocolError("team_dispatch_binding_conflict", 409, "dispatch assertion does not match frozen role inputs")
		}
	}
	if dispatchKey == "" {
		dispatchKey = "task-" + digest
	}
	var admission *model.TeamDispatchRecord
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		lockedRun, err := lockTeamExecutionRun(tx, teamScopeKey(owner.UserID, owner.AnswerUserID), runID)
		if err != nil {
			return err
		}
		var lockedTask model.TeamTask
		if err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND run_id = ?", taskID, runID).First(&lockedTask).Error; err != nil {
			return err
		}
		if lockedRun.State != "running" || lockedRun.ClientInstanceID != clientID || lockedTask.State != "ready" {
			return teamProtocolError("team_dispatch_binding_conflict", 409, "dispatch assignment is no longer ready")
		}
		if err = prepared.ValidateLocked(tx, *lockedRun, lockedTask); err != nil {
			return err
		}
		if prepared.Bundle.Deadline <= time.Now().Unix() {
			return teamProtocolError("team_role_quote_expired", 409, "role execution quote or deadline has expired")
		}
		admission, err = (TeamDispatchService{DB: tx}).Enqueue(ctx, owner, TeamDispatchRequest{RunID: lockedRun.ID, TaskID: lockedTask.ID, SessionID: lockedRun.SessionID, DispatchKey: dispatchKey, WorkspaceEpoch: lockedRun.WorkspaceEpoch, RunVersion: lockedRun.Version, WorkerEpoch: lockedRun.WorkerEpoch, TaskRevision: lockedTask.Version, Payload: canonical})
		return err
	})
	return admission, err
}

// The caller holds the execution run lock. Generic dispatch storage cannot be
// used to bypass the coordinator's frozen bundle before obtaining a lease.
func validateTaskDispatchBundleTx(tx *gorm.DB, dispatchID string, prepared *VerifiedRoleBundle) error {
	canonical, err := taskDispatchPayload(prepared)
	if err != nil {
		return err
	}
	digest, err := dispatchDigest(canonical)
	if err != nil {
		return err
	}
	var row model.TeamDispatchRecord
	if err = tx.Where("id = ? AND owner_key = ? AND run_id = ? AND task_id = ?", dispatchID, prepared.Run.OwnerKey, prepared.Run.ID, prepared.Task.ID).First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return teamProtocolError("team_dispatch_binding_conflict", 409, "dispatch does not match frozen role inputs")
		}
		return err
	}
	actual, err := dispatchDigest([]byte(row.RequestJSON))
	if err != nil || actual != digest || row.RequestDigest != digest {
		return teamProtocolError("team_dispatch_binding_conflict", 409, "dispatch does not match frozen role inputs")
	}
	return nil
}

// requireTaskDispatchTx locks the admission row in the same transaction that
// creates the grant. Pending dispatches become leased exactly once; a stale
// owner/session/epoch/revision cannot be used to obtain a grant.
func requireTaskDispatchTx(tx *gorm.DB, owner TeamOwner, run model.TeamRun, task model.TeamTask, dispatchID string) error {
	if dispatchID == "" {
		if common.GetEnvOrDefaultBool("TEAM_EXECUTION_ENABLED", false) {
			return teamProtocolError("team_dispatch_required", 409, "a durable dispatch admission is required before issuing a grant")
		}
		return nil
	}
	ownerKey, err := dispatchOwner(owner)
	if err != nil {
		return err
	}
	dispatch, err := readTaskDispatchTx(tx.Clauses(clause.Locking{Strength: "UPDATE"}), ownerKey, run, task, dispatchID)
	if err != nil {
		return err
	}
	if dispatch.State == TeamDispatchPending {
		now := time.Now().Unix()
		priorRevision := dispatch.Revision
		dispatch.State = TeamDispatchLeased
		dispatch.Revision++
		dispatch.UpdatedAt = now
		updated := tx.Model(&model.TeamDispatchRecord{}).Where("id = ? AND revision = ? AND state = ?", dispatch.ID, priorRevision, TeamDispatchPending).Updates(map[string]any{"state": dispatch.State, "revision": dispatch.Revision, "updated_at": now})
		if updated.Error != nil {
			return updated.Error
		}
		if updated.RowsAffected != 1 {
			return teamProtocolError("team_dispatch_revision_conflict", 409, "dispatch admission changed before grant")
		}
		if err = appendDispatchEventTx(tx, dispatch, TeamDispatchLeased, map[string]any{"dispatch_id": dispatch.ID, "state": TeamDispatchLeased, "revision": dispatch.Revision}, now); err != nil {
			return err
		}
		if err = tx.Model(&model.TeamDispatchRecord{}).Where("id = ?", dispatch.ID).Updates(map[string]any{"event_sequence": dispatch.EventSequence, "updated_at": now}).Error; err != nil {
			return err
		}
	}
	return nil
}

// Read-only identity/state validation, shared with patrol fairness projection.
// The caller that issues a grant adds the dispatch lock and performs the lease.
func readTaskDispatchTx(tx *gorm.DB, ownerKey string, run model.TeamRun, task model.TeamTask, dispatchID string) (*model.TeamDispatchRecord, error) {
	var dispatch model.TeamDispatchRecord
	if err := tx.Where("id = ? AND owner_key = ? AND run_id = ? AND task_id = ? AND session_id = ? AND workspace_epoch = ? AND run_version = ? AND worker_epoch = ? AND task_revision = ?", dispatchID, ownerKey, run.ID, task.ID, run.SessionID, run.WorkspaceEpoch, run.Version, run.WorkerEpoch, task.Version).First(&dispatch).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, teamProtocolError("team_dispatch_binding_conflict", 409, "dispatch admission does not match the current task")
		}
		return nil, err
	}
	if dispatch.State != TeamDispatchPending && dispatch.State != TeamDispatchLeased {
		return nil, teamProtocolError("team_dispatch_state_conflict", 409, "dispatch admission is no longer executable")
	}
	return &dispatch, nil
}
