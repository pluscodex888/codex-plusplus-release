package service

import (
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// All lifecycle callers already hold the run lock. Dispatch locks must follow
// it so admission, event allocation and business-state commits stay ordered.
func advanceTeamDispatchTx(tx *gorm.DB, run model.TeamRun, task model.TeamTask, grant model.TeamGrant, state, errorCode string, result any) error {
	if grant.DispatchID == "" {
		return nil // Historical grants retain the gate-off behavior.
	}
	var row model.TeamDispatchRecord
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", grant.DispatchID).First(&row).Error; err != nil {
		return err
	}
	// Semantic acceptance can authorize an original assignment after a context
	// continuation. Bind to that task/grant, not the newer coordinator epoch.
	if row.OwnerKey != run.OwnerKey || row.UserID != run.UserID || row.AnswerUserID != run.AnswerUserID || row.RunID != run.ID || row.TaskID != task.ID || task.RunID != run.ID || grant.RunID != run.ID || grant.TaskID != task.ID || row.SessionID != run.SessionID || row.WorkspaceEpoch != run.WorkspaceEpoch || row.RunVersion != task.PlanVersion || row.WorkerEpoch != task.WorkerEpoch || row.RunVersion != grant.RunVersion || row.WorkerEpoch != grant.WorkerEpoch || row.TaskRevision != task.Version-1 {
		return teamProtocolError("team_dispatch_binding_conflict", 409, "dispatch does not match the recorded assignment")
	}
	return writeTeamDispatchLifecycleTx(tx, &row, state, errorCode, result)
}

func writeTeamDispatchLifecycleTx(tx *gorm.DB, row *model.TeamDispatchRecord, state, errorCode string, result any) error {
	if row.State == state {
		return nil
	}
	if !dispatchStateTransitionAllowed(row.State, state) {
		return teamProtocolError("team_dispatch_state_conflict", 409, "dispatch does not allow this business transition")
	}
	if state == TeamDispatchFailed && errorCode == "" || state != TeamDispatchFailed && errorCode != "" {
		return teamProtocolError("team_dispatch_invalid", 409, "dispatch failure requires its recorded error code")
	}
	resultJSON, digest := "", ""
	if result != nil {
		body, err := common.Marshal(result)
		if err != nil {
			return err
		}
		resultJSON = string(body)
		digest, err = dispatchDigest(body)
		if err != nil {
			return err
		}
	}
	priorState, revision, now := row.State, row.Revision, time.Now().Unix()
	changed := tx.Model(&model.TeamDispatchRecord{}).Where("id = ? AND revision = ? AND state = ?", row.ID, revision, priorState).Updates(map[string]any{"state": state, "revision": revision + 1, "result_json": resultJSON, "result_digest": digest, "error_code": errorCode, "updated_at": now})
	if changed.Error != nil {
		return changed.Error
	}
	if changed.RowsAffected != 1 {
		return teamProtocolError("team_dispatch_revision_conflict", 409, "dispatch changed before its business transition")
	}
	row.State, row.Revision, row.UpdatedAt = state, revision+1, now
	row.ResultJSON, row.ResultDigest, row.ErrorCode = model.TeamDocument(resultJSON), digest, errorCode
	if err := appendDispatchEventTx(tx, row, state, map[string]any{"dispatch_id": row.ID, "state": state, "revision": row.Revision, "result_digest": digest, "error_code": errorCode}, now); err != nil {
		return err
	}
	return tx.Model(&model.TeamDispatchRecord{}).Where("id = ?", row.ID).Update("event_sequence", row.EventSequence).Error
}

// The business caller has already validated semantic acceptance and updated
// the task in this transaction. A model terminal or local role ACK is not enough.
func succeedTeamTaskDispatchTx(tx *gorm.DB, run model.TeamRun, taskID string, result any) error {
	var grants []model.TeamGrant
	if err := tx.Where("run_id = ? AND task_id = ? AND dispatch_id <> ?", run.ID, taskID, "").Order("id").Find(&grants).Error; err != nil {
		return err
	}
	if len(grants) == 0 {
		return nil
	}
	var task model.TeamTask
	if err := tx.Where("id = ? AND run_id = ? AND state = ?", taskID, run.ID, "succeeded").First(&task).Error; err != nil {
		return err
	}
	for _, grant := range grants {
		if err := advanceTeamDispatchTx(tx, run, task, grant, TeamDispatchSucceeded, "", result); err != nil {
			return err
		}
	}
	return nil
}

// Only call after operation quiescence has been proved and tasks were actually
// canceled. Expiry, cancellation requests, and unknown effects are not proof.
func cancelTeamQuiescedDispatchesTx(tx *gorm.DB, run model.TeamRun, taskIDs ...string) error {
	tasks := tx.Model(&model.TeamTask{}).Select("id").Where("run_id = ? AND state = ?", run.ID, "canceled")
	if len(taskIDs) > 0 {
		tasks = tasks.Where("id IN ?", taskIDs)
	}
	var rows []model.TeamDispatchRecord
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("owner_key = ? AND user_id = ? AND answer_user_id = ? AND run_id = ? AND session_id = ? AND workspace_epoch = ? AND task_id IN (?) AND state IN ?", run.OwnerKey, run.UserID, run.AnswerUserID, run.ID, run.SessionID, run.WorkspaceEpoch, tasks, []string{TeamDispatchPending, TeamDispatchLeased, TeamDispatchSent}).Order("id").Find(&rows).Error; err != nil {
		return err
	}
	for i := range rows {
		if err := writeTeamDispatchLifecycleTx(tx, &rows[i], TeamDispatchCanceled, "", map[string]any{"task_id": rows[i].TaskID, "operation_quiescence_confirmed": true}); err != nil {
			return err
		}
	}
	return nil
}

// The caller proved this assignment has no grant or model step. Admission can
// fail without ever leasing a dispatch; pending -> canceled preserves that fact.
func cancelTeamUnissuedDispatchesTx(tx *gorm.DB, run model.TeamRun, task model.TeamTask, reason string) error {
	var rows []model.TeamDispatchRecord
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("owner_key = ? AND user_id = ? AND answer_user_id = ? AND run_id = ? AND task_id = ? AND session_id = ? AND workspace_epoch = ? AND run_version = ? AND worker_epoch = ? AND task_revision = ? AND state = ?", run.OwnerKey, run.UserID, run.AnswerUserID, run.ID, task.ID, run.SessionID, run.WorkspaceEpoch, task.PlanVersion, task.WorkerEpoch, task.Version, TeamDispatchPending).Order("id").Find(&rows).Error; err != nil {
		return err
	}
	for i := range rows {
		if err := writeTeamDispatchLifecycleTx(tx, &rows[i], TeamDispatchCanceled, "", map[string]any{"task_id": task.ID, "reason": reason, "grant_never_issued": true}); err != nil {
			return err
		}
	}
	return nil
}
