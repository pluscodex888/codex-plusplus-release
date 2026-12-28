package service

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestTeamPlannerTextFormatRetainsStrictJSON(t *testing.T) {
	_, _, _, attempt := plannerFixture(t)
	require.Equal(t, "text", gjson.Get(string(attempt.RequestJSON), "text.format.type").String())
	require.Equal(t, "glm-5.3-flash", attempt.Model)
	require.Equal(t, "high", attempt.ReasoningEffort)
	require.EqualValues(t, 8192, gjson.Get(string(attempt.RequestJSON), "max_output_tokens").Int())
	require.Contains(t, gjson.Get(string(attempt.RequestJSON), "instructions").String(), "Return exactly one JSON TeamPlan object")
	const valid = `{"version":1,"action":"clarify","summary":"Preserve delivery.json, readme-verification.json, json, JSON and 中文：黄鹂","tasks":[]}`
	plan, err := ParseTeamPlannerResponse(plannerSchemaResponse(t, valid))
	require.NoError(t, err)
	require.Equal(t, "Preserve delivery.json, readme-verification.json, json, JSON and 中文：黄鹂", plan.Summary)
	for name, text := range map[string]string{
		"markdown":         "```json\n" + valid + "\n```",
		"plain_text":       "The plan is done.",
		"duplicate_key":    `{"version":1,"action":"clarify","action":"respond","summary":"x","tasks":[]}`,
		"truncated":        `{"version":1,"action":"clarify"`,
		"unknown_field":    `{"version":1,"action":"clarify","summary":"x","tasks":[],"invented":true}`,
		"multiple_objects": valid + valid,
	} {
		t.Run(name, func(t *testing.T) {
			raw := plannerSchemaResponse(t, text)
			before := append([]byte(nil), raw...)
			_, err := ParseTeamPlannerResponse(raw)
			require.Error(t, err)
			assert.Equal(t, before, raw, "text mode never strips fences or repairs model output")
		})
	}
}

func TestTeamPlannerTextFormatKeepsHistoricalPreparedJSONMode(t *testing.T) {
	s, _, owner, attempt := plannerFixture(t)
	var request map[string]json.RawMessage
	require.NoError(t, common.Unmarshal([]byte(attempt.RequestJSON), &request))
	request["text"] = json.RawMessage(`{"format":{"type":"json_object"}}`)
	legacy, err := common.Marshal(request)
	require.NoError(t, err)
	digest, err := TeamJSONDigest(legacy)
	require.NoError(t, err)
	fields := map[string]any{"request_json": string(legacy), "request_digest": digest}
	require.NoError(t, s.DB.Model(&model.TeamPlannerAttempt{}).Where("id = ?", attempt.ID).Updates(fields).Error)
	require.NoError(t, s.DB.Model(&model.TeamModelStep{}).Where("id = ?", attempt.ID).Updates(fields).Error)
	again, step, err := s.Prepare(context.Background(), owner, attempt.RunID, attempt.IdempotencyKey)
	require.NoError(t, err)
	assert.Equal(t, legacy, []byte(again.RequestJSON))
	assert.Equal(t, digest, again.RequestDigest)
	assert.Equal(t, legacy, []byte(step.RequestJSON))
	assert.Equal(t, digest, step.RequestDigest)
}

func TestTeamPlannerTextFormatCorrectionPreservesJSONModeParent(t *testing.T) {
	s, _, owner, parent := rejectedPlannerFixture(t)
	var request map[string]json.RawMessage
	require.NoError(t, common.Unmarshal([]byte(parent.RequestJSON), &request))
	request["text"] = json.RawMessage(`{"format":{"type":"json_object"}}`)
	legacy, err := common.Marshal(request)
	require.NoError(t, err)
	digest, err := TeamJSONDigest(legacy)
	require.NoError(t, err)
	parent.RequestJSON, parent.RequestDigest = model.TeamDocument(legacy), digest
	fields := map[string]any{"request_json": string(legacy), "request_digest": digest}
	require.NoError(t, s.DB.Model(&model.TeamPlannerAttempt{}).Where("id = ?", parent.ID).Updates(fields).Error)
	require.NoError(t, s.DB.Model(&model.TeamModelStep{}).Where("id = ?", parent.ID).Updates(fields).Error)
	child, _, err := s.PrepareRepair(context.Background(), owner, *parent)
	require.NoError(t, err)
	assert.Equal(t, "text", gjson.Get(string(child.RequestJSON), "text.format.type").String())
	var stored model.TeamPlannerAttempt
	require.NoError(t, s.DB.First(&stored, "id = ?", parent.ID).Error)
	assert.Equal(t, legacy, []byte(stored.RequestJSON))
	assert.Equal(t, digest, stored.RequestDigest)
	assert.Equal(t, parent.ID, child.ParentAttemptID)
	assert.Equal(t, 1, child.RepairGeneration)
}
