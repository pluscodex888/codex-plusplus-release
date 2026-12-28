package service

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func plannerSchemaResponse(t *testing.T, text string) []byte {
	t.Helper()
	raw, err := common.Marshal(map[string]any{"status": "completed", "output": []map[string]any{{"type": "message", "role": "assistant", "status": "completed", "content": []map[string]string{{"type": "output_text", "text": text}}}}})
	require.NoError(t, err)
	return raw
}

func TestTeamPlannerLiveR4SchemaRejectionRetainsChargedResponseAndDiagnostics(t *testing.T) {
	raw, err := os.ReadFile("testdata/team-planner-live-r4-response.json")
	require.NoError(t, err)
	require.Equal(t, "efc8b038f5a55439d4754cb3e8d0202131d32322afec381e20f93eaae6cd662d", TeamBytesDigest(raw))
	require.True(t, TeamPlannerResponseComplete(raw))
	_, err = ParseTeamPlannerResponse(raw)
	requireTeamContextError(t, err, "team_planner_invalid")
	var validation *teamPlannerValidationError
	require.ErrorAs(t, err, &validation)
	assert.Contains(t, validation.diagnostics, teamPlannerDiagnostic{"$.file_acceptance_rules", "task_field_at_plan_root"})
	assert.Contains(t, validation.diagnostics, teamPlannerDiagnostic{"$.tasks[0].input_bindings[0]", "unknown_field"})
	assert.LessOrEqual(t, len(validation.diagnostics), 8)
	// The existing public protocol is unchanged; model text and diagnostics
	// are not promoted into the public error message.
	var public *dto.TeamProtocolError
	require.ErrorAs(t, err, &public)
	assert.Equal(t, 422, public.HTTPStatus)
	assert.Equal(t, "planner did not return a valid structured plan", public.Message)

	s, runs, owner, attempt := plannerFixture(t)
	var request struct {
		Instructions string `json:"instructions"`
	}
	require.NoError(t, common.Unmarshal([]byte(attempt.RequestJSON), &request))
	assert.Contains(t, request.Instructions, "belong to an individual tasks[] object, never the plan root")
	assert.Contains(t, request.Instructions, `{"key":"source_code","ref":"file:README.md"}`)
	assert.Contains(t, request.Instructions, "exactly one unique acceptance_id per acceptance_criteria entry")
	ctx := context.Background()
	claimed, err := s.Claim(ctx, attempt)
	require.NoError(t, err)
	require.True(t, claimed)
	require.NoError(t, s.Reserve(ctx, *attempt, 500))
	require.NoError(t, s.BeginSend(ctx, *attempt, "responses", "offline-real-r4-response"))
	// This is a local billing fixture, not a claim about the external invoice.
	require.NoError(t, s.Finish(ctx, *attempt, raw, true, true, 120))
	cause := s.ProposeStored(ctx, owner, *attempt)
	requireTeamContextError(t, cause, "team_planner_invalid")
	require.NoError(t, s.Reject(ctx, *attempt, cause))
	require.NoError(t, s.Reject(ctx, *attempt, cause))
	run, err := runs.Read(ctx, owner, attempt.RunID)
	require.NoError(t, err)
	assert.Equal(t, "paused", run.State)
	assert.Equal(t, 1, run.StartedModelSteps)
	assert.EqualValues(t, 120, run.SettledQuota)
	assert.Zero(t, run.ReservedQuota)
	var step model.TeamModelStep
	require.NoError(t, s.DB.First(&step, "id = ?", attempt.ID).Error)
	assert.Equal(t, "completed", step.State)
	assert.Equal(t, string(raw), string(step.ResponseJSON))
	var events []model.TeamRunEvent
	require.NoError(t, s.DB.Where("run_id = ? AND kind = ?", run.ID, "planner.rejected").Find(&events).Error)
	require.Len(t, events, 1)
	var payload struct {
		AttemptID string                  `json:"attempt_id"`
		Code      string                  `json:"code"`
		Errors    []teamPlannerDiagnostic `json:"validation_errors"`
	}
	require.NoError(t, common.Unmarshal([]byte(events[0].Payload), &payload))
	assert.Equal(t, attempt.ID, payload.AttemptID)
	assert.Equal(t, "team_planner_invalid", payload.Code)
	assert.Equal(t, validation.diagnostics, payload.Errors)
	assert.NotContains(t, string(events[0].Payload), "asst-design-draft")
	for _, table := range []any{&model.TeamHandoffCandidate{}, &model.TeamTask{}, &model.TeamGrant{}} {
		var count int64
		require.NoError(t, s.DB.Model(table).Where("run_id = ?", run.ID).Count(&count).Error)
		assert.Zero(t, count)
	}
}

