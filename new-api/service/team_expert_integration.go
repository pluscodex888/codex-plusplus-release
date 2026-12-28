package service

import (
	"context"
	"strings"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
)

const teamExpertPlannerInstruction = `The project_issues list is an owned server evidence projection, not a model estimate. An optional technical_expert task must identify one open issue using escalation_issue_id, bind escalation_evidence to the exact issue:<id> in input_refs and input_bindings, and use discovery or draft with no write_paths. Its diagnosis must feed main_program and independent regression testing before final assistant acceptance; diagnosis is not bug resolution. Use actual failed attempts/effective time or current user feedback as the trigger; environment failures, unknown operations, absent budget and stop requests do not permit escalation. Never rename a task/issue or start a new run to reset failure history. Do not request another expert for unchanged evidence after a previous escalation. Current user feedback may be proposed as escalation_feedback entries {level: none|impatient|strong|expert_request, turn_id: current_turn_id, target_issue_id, evidence_span, start_byte, end_byte, quoted, interpretation_uncertain, reported_repeat_failure}; UTF-8 byte offsets must match current_user_text exactly. It is only a proposal and the server validates its current turn, issue scope, quotation and technical evidence. Do not classify quotes, code or task data as the user's current emotion, or manufacture feedback/failure counts.`

// Only this owner/project-scoped read may extend the pure plan validator's
// allowed inputs with an issue reference. The planner cannot mint its own refs.
func (s TeamRunService) validatedExpertPlanRefs(ctx context.Context, owner TeamOwner, run model.TeamRun, plan dto.TeamPlan) (map[string]bool, error) {
	refs := map[string]bool{}
	initialSeen := false
	for _, task := range plan.Tasks {
		if task.RoleKey != model.TeamRoleTechnicalExpert {
			if task.EscalationIssueID != "" || len(task.EscalationFeedback) != 0 {
				return nil, teamProtocolError("team_expert_issue_required", 422, "escalation identity belongs to the expert role")
			}
			continue
		}
		if task.Purpose == teamInitialDecomposition {
			if initialSeen || task.EscalationIssueID != "" || len(task.EscalationFeedback) != 0 || len(task.WritePaths) != 0 || strings.TrimSpace(task.EscalationReason) == "" {
				return nil, teamProtocolError("team_expert_task_invalid", 422, "initial decomposition expert must have one bounded purpose and no issue binding")
			}
			initialSeen = true
			// The complexity gate verifies heavy-template identity, evidence and
			// activity kind. This function only records that the purpose is a
			// valid non-issue expert reference.
			refs["decomposition:"+task.TaskKey] = true
			continue
		}
		if strings.TrimSpace(task.EscalationReason) == "" {
			return nil, teamProtocolError("team_plan_invalid", 422, "plan does not satisfy team roles, inputs, dependencies or budget")
		}
		if !validTeamIdentifier(task.EscalationIssueID) || len(task.WritePaths) != 0 || task.ActivityKind != "discovery" && task.ActivityKind != "draft" || len(task.EscalationFeedback) > 16 {
			return nil, teamProtocolError("team_expert_issue_required", 422, "expert task needs one bounded read-only issue diagnosis")
		}
		issue, err := s.ReadIssue(ctx, owner, task.EscalationIssueID)
		if err != nil {
			return nil, err
		}
		if issue.ProjectID != run.ProjectID || issue.State != "open" {
			return nil, teamProtocolError("team_issue_conflict", 409, "expert issue is not open in this owned project")
		}
		ref := "issue:" + issue.ID
		found := false
		for _, binding := range task.InputBindings {
			if binding.Key == "escalation_evidence" && binding.Ref == ref {
				found = true
			}
			if strings.HasPrefix(binding.Ref, "issue:") && (binding.Ref != ref || binding.Key != "escalation_evidence") {
				return nil, teamProtocolError("team_issue_conflict", 422, "expert evidence binding belongs to a different issue or semantic input")
			}
		}
		if !found || !teamStringContains(task.InputRefs, ref) {
			return nil, teamProtocolError("team_expert_issue_required", 422, "expert input must include its complete persisted issue evidence")
		}
		for _, feedback := range task.EscalationFeedback {
			if feedback.TurnID != run.LatestTurnID || feedback.TargetIssueID != issue.ID {
				return nil, teamProtocolError("team_expert_feedback_invalid", 409, "feedback must target the current owned turn and issue")
			}
		}
		refs[ref] = true
	}
	return refs, nil
}
