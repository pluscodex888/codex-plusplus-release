package service

import (
	"encoding/json"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const teamPlannerReviewBudgetSchema = "team-plan-review-budget/v1"
const teamPlannerNormalizationSchema = "team-plan-normalization/v2"
const teamPlannerReviewBudgetInstruction = `When plan_review_budget_policy is present, the server may increase only an underallocated task's max_model_steps to its statically mandatory, uniquely assigned review count plus one final RoleResult. This uses otherwise unallocated frozen run steps, never raises the run budget, and never changes goals, tools, inputs, dependencies or acceptance. Allocate enough steps yourself; this policy cannot infer tool costs, resolve ambiguous reviewers, repair missing inputs, or authorize extra model requests.`

type teamPlannerReviewBudgetPolicy struct {
	Schema string `json:"schema"`
}

type teamPlannerReviewBudgetAdjustment struct {
	TaskKey       string   `json:"task_key"`
	Before        int      `json:"before"`
	After         int      `json:"after"`
	ReviewSources []string `json:"review_sources"`
}

type teamPlannerReviewBudgetAudit struct {
	Schema             string                              `json:"schema"`
	FrozenRemaining    int                                 `json:"frozen_remaining"`
	AvailableRemaining int                                 `json:"available_remaining"`
	RawTotal           int                                 `json:"raw_total"`
	NormalizedTotal    int                                 `json:"normalized_total"`
	Adjustments        []teamPlannerReviewBudgetAdjustment `json:"adjustments"`
}

func teamPlannerFrozenReviewBudget(raw []byte) (*int, error) {
	invalid := teamProtocolError("team_planner_invalid", 409, "planner review budget policy is corrupt or unsupported")
	var request struct {
		Input []struct{ Role, Content string }
	}
	var view map[string]json.RawMessage
	if common.Unmarshal(raw, &request) != nil || len(request.Input) != 1 || request.Input[0].Role != "user" || common.Unmarshal([]byte(request.Input[0].Content), &view) != nil {
		return nil, invalid
	}
	rawPolicy, present := view["plan_review_budget_policy"]
	if !present {
		return nil, nil
	}
	var policy teamPlannerReviewBudgetPolicy
	var remaining int
	if common.DecodeJsonStrict(rawPolicy, &policy) != nil || policy.Schema != teamPlannerReviewBudgetSchema || common.Unmarshal(view["remaining_model_steps"], &remaining) != nil || remaining < 0 || remaining > 100 {
		return nil, invalid
	}
	return &remaining, nil
}

// These are mandatory reviews only. Several possible receivers do not prove
// which task will consume a review step; no allowance is invented for them.
func teamPlannerRequiredReviews(plan dto.TeamPlan) map[string][]string {
	owners := map[string]string{}
	for _, task := range plan.Tasks {
		if task.Purpose == teamDesignDocumentPurpose {
			owners[task.TaskKey] = model.TeamRoleMainProgram
		}
	}
	reviews := map[string][]string{}
	for _, source := range plan.Tasks {
		reviewers := []string{}
		for _, target := range plan.Tasks {
			if teamStringContains(target.Dependencies, source.TaskKey) && teamPlanCanReview(source, target, owners) {
				reviewers = append(reviewers, target.TaskKey)
			}
		}
		if len(reviewers) == 1 {
			reviews[reviewers[0]] = append(reviews[reviewers[0]], source.TaskKey)
		}
	}
	return reviews
}

func teamPlannerNormalizeReviewBudget(plan dto.TeamPlan, frozen, available int) (*dto.TeamPlan, *teamPlannerReviewBudgetAudit, error) {
	invalid := teamProtocolError("team_plan_invalid", 422, "mandatory review and final report do not fit the unallocated frozen budget")
	if frozen < 0 || frozen > 100 || available < 0 || available > 100 || len(plan.Tasks) > 32 {
		return nil, nil, invalid
	}
	limit := min(frozen, available)
	normalized := plan
	normalized.Tasks = append([]dto.TeamPlannedTask(nil), plan.Tasks...)
	audit := &teamPlannerReviewBudgetAudit{Schema: teamPlannerReviewBudgetSchema, FrozenRemaining: frozen, AvailableRemaining: available, Adjustments: []teamPlannerReviewBudgetAdjustment{}}
	reviews := teamPlannerRequiredReviews(plan)
	seen := map[string]bool{}
	for i, task := range plan.Tasks {
		if !validTeamIdentifier(task.TaskKey) || seen[task.TaskKey] || task.MaxModelSteps < 1 || task.MaxModelSteps > 100 {
			return nil, nil, invalid
		}
		seen[task.TaskKey] = true
		audit.RawTotal += task.MaxModelSteps
		if minimum := len(reviews[task.TaskKey]) + 1; minimum > 1 && task.MaxModelSteps < minimum {
			normalized.Tasks[i].MaxModelSteps = minimum
			audit.Adjustments = append(audit.Adjustments, teamPlannerReviewBudgetAdjustment{TaskKey: task.TaskKey, Before: task.MaxModelSteps, After: minimum, ReviewSources: reviews[task.TaskKey]})
		}
		audit.NormalizedTotal += normalized.Tasks[i].MaxModelSteps
	}
	if audit.NormalizedTotal > limit {
		return nil, nil, invalid
	}
	if len(audit.Adjustments) == 0 {
		return &normalized, nil, nil
	}
	return &normalized, audit, nil
}

// The caller holds the existing root authorization lock. This policy is
// deliberately limited to an unexecuted primary plan with no intake family;
// it does not reallocate running grants or implement shared reservations.
func teamPlannerNormalizeReviewBudgetTx(tx *gorm.DB, run *model.TeamRun, plan dto.TeamPlan, frozen int) (*dto.TeamPlan, *teamPlannerReviewBudgetAudit, error) {
	normalized, audit, err := teamPlannerNormalizeReviewBudget(plan, frozen, frozen)
	if err != nil || audit == nil {
		return normalized, audit, err
	}
	invalid := teamProtocolError("team_plan_invalid", 422, "review budget normalization requires an unexecuted primary plan with reconciled accounting")
	var current model.TeamRun
	if err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ?", run.ID, run.OwnerKey).First(&current).Error; err != nil {
		return nil, nil, err
	}
	if current.ParentRunID != "" || current.WorkstreamKind == "intake" || current.Version != run.Version || current.WorkerEpoch != run.WorkerEpoch || current.InputSnapshotID != run.InputSnapshotID || current.State != "planning" && current.State != "awaiting_client_commit" {
		return nil, nil, invalid
	}
	for _, table := range []any{&model.TeamTask{}, &model.TeamGrant{}} {
		var count int64
		if err = tx.Model(table).Where("run_id = ?", run.ID).Count(&count).Error; err != nil {
			return nil, nil, err
		}
		if count != 0 {
			return nil, nil, invalid
		}
	}
	var uncertain, intakes int64
	if err = tx.Model(&model.TeamModelStep{}).Where("run_id = ? AND state NOT IN ?", run.ID, []string{"completed", "failed", "canceled"}).Count(&uncertain).Error; err != nil {
		return nil, nil, err
	}
	if err = tx.Model(&model.TeamRun{}).Where("parent_run_id = ? AND owner_key = ?", run.ID, run.OwnerKey).Count(&intakes).Error; err != nil {
		return nil, nil, err
	}
	if uncertain != 0 || intakes != 0 {
		return nil, nil, invalid
	}
	// Reuse the authoritative family/cost checks without reserving any step.
	if err = validateTeamWorkstreamBudget(tx, current, 0); err != nil {
		return nil, nil, err
	}
	return teamPlannerNormalizeReviewBudget(plan, frozen, current.MaxModelSteps-current.StartedModelSteps)
}