func TestTeamPlannerSchemaDiagnosticsKeepStrictRejectionAndRedactUnknownNames(t *testing.T) {
	for _, test := range []struct{ name, plan, path, reason string }{
		{"unknown root", `{"version":1,"secret-Bearer-sensitive":"secret-value"}`, "$", "unknown_field"},
		{"binding shorthand", `{"tasks":[{"input_bindings":[{"source_code":"secret-value"}]}]}`, "$.tasks[0].input_bindings[0]", "unknown_field"},
		{"binding wrong type", `{"tasks":[{"input_bindings":[{"key":42,"ref":"file:README.md"}]}]}`, "$.tasks[0].input_bindings[0].key", "invalid_field_type"},
		{"task wrong shape", `{"tasks":{}}`, "$.tasks", "expected_array"},
		{"nested unknown", `{"tasks":[{"file_acceptance_rules":[{"secret-Bearer-sensitive":true}]}]}`, "$.tasks[0].file_acceptance_rules[0]", "unknown_field"},
		{"duplicate", `{"version":1,"version":2}`, "$", "invalid_plan_json"},
		{"not JSON", `secret-Bearer-sensitive`, "$", "invalid_plan_json"},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := ParseTeamPlannerResponse(plannerSchemaResponse(t, test.plan))
			requireTeamContextError(t, err, "team_planner_invalid")
			var validation *teamPlannerValidationError
			require.ErrorAs(t, err, &validation)
			assert.Contains(t, validation.diagnostics, teamPlannerDiagnostic{test.path, test.reason})
			encoded, err := common.Marshal(validation.diagnostics)
			require.NoError(t, err)
			assert.NotContains(t, string(encoded), "secret-")
			assert.NotContains(t, validation.Error(), "secret-")
		})
	}
}

func TestTeamPlannerLiveR4SchemaOnlyCorrectionDoesNotRewriteModelPlan(t *testing.T) {
	raw, err := os.ReadFile("testdata/team-planner-live-r4-response.json")
	require.NoError(t, err)
	var response struct {
		Output []struct {
			Type    string `json:"type"`
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"output"`
	}
	require.NoError(t, common.Unmarshal(raw, &response))
	var text strings.Builder
	for _, item := range response.Output {
		if item.Type != "message" {
			continue
		}
		for _, content := range item.Content {
			if content.Type == "output_text" {
				text.WriteString(content.Text)
			}
		}
	}
	var plan map[string]json.RawMessage
	require.NoError(t, common.Unmarshal([]byte(text.String()), &plan))
	var tasks []map[string]json.RawMessage
	require.NoError(t, common.Unmarshal(plan["tasks"], &tasks))
	require.Len(t, tasks, 4)
	tasks[2]["file_acceptance_rules"] = plan["file_acceptance_rules"]
	delete(plan, "file_acceptance_rules")
	for _, task := range tasks {
		var shorthand []map[string]string
		require.NoError(t, common.Unmarshal(task["input_bindings"], &shorthand))
		var bindings []dto.TeamPlannedInputBinding
		for _, entry := range shorthand {
			require.Len(t, entry, 1)
			for key, ref := range entry {
				bindings = append(bindings, dto.TeamPlannedInputBinding{Key: key, Ref: ref})
			}
		}
		task["input_bindings"], err = common.Marshal(bindings)
		require.NoError(t, err)
	}
	plan["tasks"], err = common.Marshal(tasks)
	require.NoError(t, err)
	corrected, err := common.Marshal(plan)
	require.NoError(t, err)
	parsed, err := ParseTeamPlannerResponse(plannerSchemaResponse(t, string(corrected)))
	require.NoError(t, err)
	assert.Equal(t, "file_verification_spec", parsed.Tasks[2].InputBindings[0].Key)
	require.Len(t, parsed.Tasks[2].FileAcceptanceRules, 1)
	assert.Equal(t, "criterion-frozen-readme-bytes", parsed.Tasks[2].FileAcceptanceRules[0].AcceptanceID)
	// Only a test projection fixes the two wire shapes. It is deliberately
	// NOT a valid/accepted project plan: criteria IDs and semantic dependencies
	// still require separate authoritative validation and business fixes.
	assert.NotEqual(t, len(parsed.Tasks[0].AcceptanceIDs), len(parsed.Tasks[0].AcceptanceCriteria))
	_, err = ParseTeamPlannerResponse(raw)
	requireTeamContextError(t, err, "team_planner_invalid")
}
