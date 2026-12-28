package service

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func sourceAcceptanceIDsPlanText() string {
	return `{"version":1,"action":"plan","summary":"Keep 中文 and exact source evidence","tasks":[{"task_key":"independent-review","role_key":"regression_testing","goal":"Review unchanged delivery","input_refs":["continuation:source-task","file:spec.json","file:design.md"],"acceptance_ids":["review-complete"],"acceptance_criteria":["independent review"],"dependencies":[],"allowed_tools":["task_file"],"write_paths":[],"max_model_steps":3,"source_acceptance_rules":[{"source_ref":"continuation:source-task","source_submission_id":"source-submission","source_result_digest":"` + strings.Repeat("a", 64) + `","acceptance_id":"source-bytes","file_rule":{"kind":"fixed_file_v1","spec_ref":"file:spec.json","spec_sha256":"` + strings.Repeat("b", 64) + `","coverage_id":"source-coverage","check_ids":["bytes","shape"]},"design_inputs":[{"input_ref":"file:design.md","input_sha256":"` + strings.Repeat("c", 64) + `"}]},{"source_ref":"continuation:source-task","source_submission_id":"source-submission","source_result_digest":"` + strings.Repeat("a", 64) + `","acceptance_id":"source-design","file_rule":{"kind":"fixed_file_v1","spec_ref":"file:spec.json","spec_sha256":"` + strings.Repeat("b", 64) + `","coverage_id":"source-coverage","check_ids":["bytes","shape"]},"design_inputs":[{"input_ref":"file:design.md","input_sha256":"` + strings.Repeat("c", 64) + `"}]}]},{"task_key":"assistant-report","role_key":"assistant","goal":"Return existing review","input_refs":["task:independent-review"],"dependencies":["independent-review"],"max_model_steps":1}]}`
}

func TestTeamPlannerSourceAcceptanceIDsProjectionPreservesOriginal(t *testing.T) {
	text := sourceAcceptanceIDsPlanText()
	response := plannerSchemaResponse(t, text)
	before := append([]byte(nil), response...)
	rawPlan, err := ParseTeamPlannerResponse(response)
	require.NoError(t, err)
	normalized, audit, err := teamPlannerNormalizeSourceAcceptanceIDs(response)
	require.NoError(t, err)
	require.NotNil(t, audit)
	require.Len(t, audit.Adjustments, 2)
	assert.Equal(t, before, response, "the provider response remains byte-identical")
	for _, rule := range rawPlan.Tasks[0].SourceAcceptanceRules {
		assert.Empty(t, rule.FileRule.AcceptanceID, "raw parser identity remains unchanged")
	}
	expectedJSON, err := common.Marshal(rawPlan)
	require.NoError(t, err)
	var expected dto.TeamPlan
	require.NoError(t, common.Unmarshal(expectedJSON, &expected))
	for i := range expected.Tasks[0].SourceAcceptanceRules {
		rule := &expected.Tasks[0].SourceAcceptanceRules[i]
		rule.FileRule.AcceptanceID = rule.AcceptanceID
	}
	assert.Equal(t, expected, *normalized, "only the two redundant IDs may change")
	assert.Equal(t, teamPlannerSourceAcceptanceIDsSchema, audit.Schema)
	assert.Equal(t, []teamPlannerSourceAcceptanceIDAdjustment{
		{TaskIndex: 0, TaskKey: "independent-review", RuleIndex: 0, SourceRef: "continuation:source-task", AcceptanceID: "source-bytes"},
		{TaskIndex: 0, TaskKey: "independent-review", RuleIndex: 1, SourceRef: "continuation:source-task", AcceptanceID: "source-design"},
	}, audit.Adjustments)
	rawDigest, err := TeamJSONDigest(expectedJSON)
	require.NoError(t, err)
	assert.Equal(t, rawDigest, audit.RawPlanDigest)
	normalizedJSON, err := common.Marshal(normalized)
	require.NoError(t, err)
	normalizedDigest, err := TeamJSONDigest(normalizedJSON)
	require.NoError(t, err)
	assert.Equal(t, normalizedDigest, audit.NormalizedPlanDigest)
	assert.NotEqual(t, audit.RawPlanDigest, audit.NormalizedPlanDigest)
	again, repeated, err := teamPlannerNormalizeSourceAcceptanceIDs(plannerSchemaResponse(t, string(normalizedJSON)))
	require.NoError(t, err)
	assert.Equal(t, normalized, again)
	assert.Nil(t, repeated, "explicit matching IDs require no normalization")
}

