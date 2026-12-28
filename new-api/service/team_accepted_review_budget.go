package service

import (
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// The caller holds the run lock and has validated the accepted review, current
// signed authority, quote, accounting and unresolved-operation barriers. This
// allocation and its single report lease commit or roll back together. It does
// not renew old execution or change the run's budget.
func allocateAcceptedReviewReportBudget(tx *gorm.DB, run *model.TeamRun, task *model.TeamTask, acceptedReviewID string) error {
	if task.StartedModelSteps < 0 || task.MaxModelSteps < task.StartedModelSteps || run.StartedModelSteps < task.StartedModelSteps || run.MaxModelSteps <= run.StartedModelSteps {
		return teamProtocolError("team_budget_exhausted", 409, "team execution budget is exhausted")
	}
	if task.MaxModelSteps > task.StartedModelSteps {
		return nil
	}
	// Shared workstreams have a separate allocation authority. Do not borrow a
	// sibling's allowance merely because this run's counters appear to fit.
	if run.ParentRunID != "" {
		return reportCorrectionDenied()
	}
	children, err := teamBudgetCurrentExists(tx.Model(&model.TeamRun{}).Where("parent_run_id = ?", run.ID))
	if err != nil {
		return err
	}
	if children {
		return reportCorrectionDenied()
	}
	pending, err := teamBudgetCurrentExists(tx.Model(&model.TeamTaskBudgetDecision{}).Where("run_id = ? AND task_id = ? AND state = ?", run.ID, task.ID, "ready"))
	if err != nil {
		return err
	}
	if pending {
		return reportCorrectionDenied()
	}
	var others []model.TeamTask
	if err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("run_id = ? AND id <> ? AND state NOT IN ?", run.ID, task.ID, []string{"succeeded", "canceled"}).Order("id").Find(&others).Error; err != nil {
		return err
	}
	remaining := int64(run.MaxModelSteps) - int64(run.StartedModelSteps)
	for _, other := range others {
		if other.StartedModelSteps < 0 || other.MaxModelSteps < other.StartedModelSteps || other.PlanVersion != run.Version || other.WorkerEpoch != run.WorkerEpoch {
			return reportCorrectionDenied()
		}
		allocated := int64(other.MaxModelSteps) - int64(other.StartedModelSteps)
		if allocated >= remaining {
			return teamProtocolError("team_budget_exhausted", 409, "no unallocated model step remains for the final review report")
		}
		remaining -= allocated
	}
	before := task.MaxModelSteps
	after := task.StartedModelSteps + 1
	updated := tx.Model(&model.TeamTask{}).Where("id = ? AND run_id = ? AND version = ? AND max_model_steps = ? AND started_model_steps = ?", task.ID, run.ID, task.Version, before, task.StartedModelSteps).Update("max_model_steps", after)
	if updated.Error != nil {
		return updated.Error
	}
	if updated.RowsAffected != 1 {
		return reportCorrectionDenied()
	}
	task.MaxModelSteps = after
	return appendTeamRunEvent(tx, run, "task.accepted_review_report_budget_allocated", map[string]any{"task_id": task.ID, "accepted_review_id": acceptedReviewID, "task_max_before": before, "task_max_after": after, "allocated_model_steps": 1, "unallocated_remaining": remaining - 1, "run_max_model_steps": run.MaxModelSteps, "run_started_model_steps": run.StartedModelSteps, "tools_authorized": false})
}
