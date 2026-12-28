package service

import (
	"errors"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

// The caller holds the run lock. Never infer absence of execution from a
// client disconnect or an expired lease: this path requires no issued records.
func retireIdleTeamPatrolReservations(tx *gorm.DB, run *model.TeamRun, now int64) error {
	if !common.GetEnvOrDefaultBool("TEAM_FLOW_CHECK_ENABLED", false) || run.UserID <= 0 || ReadTeamPatrolActivity(tx, run.UserID, now).State != "idle_skipped" {
		return nil
	}
	if err := cancelIdlePreparedTeamFlowChecks(tx, run, now); err != nil {
		return err
	}
	var reports []model.TeamGoalPatrolReport
	pendingAttempts := tx.Model(&model.TeamGoalPatrolAttempt{}).Select("id").Where("expert_state = ?", "pending")
	if err := tx.Where("owner_key = ? AND project_id = ? AND run_id = ?", run.OwnerKey, run.ProjectID, run.ID).
		Where("((active_attempt_id = '' OR active_attempt_id IS NULL) AND expert_state = ?) OR active_attempt_id IN (?)", "pending", pendingAttempts).
		Order("created_at,id").Limit(teamFlowCheckLimit).Find(&reports).Error; err != nil {
		return err
	}
	for _, root := range reports {
		report, err := effectiveTeamPatrolReport(tx, root)
		if err != nil {
			return err
		}
		if report.ExpertState != "pending" || report.ExpertAdmittedAt > 0 || report.ExpertModelStepID != "" || report.ExpertResultDigest != "" {
			continue
		}
		taskID := report.ExpertScheduledTaskID
		if taskID == "" {
			taskID = report.ExpertTaskID
		}
		issued := false
		if taskID != "" {
			for _, table := range []any{&model.TeamGrant{}, &model.TeamModelStep{}, &model.TeamToolOperation{}} {
				var count int64
				if err = tx.Model(table).Where("run_id = ? AND task_id = ?", run.ID, taskID).Count(&count).Error; err != nil {
					return err
				}
				issued = issued || count != 0
			}
		}
		if issued {
			continue
		}
		var task model.TeamTask
		if taskID != "" {
			err = tx.Where("id = ? AND run_id = ?", taskID, run.ID).First(&task).Error
			if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
			if err == nil {
				if task.Purpose != teamGoalPatrolTask || task.RoleKey != model.TeamRoleTechnicalExpert || task.StartedModelSteps != 0 || task.State != "ready" {
					continue
				}
				if err = cancelTeamUnissuedDispatchesTx(tx, *run, task, "idle_canceled_before_claim"); err != nil {
					return err
				}
				if err = tx.Model(&task).Updates(map[string]any{"state": "canceled", "waiting_reason": "idle_canceled_before_claim", "next_action": "none", "next_check_at": 0, "updated_at": now}).Error; err != nil {
					return err
				}
			}
		}
		// Save the historical association before releasing the active reservation.
		var episodes []model.TeamTaskResultReviewEpisode
		if tx.Migrator().HasTable(&model.TeamTaskResultReviewEpisode{}) {
			if err = tx.Where("owner_key = ? AND project_id = ? AND run_id = ? AND report_id = ? AND expert_task_id = ? AND active_slot IS NOT NULL AND decision_ref = ?", run.OwnerKey, run.ProjectID, run.ID, report.ID, taskID, "").Find(&episodes).Error; err != nil {
				return err
			}
		}
		ids := make([]string, 0, len(episodes))
		for _, e := range episodes {
			ids = append(ids, e.ID)
		}
		if err = appendTeamRunEvent(tx, run, "goal.patrol_idle_retired", map[string]any{"report_id": report.ID, "attempt_id": report.ActiveAttemptID, "reserved_task_id": taskID, "episode_ids": ids, "reason": "idle_canceled_before_claim", "observed_at": now, "executed": false}); err != nil {
			return err
		}
		if len(ids) > 0 {
			if err = tx.Model(&model.TeamTaskResultReviewEpisode{}).Where("id IN ?", ids).Updates(map[string]any{"report_id": "", "expert_task_id": "", "state": "dispatch_deferred", "reason_code": "review_deferred_idle", "next_check_at": now + 60, "updated_at": now, "revision": gorm.Expr("revision + 1")}).Error; err != nil {
				return err
			}
		}
		if err = updateTeamPatrolExecution(tx, report, map[string]any{"expert_state": "canceled", "expert_queue_state": "idle_canceled_before_claim", "updated_at": now}); err != nil {
			return err
		}
		if report.StagnationEpisodeKey != "" && report.StagnationEpisodeKey == run.StagnationEpisodeKey && run.StagnationEscalationState == "queued" {
			run.StagnationEscalationState = "deferred_idle"
			if err = tx.Model(&model.TeamRun{}).Where("id = ?", run.ID).Update("stagnation_escalation_state", run.StagnationEscalationState).Error; err != nil {
				return err
			}
		}
		if err = tx.Model(&model.TeamGoalPatrolCheck{}).Where("owner_key = ? AND canonical_root_id = ? AND report_id = ? AND attempt_id = ? AND execution_schema = ? AND original_grant_id = ? AND original_model_step_id = ? AND state NOT IN ?", run.OwnerKey, run.ID, report.ID, report.ActiveAttemptID, "", "", "", []string{"completed", "canceled", "failed"}).Updates(map[string]any{"state": "canceled", "reason_code": "idle_canceled_before_claim", "observed_at": now, "revision": gorm.Expr("revision + 1")}).Error; err != nil {
			return err
		}
	}
	// An unclaimed assistant check is independent of an already-issued expert.
	var assistantIDs []string
	if err := tx.Model(&model.TeamGoalPatrolCheck{}).Where("owner_key = ? AND canonical_root_id = ? AND kind = ? AND execution_schema = ? AND original_task_id = ? AND original_grant_id = ? AND original_model_step_id = ? AND state NOT IN ?", run.OwnerKey, run.ID, TeamAssistantFlowCheck, "", "", "", "", []string{"completed", "canceled", "failed"}).Order("created_at,id").Limit(teamFlowCheckLimit).Pluck("id", &assistantIDs).Error; err != nil {
		return err
	}
	if len(assistantIDs) == 0 {
		return nil
	}
	return tx.Model(&model.TeamGoalPatrolCheck{}).Where("id IN ?", assistantIDs).Updates(map[string]any{"state": "canceled", "reason_code": "idle_canceled_before_claim", "observed_at": now, "revision": gorm.Expr("revision + 1")}).Error
}