func TestTeamPlannerSourceAcceptanceIDsRejectsExplicitOrAmbiguousValues(t *testing.T) {
	base := sourceAcceptanceIDsPlanText()
	for name, insertion := range map[string]string{
		"null":            `"acceptance_id":null,`,
		"empty":           `"acceptance_id":"",`,
		"whitespace":      `"acceptance_id":" ",`,
		"conflict":        `"acceptance_id":"review-complete",`,
		"wrong-type":      `"acceptance_id":1,`,
		"duplicate-equal": `"acceptance_id":"source-bytes","acceptance_id":"source-bytes",`,
		"unknown-field":   `"invented_acceptance_id":"source-bytes",`,
		"case-alias":      `"Acceptance_ID":"source-bytes",`,
		"alias-conflict":  `"acceptance_id":"source-bytes","Acceptance_ID":"other",`,
	} {
		t.Run(name, func(t *testing.T) {
			text := strings.Replace(base, `"file_rule":{`, `"file_rule":{`+insertion, 1)
			response := plannerSchemaResponse(t, text)
			before := append([]byte(nil), response...)
			plan, audit, err := teamPlannerNormalizeSourceAcceptanceIDs(response)
			require.Error(t, err)
			assert.Nil(t, plan)
			assert.Nil(t, audit)
			assert.Equal(t, before, response)
		})
	}
	for _, id := range []string{`null`, `""`, `"bad id"`} {
		t.Run("invalid-outer-"+id, func(t *testing.T) {
			text := strings.Replace(base, `"acceptance_id":"source-bytes"`, `"acceptance_id":`+id, 1)
			_, _, err := teamPlannerNormalizeSourceAcceptanceIDs(plannerSchemaResponse(t, text))
			require.Error(t, err)
		})
	}
}

func TestTeamPlannerSourceAcceptanceIDsUsesCompleteResponseText(t *testing.T) {
	text := sourceAcceptanceIDsPlanText()
	response, err := common.Marshal(map[string]any{
		"status": "completed",
		"output": []map[string]any{
			{"type": "reasoning", "summary": []any{}},
			{"type": "message", "role": "assistant", "status": "completed", "content": []map[string]string{
				{"type": "output_text", "text": text[:len(text)/2]},
				{"type": "output_text", "text": text[len(text)/2:]},
			}},
		},
	})
	require.NoError(t, err)
	_, audit, err := teamPlannerNormalizeSourceAcceptanceIDs(response)
	require.NoError(t, err)
	require.Len(t, audit.Adjustments, 2)
	for name, raw := range map[string][]byte{
		"bare-plan":     []byte(text),
		"incomplete":    []byte(strings.Replace(string(response), `"status":"completed"`, `"status":"incomplete"`, 1)),
		"unknown-plan":  plannerSchemaResponse(t, strings.Replace(text, `"version":1`, `"version":1,"invented":true`, 1)),
		"duplicate-key": plannerSchemaResponse(t, strings.Replace(text, `"version":1`, `"version":1,"version":1`, 1)),
	} {
		t.Run(name, func(t *testing.T) {
			_, _, err := teamPlannerNormalizeSourceAcceptanceIDs(raw)
			require.Error(t, err)
		})
	}
}

func TestTeamPlannerSourceAcceptanceIDsPolicyRequiresExplicitFrozenOptIn(t *testing.T) {
	for name, view := range map[string]string{
		"absent":         `{}`,
		"old-policies":   `{"plan_input_edge_policy":{"schema":"team-plan-input-edges/v1"},"plan_review_budget_policy":{"schema":"team-plan-review-budget/v1"}}`,
		"enabled":        `{"plan_source_acceptance_ids_policy":{"schema":"team-plan-source-acceptance-ids/v1"}}`,
		"unsupported":    `{"plan_source_acceptance_ids_policy":{"schema":"future"}}`,
		"null":           `{"plan_source_acceptance_ids_policy":null}`,
		"unknown-field":  `{"plan_source_acceptance_ids_policy":{"schema":"team-plan-source-acceptance-ids/v1","enabled":true}}`,
		"duplicate-key":  `{"plan_source_acceptance_ids_policy":{"schema":"team-plan-source-acceptance-ids/v1","schema":"team-plan-source-acceptance-ids/v1"}}`,
		"duplicate-view": `{"plan_source_acceptance_ids_policy":{"schema":"team-plan-source-acceptance-ids/v1"},"plan_source_acceptance_ids_policy":{"schema":"team-plan-source-acceptance-ids/v1"}}`,
		"null-view":      `null`,
	} {
		t.Run(name, func(t *testing.T) {
			request, err := common.Marshal(map[string]any{"input": []map[string]string{{"role": "user", "content": view}}})
			require.NoError(t, err)
			before := append([]byte(nil), request...)
			enabled, err := teamPlannerFrozenSourceAcceptanceIDs(request)
			switch name {
			case "absent", "old-policies":
				require.NoError(t, err)
				assert.False(t, enabled)
			case "enabled":
				require.NoError(t, err)
				assert.True(t, enabled)
			default:
				require.Error(t, err)
				assert.False(t, enabled)
			}
			assert.Equal(t, before, request, "a stored request is never retrofitted")
		})
	}
}
