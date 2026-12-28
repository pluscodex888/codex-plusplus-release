package service

import (
	"errors"
	"fmt"

	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

const teamTaskBudgetWait = "task_budget_decision"

// The identity excludes request keys and observation times: another denied
// request is the same unmet obligation, not another model attempt or check.
func teamTaskBudgetFingerprint(run model.TeamRun, task model.TeamTask) string {
	return teamScopeKey(teamTaskBudgetWait, run.OwnerKey, run.ID, run.SessionID,
		run.WorkspaceEpoch, run.Version, run.WorkerEpoch, task.ID, task.Version,
		task.StartedModelSteps, task.MaxModelSteps)
}

func teamTaskBudgetCheckDelay(revision int64) int64 {
	delay := int64(60)
	for n := int64(1); n < revision && delay < 3600; n++ {
		delay = min(delay*2, int64(3600))
	}
	return delay
}

// Called only after the ordinary grant, owner, request, scope and accounting
// checks, while holding the run lock. No execution record is created here.
func recordTeamTaskBudgetWait(tx *gorm.DB, run *model.TeamRun, task model.TeamTask, now int64) error {
	fingerprint := teamTaskBudgetFingerprint(*run, task)
	row := teamWaitBase(*run, teamTaskBudgetWait, task.ID, now)
	row.ID = teamScopeKey(row.ID, fingerprint)
	var prior model.TeamWaitRecord
	err := tx.First(&prior, "id = ?", row.ID).Error
	if err == nil {
		// Revision belongs exclusively to actual due checks for this kind.
		// Repeated denials cannot inflate check_count or move next_check_at.
		return tx.Model(&model.TeamWaitRecord{}).Where("id = ? AND last_block_at < ?", row.ID, now).Update("last_block_at", now).Error
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	var step model.TeamModelStep
	if err := tx.Select("id,state,response_digest,sequence").Where("run_id = ? AND task_id = ?", run.ID, task.ID).Order("sequence DESC").Limit(1).Find(&step).Error; err != nil {
		return err
	}
	var operation model.TeamToolOperation
	if err := tx.Select("id,state,result_digest,updated_at").Where("run_id = ? AND task_id = ?", run.ID, task.ID).Order("updated_at DESC,id DESC").Limit(1).Find(&operation).Error; err != nil {
		return err
	}
	payload := map[string]any{
		"schema": "team-task-budget-decision/v1", "failure_fingerprint": fingerprint,
		"task_id": task.ID, "task_revision": task.Version, "task_used": task.StartedModelSteps, "task_max": task.MaxModelSteps,
		"run_used": run.StartedModelSteps, "run_max": run.MaxModelSteps, "run_remaining": max(0, run.MaxModelSteps-run.StartedModelSteps),
		"settled_quota": run.SettledQuota, "reserved_quota": run.ReservedQuota,
		"checkpoint_sequence": run.EventSequence, "context_receipt_id": run.InputSnapshotID, "task_result_digest": task.ResultDigest,
		"model_step_id": step.ID, "model_step_state": step.State, "model_result_digest": step.ResponseDigest,
		"operation_id": operation.ID, "operation_state": operation.State, "operation_result_digest": operation.ResultDigest,
		"responsible_role": model.TeamRoleAssistant, "state": "deferred", "reason": "requires_budget_decision", "authorization": "none",
	}
	if err := appendTeamRunEvent(tx, run, "task.budget_deferred", payload); err != nil {
		return err
	}
	var event model.TeamRunEvent
	if err := tx.Select("id").Where("run_id = ? AND sequence = ? AND kind = ?", run.ID, run.EventSequence, "task.budget_deferred").First(&event).Error; err != nil {
		return err
	}
	row.SourceEventID, row.EvidenceRef = event.ID, fmt.Sprintf("team-run-event:%d", event.ID)
	row.TaskRevision, row.SourceTaskID, row.SourceReceiptID = task.Version, task.ID, run.InputSnapshotID
	row.SourceKind, row.SourceID = "task_budget_failure_fingerprint", fingerprint
	row.State, row.ReasonCode, row.NextAction = "deferred", "requires_budget_decision", "requires_budget_decision"
	row.LastBlockCode, row.LastBlockAt = "team_budget_exhausted", now
	row.StartedAt, row.NextCheckAt = now, now+teamTaskBudgetCheckDelay(row.Revision)
	// There is no invented whole-run deadline; the next observation is bounded.
	return tx.Create(&row).Error
}

// Refresh only observes the original scope. Budget changes are not permission
// to retry a role; the assistant still owns the unresolved allocation decision.
func (s TeamWaitService) refreshTaskBudget(db *gorm.DB, row model.TeamWaitRecord, now int64) error {
	if row.Kind != teamTaskBudgetWait || row.State != "deferred" || row.NextCheckAt > now {
		return nil
	}
	state, reason, action := "deferred", "requires_budget_decision", "requires_budget_decision"
	next := now + teamTaskBudgetCheckDelay(row.Revision+1)
	var run model.TeamRun
	err := db.Where("id = ? AND owner_key = ? AND user_id = ? AND answer_user_id = ?", row.RunID, row.OwnerKey, row.UserID, row.AnswerUserID).First(&run).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		reason, action = "budget_source_unavailable", "restore_original_budget_evidence"
	} else if run.State != "running" || run.SessionID != row.SessionID || run.WorkspaceEpoch != row.WorkspaceEpoch || run.Version != row.RunVersion || run.WorkerEpoch != row.WorkerEpoch {
		state, reason, action, next = "superseded", "budget_scope_or_control_changed", "read_current_authorized_run", 0
	} else {
		var task model.TeamTask
		err = db.Where("id = ? AND run_id = ?", row.SubjectID, run.ID).First(&task).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if errors.Is(err, gorm.ErrRecordNotFound) {
			reason, action = "budget_source_unavailable", "restore_original_budget_evidence"
		} else if task.Version != row.TaskRevision || task.PlanVersion != row.RunVersion || task.WorkerEpoch != row.WorkerEpoch || task.State != "running" {
			state, reason, action, next = "superseded", "budget_task_assignment_changed", "read_current_authorized_run", 0
		} else if teamTaskBudgetFingerprint(run, task) != row.SourceID {
			reason, action = "budget_state_changed_requires_review", "review_original_budget_decision"
		}
	}
	// CAS ensures two observers cannot count the same scheduled check twice.
	return db.Model(&model.TeamWaitRecord{}).Where("id = ? AND revision = ? AND state = ? AND next_check_at <= ?", row.ID, row.Revision, "deferred", now).Updates(map[string]any{
		"state": state, "reason_code": reason, "next_action": action, "observed_at": now,
		"next_check_at": next, "revision": row.Revision + 1,
	}).Error
}
