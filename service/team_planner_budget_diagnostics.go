package service

import (
	"fmt"

	"github.com/QuantumNous/new-api/dto"
)

// Describe a proven budget mismatch without changing the proposal or granting
// additional model calls. Missing legacy frozen values use the current counter.
func teamPlannerBudgetDiagnostics(plan dto.TeamPlan, frozen *int, available int) []teamPlannerDiagnostic {
	if available < 0 || available > 100 || frozen != nil && (*frozen < 0 || *frozen > 100) || len(plan.Tasks) > 32 {
		return []teamPlannerDiagnostic{{Path: "$.tasks", Reason: "planner_budget_snapshot_invalid"}}
	}
	limit := available
	if frozen != nil {
		limit = min(limit, *frozen)
	}
	rawTotal, requiredTotal := 0, 0
	reviews := teamPlannerRequiredReviews(plan)
	for i, task := range plan.Tasks {
		if task.MaxModelSteps < 1 || task.MaxModelSteps > 100 {
			return []teamPlannerDiagnostic{{Path: fmt.Sprintf("$.tasks[%d].max_model_steps", i), Reason: "task_budget_out_of_range"}}
		}
		rawTotal += task.MaxModelSteps
		requiredTotal += max(task.MaxModelSteps, len(reviews[task.TaskKey])+1)
	}
	if rawTotal > limit {
		return []teamPlannerDiagnostic{{Path: "$.tasks", Reason: "task_budget_total_exceeds_remaining"}}
	}
	if requiredTotal > limit {
		return []teamPlannerDiagnostic{{Path: "$.tasks", Reason: "mandatory_reviews_and_reports_exceed_remaining"}}
	}
	return nil
}
