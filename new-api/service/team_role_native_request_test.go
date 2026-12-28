package service

import (
	"encoding/json"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTeamRoleRelayNativeReasoningPreservesSummaryAndFrozenEffort(t *testing.T) {
	relay, _ := roleRelayFixture(t)
	for _, test := range []struct {
		name, reasoning, summary string
		denied                   bool
	}{
		{"auto", `{"effort":"high","summary":"auto"}`, "auto", false},
		{"concise", `{"effort":"high","summary":"concise"}`, "concise", false},
		{"detailed_with_default_effort", `{"summary":"detailed"}`, "detailed", false},
		{"different_effort", `{"effort":"low","summary":"auto"}`, "", true},
		{"wrong_summary_type", `{"effort":"high","summary":true}`, "", true},
		{"unknown_summary", `{"effort":"high","summary":"unbounded"}`, "", true},
		{"unknown_field", `{"effort":"high","summary":"auto","budget":99}`, "", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			raw, err := common.Marshal(map[string]any{"model": relay.Authorization.Task.Model, "input": "actual native reasoning request", "reasoning": json.RawMessage(test.reasoning)})
			require.NoError(t, err)
			authorized, err := relay.Service.AuthorizeRoleRelay(t.Context(), relay.Authorization.Owner, relay.Authorization.Metadata, raw)
			if test.denied {
				requireTeamContextError(t, err, "team_model_mismatch")
				return
			}
			require.NoError(t, err)
			var request struct {
				Reasoning dto.Reasoning `json:"reasoning"`
			}
			require.NoError(t, common.Unmarshal(authorized.Request, &request))
			assert.Equal(t, relay.Authorization.Task.ReasoningEffort, request.Reasoning.Effort)
			assert.Equal(t, test.summary, request.Reasoning.Summary)
			require.NoError(t, (&TeamRoleRelay{Authorization: authorized}).ValidateOutbound(authorized.Request))
		})
	}
	var steps int64
	require.NoError(t, relay.Service.DB.Model(&model.TeamModelStep{}).Count(&steps).Error)
	assert.Zero(t, steps, "request validation never reserves a model step")
}

func TestTeamRoleRelayNativeTaskFileToolRetainsExplicitPermission(t *testing.T) {
	for _, test := range []struct {
		name    string
		allowed []string
		denied  bool
	}{
		{"team_verify_task_files", []string{teamTaskFileTool}, false},
		{"verify_task_files", []string{teamTaskFileTool}, false},
		{"team_verify_task_files", []string{"read_file"}, true},
		{"team_team_verify_task_files", []string{teamTaskFileTool}, true},
		{"other_verify_task_files", []string{teamTaskFileTool}, true},
	} {
		t.Run(test.name+"_"+test.allowed[0], func(t *testing.T) {
			raw, err := common.Marshal([]any{map[string]any{"type": "function", "name": test.name, "strict": false, "parameters": map[string]any{"type": "object"}}})
			require.NoError(t, err)
			err = validateTeamRoleTools(raw, test.allowed, "")
			if test.denied {
				requireTeamContextError(t, err, "team_tool_denied")
				return
			}
			require.NoError(t, err)
		})
	}
}
