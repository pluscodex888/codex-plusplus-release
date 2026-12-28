package service

import (
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

const teamIdleBeforeReserve = "idle_canceled_before_reserve"

// Called only after complete idle observation, under the same run lock used
// by Reserve. No relay attempt means preconsumption has not started; a lease
// expiry or absence of a response does not provide this proof.
func cancelIdlePreparedTeamFlowChecks(tx *gorm.DB, run *model.TeamRun, now int64) error {
	var checks []model.TeamGoalPatrolCheck
	err := teamFlowTupleQuery(tx, *run).Select("c.*").
		Where("c.state = ? AND s.state = ? AND t.state = ? AND g.state = ?", "claimed", "prepared", "running", "active").
		Where("s.sent_at = 0 AND s.actual_quota = 0 AND s.reserved_quota >= 0 AND s.request_digest = '' AND s.response_digest = '' AND s.billing_confirmed IS NULL").
		Where("NOT EXISTS (SELECT 1 FROM team_role_relay_attempts AS idle_a WHERE idle_a.id = s.id)").
		Order("c.created_at,c.id").Limit(teamFlowCheckLimit).Scan(&checks).Error
	if err != nil {
		return err
	}
	for _, check := range checks {
		var tools int64
		if err = tx.Model(&model.TeamToolOperation{}).Where("run_id = ? AND task_id = ?", run.ID, check.OriginalTaskID).Count(&tools).Error; err != nil {
			return err
		}
		if tools != 0 {
			continue
		}
		var step model.TeamModelStep
		if err = tx.Where("id = ? AND run_id = ?", check.OriginalModelStepID, run.ID).First(&step).Error; err != nil {
			return err
		}
		if step.ReservedQuota != check.ExecutionReservedQuota || step.ReservedQuota > run.ReservedQuota {
			return teamProtocolError("team_accounting_conflict", 409, "original idle reservation requires reconciliation")
		}
		released := step.ReservedQuota
		known := true
		step.State, step.ReservedQuota, step.BillingConfirmed, step.UpdatedAt = "failed", 0, &known, now
		if err = tx.Save(&step).Error; err != nil {
			return err
		}
		check.State, check.ReasonCode, check.ObservedAt = "failed", teamIdleBeforeReserve, now
		check.Revision++
		if err = tx.Save(&check).Error; err != nil {
			return err
		}
		if err = closeTeamFlowNotSentQueue(tx, *run, check, step); err != nil {
			return err
		}
		run.ReservedQuota -= released
		if err = tx.Model(&model.TeamRun{}).Where("id = ?", run.ID).Update("reserved_quota", run.ReservedQuota).Error; err != nil {
			return err
		}
		var episodes []model.TeamTaskResultReviewEpisode
		if check.Kind == TeamExpertFlowCheck && tx.Migrator().HasTable(&model.TeamTaskResultReviewEpisode{}) {
			if err = tx.Where("owner_key = ? AND project_id = ? AND run_id = ? AND report_id = ? AND expert_task_id = ? AND active_slot IS NOT NULL AND decision_ref = ?", run.OwnerKey, run.ProjectID, run.ID, check.ReportID, check.OriginalTaskID, "").Find(&episodes).Error; err != nil {
				return err
			}
		}
		ids := make([]string, 0, len(episodes))
		for _, e := range episodes {
			ids = append(ids, e.ID)
		}
		if err = appendTeamRunEvent(tx, run, "goal.patrol_idle_prepared_closed", map[string]any{"check_id": check.ID, "report_id": check.ReportID, "attempt_id": check.AttemptID, "task_id": step.TaskID, "step_id": step.ID, "grant_id": step.GrantID, "episode_ids": ids, "released_quota": released, "sent": false, "observed_at": now}); err != nil {
			return err
		}
		if len(ids) > 0 {
			if err = tx.Model(&model.TeamTaskResultReviewEpisode{}).Where("id IN ?", ids).Updates(map[string]any{"report_id": "", "expert_task_id": "", "state": "dispatch_deferred", "reason_code": "review_deferred_idle", "next_check_at": now + 60, "updated_at": now, "revision": gorm.Expr("revision + 1")}).Error; err != nil {
				return err
			}
		}
		if check.Kind == TeamExpertFlowCheck && run.StagnationEscalationState == "queued" {
			var root model.TeamGoalPatrolReport
			if err = tx.Where("id = ? AND run_id = ? AND owner_key = ?", check.ReportID, run.ID, run.OwnerKey).First(&root).Error; err != nil {
				return err
			}
			if root.StagnationEpisodeKey != "" && root.StagnationEpisodeKey == run.StagnationEpisodeKey {
				run.StagnationEscalationState = "deferred_idle"
				if err = tx.Model(&model.TeamRun{}).Where("id = ?", run.ID).Update("stagnation_escalation_state", run.StagnationEscalationState).Error; err != nil {
					return err
				}
			}
		}
	}
	return nil
}
