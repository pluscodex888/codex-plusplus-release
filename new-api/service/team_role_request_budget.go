package service

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

const teamRoleRequestBudgetSchema = "team-role-request-budget/v1"
const teamRoleRequestBudgetPrefix = "Server-owned request execution budget:\n"
const teamRoleRequestBudgetInstruction = `This task-only snapshot includes the present model generation. The frozen bundle's remaining_model_steps is its original preparation snapshot, not the current counter. Shared project/workstream and cost limits are separately enforced atomically by the server; this snapshot does not promise another authorized request. Reserve a generation for the required final RoleResult and any assigned review decisions. When remaining_after_current is zero, use the current response to report the actual evidence and any unfinished work, gaps, owner and next action. Do not start another tool round that needs a later model response, invent completion or bypass an unresolved review. This note does not change tools, paths, frozen role authority, acceptance or budget.`

type teamRoleRequestBudget struct {
	Schema                    string `json:"schema"`
	Scope                     string `json:"scope"`
	RunID                     string `json:"run_id"`
	TaskID                    string `json:"task_id"`
	RequestKey                string `json:"request_key"`
	TaskMaxModelSteps         int    `json:"task_max_model_steps"`
	TaskStartedModelSteps     int    `json:"task_started_model_steps"`
	RemainingIncludingCurrent int    `json:"remaining_including_current"`
	RemainingAfterCurrent     int    `json:"remaining_after_current"`
}

func teamRoleRequestBudgetConflict() error {
	return teamProtocolError("team_step_request_conflict", 409, "model request differs from its recorded execution identity")
}

// A fixed leading frame is outside caller instructions and conversation input.
// It can be removed only from a verified stored request, never from client data.
func splitTeamRoleRequestBudget(instructions string) (*teamRoleRequestBudget, string, error) {
	if !strings.HasPrefix(instructions, teamRoleRequestBudgetPrefix) {
		return nil, instructions, nil // Historical request, before this policy.
	}
	rest := strings.TrimPrefix(instructions, teamRoleRequestBudgetPrefix)
	line, rest, found := strings.Cut(rest, "\n")
	var frame struct {
		Budget teamRoleRequestBudget `json:"request_execution_budget"`
	}
	if !found || len(line) > 4096 || common.ValidateJSONNoDuplicateObjectKeys([]byte(line)) != nil || common.DecodeJsonStrict([]byte(line), &frame) != nil || !strings.HasPrefix(rest, teamRoleRequestBudgetInstruction+"\n\n") {
		return nil, "", teamRoleRequestBudgetConflict()
	}
	b := frame.Budget
	if b.Schema != teamRoleRequestBudgetSchema || b.Scope != "task_only" || b.TaskMaxModelSteps < 0 || b.TaskStartedModelSteps < 0 || b.TaskStartedModelSteps > b.TaskMaxModelSteps || b.RemainingIncludingCurrent != b.TaskMaxModelSteps-b.TaskStartedModelSteps || b.RemainingAfterCurrent != max(0, b.RemainingIncludingCurrent-1) {
		return nil, "", teamRoleRequestBudgetConflict()
	}
	return &b, strings.TrimPrefix(rest, teamRoleRequestBudgetInstruction+"\n\n"), nil
}

// Build a per-request hint without refreezing the role assignment. A duplicate
// key retains its originally recorded request bytes even after counters move;
// Reserve still refuses replay, including a completed or unknown generation.
func (s TeamRunService) applyRoleRequestBudget(ctx context.Context, a *TeamRoleRelayAuthorization) error {
	if a.FlowCheckID != "" || a.Task.RoleKey == model.TeamRoleArt {
		return nil // Their existing protocol contracts stay unchanged.
	}
	var body map[string]json.RawMessage
	if common.Unmarshal(a.Request, &body) != nil {
		return teamRoleRequestBudgetConflict()
	}
	var instructions string
	if common.Unmarshal(body["instructions"], &instructions) != nil {
		return teamRoleRequestBudgetConflict()
	}
	var existing model.TeamModelStep
	err := s.DB.WithContext(ctx).Where("run_id = ? AND idempotency_key = ?", a.Run.ID, a.Metadata.ModelStepIdempotencyKey).First(&existing).Error
	if err == nil {
		if existing.TaskID != a.Task.ID || existing.GrantID != a.Metadata.GrantID || existing.FlowCheckID != "" {
			return teamRoleRequestBudgetConflict()
		}
		digest, e := TeamJSONDigest([]byte(existing.RequestJSON))
		if e != nil || digest != existing.RequestDigest || common.ValidateJSONNoDuplicateObjectKeys([]byte(existing.RequestJSON)) != nil {
			return teamRoleRequestBudgetConflict()
		}
		var saved map[string]json.RawMessage
		var savedInstructions string
		if common.Unmarshal([]byte(existing.RequestJSON), &saved) != nil || common.Unmarshal(saved["instructions"], &savedInstructions) != nil {
			return teamRoleRequestBudgetConflict()
		}
		budget, originalInstructions, e := splitTeamRoleRequestBudget(savedInstructions)
		if e != nil {
			return e
		}
		if budget != nil && (budget.RunID != a.Run.ID || budget.TaskID != a.Task.ID || budget.RequestKey != a.Metadata.ModelStepIdempotencyKey) {
			return teamRoleRequestBudgetConflict()
		}
		saved["instructions"], e = common.Marshal(originalInstructions)
		if e != nil {
			return e
		}
		normalized, e := common.Marshal(saved)
		if e != nil {
			return e
		}
		left, le := TeamJSONDigest(normalized)
		right, re := TeamJSONDigest(a.Request)
		if le != nil || re != nil || left != right {
			return teamRoleRequestBudgetConflict()
		}
		a.Request, a.requestBudget = []byte(existing.RequestJSON), budget
		return nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	if a.Task.StartedModelSteps < 0 || a.Task.MaxModelSteps < a.Task.StartedModelSteps {
		return teamRoleRequestBudgetConflict()
	}
	remaining := a.Task.MaxModelSteps - a.Task.StartedModelSteps
	budget := &teamRoleRequestBudget{Schema: teamRoleRequestBudgetSchema, Scope: "task_only", RunID: a.Run.ID, TaskID: a.Task.ID, RequestKey: a.Metadata.ModelStepIdempotencyKey,
		TaskMaxModelSteps: a.Task.MaxModelSteps, TaskStartedModelSteps: a.Task.StartedModelSteps, RemainingIncludingCurrent: remaining, RemainingAfterCurrent: max(0, remaining-1)}
	frame, err := common.Marshal(map[string]any{"request_execution_budget": budget})
	if err != nil {
		return err
	}
	body["instructions"], err = common.Marshal(teamRoleRequestBudgetPrefix + string(frame) + "\n" + teamRoleRequestBudgetInstruction + "\n\n" + instructions)
	if err != nil {
		return err
	}
	a.Request, err = common.Marshal(body)
	if err == nil {
		a.requestBudget = budget
	}
	return err
}

func validateTeamRoleRequestBudget(a *TeamRoleRelayAuthorization, task model.TeamTask) error {
	if a.requestBudget == nil {
		return nil // Historical or specialized request; original gates still apply.
	}
	b := a.requestBudget
	if b.RunID != task.RunID || b.TaskID != task.ID || b.RequestKey != a.Metadata.ModelStepIdempotencyKey || b.TaskMaxModelSteps != task.MaxModelSteps || b.TaskStartedModelSteps != task.StartedModelSteps {
		return teamProtocolError("team_role_budget_changed", 409, "task budget changed before model reservation")
	}
	return nil
}
