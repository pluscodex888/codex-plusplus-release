package service

import (
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

const teamPlannerInputEdgeSchema = "team-plan-input-edges/v1"
const teamPlannerSourceIDsNormalizationSchema = "team-plan-normalization/v3"

type teamPlannerInputEdgePolicy struct {
	Schema string `json:"schema"`
}

type teamPlannerAddedInputEdge struct {
	TaskKey       string `json:"task_key"`
	SourceTaskKey string `json:"source_task_key"`
}

type teamPlannerInputEdgeAudit struct {
	Schema                           string                               `json:"schema"`
	AttemptID                        string                               `json:"attempt_id"`
	RequestDigest                    string                               `json:"request_digest"`
	ResponseDigest                   string                               `json:"response_digest"`
	RawPlanDigest                    string                               `json:"raw_plan_digest"`
	NormalizedPlanDigest             string                               `json:"normalized_plan_digest"`
	AddedEdges                       []teamPlannerAddedInputEdge          `json:"added_edges"`
	ReviewBudget                     *teamPlannerReviewBudgetAudit        `json:"review_budget,omitempty"`
	SourceAcceptanceIDs              *teamPlannerSourceAcceptanceIDsAudit `json:"source_acceptance_ids,omitempty"`
	CompletedSourceIDsRecoveryDigest string                               `json:"completed_source_ids_recovery_digest,omitempty"`
}

func teamPlannerFrozenInputEdgePolicy(raw []byte) (bool, error) {
	var request struct {
		Input []struct{ Role, Content string }
	}
	var view struct {
		Policy *teamPlannerInputEdgePolicy `json:"plan_input_edge_policy"`
	}
	if common.Unmarshal(raw, &request) != nil || len(request.Input) != 1 || request.Input[0].Role != "user" || common.Unmarshal([]byte(request.Input[0].Content), &view) != nil {
		return false, teamProtocolError("team_planner_invalid", 409, "planner input policy is corrupt")
	}
	if view.Policy == nil {
		return false, nil
	}
	if view.Policy.Schema != teamPlannerInputEdgeSchema {
		return false, teamProtocolError("team_planner_invalid", 409, "planner input policy version is unsupported")
	}
	return true, nil
}

// Missing semantic bindings are not repairable by inventing data or relabeling
// a generic context as self-test evidence. Return all bounded actionable gaps
// together, before a new versioned planner candidate can be dispatched.
func teamPlannerRoleInputDiagnostics(plan dto.TeamPlan, config model.TeamExecutionConfig) []teamPlannerDiagnostic {
	contracts := map[string]TeamRoleContract{}
	for _, role := range config.Roles {
		if contract, err := GetTeamRoleContract(role.RoleKey, role.ContractVersion); err == nil {
			contracts[role.RoleKey] = contract
		}
	}
	diagnostics := []teamPlannerDiagnostic{}
	reviews := teamPlannerRequiredReviews(plan)
	for i, task := range plan.Tasks {
		if steps := len(reviews[task.TaskKey]); steps > 0 && task.MaxModelSteps < steps+1 && len(diagnostics) < 8 {
			diagnostics = append(diagnostics, teamPlannerDiagnostic{Path: fmt.Sprintf("$.tasks[%d].max_model_steps", i), Reason: fmt.Sprintf("insufficient_review_report_steps:%d", steps+1)})
		}
		// Assistant admission is deliberately soft: it owns discovery gaps.
		if task.RoleKey == model.TeamRoleAssistant {
			continue
		}
		activity := task.ActivityKind
		if activity == "" {
			activity = "implementation"
			if task.RoleKey == model.TeamRoleRegressionTesting {
				activity = "verification"
			}
		}
		for _, requirement := range contracts[task.RoleKey].Admission {
			if !teamStringContains(requirement.RequiredFor, activity) {
				continue
			}
			bound := false
			for _, binding := range task.InputBindings {
				bound = bound || binding.Key == requirement.Key && binding.Ref != "" && teamStringContains(task.InputRefs, binding.Ref)
			}
			if !bound && len(diagnostics) < 8 {
				diagnostics = append(diagnostics, teamPlannerDiagnostic{Path: fmt.Sprintf("$.tasks[%d].input_bindings", i), Reason: "missing_role_input:" + requirement.Key})
			}
		}
	}
	return diagnostics
}

// Only redundant read edges may be added. Direct dependencies also select
// reviewers, so reachability alone is not sufficient to establish equivalence.
// The caller first validates the original acceptance graph against its frozen
// context. This projection never edits the provider response or an old plan.
func teamPlannerNormalizeInputEdges(plan dto.TeamPlan) (*dto.TeamPlan, *teamPlannerInputEdgeAudit, error) {
	invalid := teamProtocolError("team_plan_invalid", 422, "task input requires a declared dependency with unchanged acceptance authority")
	raw, err := common.Marshal(plan)
	if err != nil {
		return nil, nil, err
	}
	var normalized dto.TeamPlan
	if err = common.Unmarshal(raw, &normalized); err != nil {
		return nil, nil, err
	}
	tasks := map[string]dto.TeamPlannedTask{}
	owners := map[string]string{}
	if len(plan.Tasks) > 32 {
		return nil, nil, invalid
	}
	for _, task := range plan.Tasks {
		if _, exists := tasks[task.TaskKey]; exists {
			return nil, nil, invalid
		}
		tasks[task.TaskKey] = task
		if task.Purpose == teamDesignDocumentPurpose {
			owners[task.TaskKey] = model.TeamRoleMainProgram
		}
	}
	ancestors := map[string]map[string]bool{}
	visiting := map[string]bool{}
	var visit func(string) error
	visit = func(key string) error {
		if visiting[key] {
			return invalid
		}
		if ancestors[key] != nil {
			return nil
		}
		task, exists := tasks[key]
		if !exists {
			return invalid
		}
		visiting[key] = true
		seen := map[string]bool{}
		for _, dep := range task.Dependencies {
			if seen[dep] {
				return invalid
			}
			seen[dep] = true
			if err := visit(dep); err != nil {
				return err
			}
		}
		ancestors[key] = map[string]bool{}
		for dep := range seen {
			ancestors[key][dep] = true
			for ancestor := range ancestors[dep] {
				ancestors[key][ancestor] = true
			}
		}
		visiting[key] = false
		return nil
	}
	for _, task := range plan.Tasks {
		if err := visit(task.TaskKey); err != nil {
			return nil, nil, err
		}
	}
	audit := &teamPlannerInputEdgeAudit{Schema: teamPlannerInputEdgeSchema, AddedEdges: []teamPlannerAddedInputEdge{}}
	for i, task := range plan.Tasks {
		for _, ref := range task.InputRefs {
			if !strings.HasPrefix(ref, "task:") {
				continue
			}
			key := strings.TrimPrefix(ref, "task:")
			if teamStringContains(normalized.Tasks[i].Dependencies, key) {
				continue
			}
			source, exists := tasks[key]
			// Design intake recognizes a reviewer only once its direct edge is
			// present. Check the prospective receiver, not the original task.
			receiver := normalized.Tasks[i]
			receiver.Dependencies = append(append([]string{}, receiver.Dependencies...), key)
			if !exists || !ancestors[task.TaskKey][key] || teamPlanCanReview(source, receiver, owners) {
				return nil, nil, invalid
			}
			normalized.Tasks[i].Dependencies = receiver.Dependencies
			audit.AddedEdges = append(audit.AddedEdges, teamPlannerAddedInputEdge{TaskKey: task.TaskKey, SourceTaskKey: key})
		}
	}
	if len(audit.AddedEdges) == 0 {
		return &normalized, nil, nil
	}
	audit.RawPlanDigest, err = TeamJSONDigest(raw)
	if err != nil {
		return nil, nil, err
	}
	normalizedRaw, err := common.Marshal(normalized)
	if err != nil {
		return nil, nil, err
	}
	audit.NormalizedPlanDigest, err = TeamJSONDigest(normalizedRaw)
	return &normalized, audit, err
}

func recordTeamPlannerInputEdgeAudit(tx *gorm.DB, run *model.TeamRun, candidate model.TeamHandoffCandidate, audit *teamPlannerInputEdgeAudit) error {
	if audit == nil {
		return nil
	}
	invalid := teamProtocolError("team_planner_invalid", 409, "planner normalization lost its original input or response identity")
	var attempt model.TeamPlannerAttempt
	var step model.TeamModelStep
	if err := tx.Where("id = ? AND run_id = ? AND owner_key = ?", audit.AttemptID, run.ID, run.OwnerKey).First(&attempt).Error; err != nil {
		return err
	}
	if err := tx.Where("id = ? AND run_id = ? AND state = ?", audit.AttemptID, run.ID, "completed").First(&step).Error; err != nil {
		return err
	}
	requestDigest, requestErr := TeamJSONDigest([]byte(attempt.RequestJSON))
	responseDigest, responseErr := TeamJSONDigest([]byte(step.ResponseJSON))
	planDigest, planErr := TeamJSONDigest([]byte(candidate.PlanJSON))
	validSchema := audit.SourceAcceptanceIDs == nil && (audit.Schema == teamPlannerInputEdgeSchema && audit.ReviewBudget == nil || audit.Schema == teamPlannerNormalizationSchema && audit.ReviewBudget != nil) || audit.Schema == teamPlannerSourceIDsNormalizationSchema && audit.SourceAcceptanceIDs != nil
	if requestErr != nil || responseErr != nil || planErr != nil || !validSchema || requestDigest != audit.RequestDigest || responseDigest != audit.ResponseDigest || planDigest != audit.NormalizedPlanDigest || attempt.RequestDigest != requestDigest || step.RequestDigest != requestDigest || step.RequestJSON != attempt.RequestJSON || step.ResponseDigest != responseDigest || attempt.InputSnapshotID != run.InputSnapshotID || attempt.RunVersion != run.Version || attempt.WorkerEpoch != run.WorkerEpoch {
		return invalid
	}
	if audit.CompletedSourceIDsRecoveryDigest != "" {
		if err := validateTeamPlannerCompletedSourceIDsAuditTx(tx, run, candidate, audit); err != nil {
			return err
		}
	}
	rawPlan, err := ParseTeamPlannerResponse([]byte(step.ResponseJSON))
	if err != nil {
		return invalid
	}
	raw, err := common.Marshal(rawPlan)
	if err != nil {
		return err
	}
	rawDigest, err := TeamJSONDigest(raw)
	if err != nil || rawDigest != audit.RawPlanDigest {
		return invalid
	}
	if audit.ReviewBudget != nil || audit.SourceAcceptanceIDs != nil {
		expected := rawPlan
		if audit.SourceAcceptanceIDs != nil {
			policy, err := teamPlannerFrozenSourceAcceptanceIDs([]byte(attempt.RequestJSON))
			if err != nil || !policy && audit.CompletedSourceIDsRecoveryDigest == "" {
				return invalid
			}
			var ids *teamPlannerSourceAcceptanceIDsAudit
			expected, ids, err = teamPlannerNormalizeSourceAcceptanceIDs([]byte(step.ResponseJSON))
			if err != nil || ids == nil {
				return invalid
			}
			want, err := common.Marshal(ids)
			if err != nil {
				return err
			}
			got, err := common.Marshal(audit.SourceAcceptanceIDs)
			if err != nil || string(want) != string(got) {
				return invalid
			}
		}
		frozen, err := teamPlannerFrozenReviewBudget([]byte(attempt.RequestJSON))
		if err != nil || frozen == nil && audit.ReviewBudget != nil {
			return invalid
		}
		if frozen != nil {
			// Recompute from the frozen request even when the supplied v3 audit
			// omits this component; omission is not authority to skip a policy.
			var budget *teamPlannerReviewBudgetAudit
			expected, budget, err = teamPlannerNormalizeReviewBudgetTx(tx, run, *expected, *frozen)
			if err != nil {
				return err
			}
			if budget == nil && audit.SourceAcceptanceIDs == nil {
				return invalid
			}
			wantBudget, err := common.Marshal(budget)
			if err != nil {
				return err
			}
			gotBudget, err := common.Marshal(audit.ReviewBudget)
			if err != nil || string(wantBudget) != string(gotBudget) {
				return invalid
			}
		}
		edgePolicy, err := teamPlannerFrozenInputEdgePolicy([]byte(attempt.RequestJSON))
		if err != nil || !edgePolicy {
			return invalid
		}
		expected, edges, err := teamPlannerNormalizeInputEdges(*expected)
		if err != nil {
			return err
		}
		wantEdges := []teamPlannerAddedInputEdge{}
		if edges != nil {
			wantEdges = edges.AddedEdges
		}
		want, err := common.Marshal(wantEdges)
		if err != nil {
			return err
		}
		got, err := common.Marshal(audit.AddedEdges)
		if err != nil || string(want) != string(got) {
			return invalid
		}
		body, err := common.Marshal(expected)
		if err != nil {
			return err
		}
		digest, err := TeamJSONDigest(body)
		if err != nil || digest != planDigest {
			return invalid
		}
	}
	return appendTeamRunEvent(tx, run, "planner.plan_normalized", map[string]any{"candidate_id": candidate.ID, "normalization": audit})
}
