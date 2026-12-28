package service

import (
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"strings"
)

func validateTeamPlanIntent(intent *dto.TeamPlanIntent) error {
	if intent == nil {
		return nil // old planner responses remain compatible
	}
	allowedKind := map[string]bool{
		"in_scope_continue": true,
		"bounded_amendment": true,
		"side_task":         true,
		"new_project":       true,
		"status_or_control": true,
	}
	allowedConfidence := map[string]bool{"high": true, "medium": true, "low": true}
	if !allowedKind[intent.Kind] || !allowedConfidence[intent.Confidence] || strings.TrimSpace(intent.Summary) == "" || len(intent.Summary) > 2000 {
		return teamProtocolError("team_plan_invalid", 422, "plan intent classification is invalid")
	}
	if len(intent.EvidenceRefs) > 32 {
		return teamProtocolError("team_plan_invalid", 422, "plan intent evidence is too large")
	}
	for _, id := range []string{intent.WorkstreamID, intent.TargetTaskID, intent.ParentTurnID} {
		if id != "" && (!validTeamIdentifier(id) || len(id) > 64) {
			return teamProtocolError("team_plan_invalid", 422, "plan intent identity is invalid")
		}
	}
	for _, ref := range intent.EvidenceRefs {
		if strings.TrimSpace(ref) == "" || len(ref) > 1024 {
			return teamProtocolError("team_plan_invalid", 422, "plan intent evidence is invalid")
		}
	}
	return nil
}

const teamPlannerClosureInstruction = teamPlannerOrdinaryClosureInstruction + "\n" + teamDesignDocumentInstruction

const teamPlannerOrdinaryClosureInstruction = `Executable plans must include exactly one final assistant task with activity_kind="handoff". Every task must feed that final task through the dependency graph. Except for the explicitly qualified small-team design-document intake described below, every non-testing delivery needs a dependent regression_testing role for independent acceptance; regression_testing deliveries are accepted by the final assistant. A normal consumer cannot start before its source is accepted. Only the assigned reviewer can read a locally committed delivery before acceptance. Therefore a review must not wait on downstream work that itself needs this acceptance. Use separate staged reviews for serial deliveries (for example visual specification, art image, lead_art slices and implementation); independent producers may share a reviewer. Consumers should depend on the original accepted deliverable, not on an unaccepted review report. Do not create another task to review that final coordinator acceptance. Reviewers emit a TeamReviewDecision for each assigned review_target using its exact submission_id/result_digest and actual evidence_refs, then continue the same assigned task: complete its remaining authorized work and acceptance criteria before producing its own RoleResult. A review decision alone does not finish the receiving task. The final assistant only concludes after all required product verification and document intake are accepted. Reserve steps for review decisions and final role reports; do not allocate one model step to a task that also needs tools and a subsequent report. The server, not a model's assertion, validates final project readiness.`

func isInitialDecompositionPlan(plan dto.TeamPlan) bool {
	if plan.ComplexityAssessment == nil || plan.ComplexityAssessment.Outcome != "complex" || len(plan.Tasks) != 1 {
		return false
	}
	task := plan.Tasks[0]
	return task.Purpose == "initial_decomposition" && task.RoleKey == model.TeamRoleTechnicalExpert &&
		(task.ActivityKind == "discovery" || task.ActivityKind == "draft") && len(task.Dependencies) == 0 &&
		len(task.WritePaths) == 0 && task.EscalationIssueID == "" && len(task.EscalationFeedback) == 0
}

// This gate applies to real assistant plans. Low-level historical plan APIs are
// kept stable; they cannot bypass the public planner when execution is enabled.
func ValidateTeamPlanClosure(plan dto.TeamPlan) error {
	return validateTeamPlanClosure(plan, nil)
}

func validateTeamPlanClosure(plan dto.TeamPlan, owners map[string]string) error {
	if err := validateTeamPlanIntent(plan.Intent); err != nil {
		return err
	}
	if plan.Action == "respond" || plan.Action == "clarify" {
		return nil
	}
	// The first pass of a complex heavy-team project is intentionally a bounded
	// expert-only plan. It produces a client-acknowledged blueprint; only the
	// next assistant plan may add the normal final handoff and review graph.
	if isInitialDecompositionPlan(plan) {
		return nil
	}
	invalid := teamProtocolError("team_plan_incomplete", 422, "plan requires independent acceptance and one final assistant handoff")
	tasks := map[string]dto.TeamPlannedTask{}
	children := map[string][]string{}
	finalKey := ""
	for _, task := range plan.Tasks {
		tasks[task.TaskKey] = task
		if task.RoleKey == model.TeamRoleAssistant && task.ActivityKind == "handoff" {
			if finalKey != "" {
				return invalid
			}
			finalKey = task.TaskKey
		}
		for _, dep := range task.Dependencies {
			children[dep] = append(children[dep], task.TaskKey)
		}
	}
	if finalKey == "" || len(children[finalKey]) != 0 {
		return invalid
	}
	for _, task := range plan.Tasks {
		if task.TaskKey == finalKey {
			continue
		}
		visited := map[string]bool{}
		queue := append([]string{}, children[task.TaskKey]...)
		reachesFinal, hasReviewer := false, false
		for len(queue) > 0 {
			key := queue[0]
			queue = queue[1:]
			if visited[key] {
				continue
			}
			visited[key] = true
			if key == finalKey {
				reachesFinal = true
			}
			candidate, exists := tasks[key]
			if !exists {
				return invalid
			}
			if teamPlanCanReview(task, candidate, owners) {
				// Acceptance is assigned through a direct dependency, not merely
				// a same-role task somewhere later in the graph.
				for _, dep := range candidate.Dependencies {
					if dep == task.TaskKey {
						hasReviewer = true
					}
				}
			}
			queue = append(queue, children[key]...)
		}
		if !reachesFinal || !hasReviewer {
			return invalid
		}
	}
	return validateTeamPlanAcceptanceWithOwners(plan, tasks, owners)
}
