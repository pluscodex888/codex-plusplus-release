package service

import (
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

// Called by the trusted relay settlement under the original run lock. A local
// send intent, idle activity, or HTTP failure alone cannot close a queue slot.
func closeTeamFlowNotSentQueue(tx *gorm.DB, run model.TeamRun, check model.TeamGoalPatrolCheck, step model.TeamModelStep) error {
	if step.State != "failed" || step.SentAt != 0 || step.BillingConfirmed == nil || !*step.BillingConfirmed || step.ActualQuota != 0 || step.ReservedQuota != 0 {
		return nil
	}
	var count int64
	if err := teamFlowTupleQuery(tx, run).Where("c.id = ? AND s.id = ?", check.ID, step.ID).Count(&count).Error; err != nil {
		return err
	}
	if count != 1 {
		return nil
	}
	if err := tx.Model(&model.TeamRoleRelayAttempt{}).Where("id = ? AND run_id = ? AND claim_id <> ? AND wire_digest = ? AND wire_protocol = ?", step.ID, run.ID, "", "", "").Count(&count).Error; err != nil {
		return err
	}
	if count != 1 {
		if check.ReasonCode != teamIdleBeforeReserve {
			return nil
		}
		if err := tx.Model(&model.TeamRoleRelayAttempt{}).Where("id = ?", step.ID).Count(&count).Error; err != nil {
			return err
		}
		if count != 0 {
			return nil
		}
	}
	if err := tx.Model(&model.TeamToolOperation{}).Where("run_id = ? AND task_id = ?", run.ID, step.TaskID).Count(&count).Error; err != nil {
		return err
	}
	if count != 0 {
		return nil
	}
	var task model.TeamTask
	if err := tx.Where("id = ? AND run_id = ?", step.TaskID, run.ID).First(&task).Error; err != nil {
		return err
	}
	var grant model.TeamGrant
	if err := tx.Where("id = ? AND run_id = ? AND task_id = ? AND flow_check_id = ? AND dispatch_id = ?", step.GrantID, run.ID, task.ID, check.ID, check.OriginalDispatchID).First(&grant).Error; err != nil {
		return err
	}
	if err := tx.Model(&task).Where("state = ?", "running").Updates(map[string]any{"state": "failed", "next_action": "none", "waiting_reason": "flow_not_sent_settled", "next_check_at": 0, "updated_at": step.UpdatedAt}).Error; err != nil {
		return err
	}
	if err := tx.Model(&grant).Where("state = ?", "active").Update("state", "revoked").Error; err != nil {
		return err
	}
	// Historical settlement cannot mutate an active successor's identity.
	originalRun := run
	originalRun.Version, originalRun.WorkerEpoch = check.RunVersion, check.WorkerEpoch
	originalRun.SessionID, originalRun.WorkspaceEpoch = check.SessionID, check.WorkspaceEpoch
	if err := advanceTeamDispatchTx(tx, originalRun, task, grant, TeamDispatchFailed, "team_flow_not_sent_settled", map[string]any{"check_id": check.ID, "model_step_id": step.ID, "sent": false, "actual_quota": 0}); err != nil {
		return err
	}
	if check.Kind != TeamExpertFlowCheck {
		return nil // An assistant check never settles its sibling expert.
	}
	// Update the exact original execution row, even when a newer attempt is
	// active. Keep all frozen inputs, review episodes, counters and timing.
	target := tx.Model(&model.TeamGoalPatrolReport{}).Where("id = ? AND owner_key = ? AND run_id = ?", check.ReportID, run.OwnerKey, run.ID)
	if check.AttemptID != "" {
		target = tx.Model(&model.TeamGoalPatrolAttempt{}).Where("id = ? AND report_id = ?", check.AttemptID, check.ReportID)
	}
	return target.Where("expert_state = ? AND expert_task_id = ? AND expert_model_step_id = ?", "pending", task.ID, step.ID).Updates(map[string]any{"expert_state": "failed", "expert_queue_state": "not_sent_settled", "updated_at": step.UpdatedAt}).Error
}
