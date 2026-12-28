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
	"github.com/stretchr/testify/require"
)

func TestTeamDecompositionPrepareCrossClientGolden(t *testing.T) {
	raw, err := os.ReadFile("testdata/team-decomposition-prepare-v1.json")
	require.NoError(t, err)
	require.Equal(t, "f76ba6874974ff70d3308dac4d8f59a453d5175c04ec1fd2011736c98127d66a", TeamBytesDigest(raw))
	var cases []struct {
		Name    string                         `json:"name"`
		Request json.RawMessage                `json:"request"`
		Result  teamDecompositionPrepareOutput `json:"result"`
	}
	require.NoError(t, common.DecodeJsonStrict(raw, &cases))
	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			before := string(tc.Request)
			candidate, err := prepareTeamDecompositionCandidate(tc.Request, tc.Result.Baseline.ProjectID)
			require.NoError(t, err)
			require.Equal(t, tc.Result.Baseline, *candidate)
			require.Equal(t, before, string(tc.Request))
		})
	}
}

func TestTeamDecompositionPrepareStrictRequest(t *testing.T) {
	b := fullTeamBaselineForContext(t, strings.Repeat("a", 32))
	b.Digest = ""
	raw, err := common.Marshal(teamDecompositionPrepareRequest{b})
	require.NoError(t, err)
	text := string(raw)
	for _, tc := range []struct{ name, raw string }{
		{"missing-root", strings.Replace(text, `"budget_estimate":"bounded implementation and independent review",`, "", 1)},
		{"missing-nested", strings.Replace(text, `"dependencies":[],`, "", 1)},
		{"unknown", strings.Replace(text, `"candidate":{`, `"candidate":{"signature":"user",`, 1)},
		{"duplicate", strings.Replace(text, `"revision":1`, `"revision":1,"revision":2`, 1)},
		{"null-string", strings.Replace(text, `"state":"candidate"`, `"state":null`, 1)},
		{"null-number", strings.Replace(text, `"revision":1`, `"revision":null`, 1)},
		{"null-row", strings.Replace(text, `"boundaries":[{`, `"boundaries":[null,{`, 1)},
		{"precomputed", strings.Replace(text, `"digest":""`, `"digest":"`+strings.Repeat("f", 64)+`"`, 1)},
		{"confirmed", strings.Replace(text, `"state":"candidate"`, `"state":"confirmed"`, 1)},
		{"foreign", strings.Replace(text, b.ProjectID, strings.Repeat("b", 32), 1)},
		{"unsafe-integer", strings.Replace(text, `"revision":1`, `"revision":9007199254740992`, 1)},
		{"surrogate", strings.Replace(text, `"blueprint-full"`, `"\ud800"`, 1)},
		{"invalid-utf8", strings.Replace(text, "API 与客户端", "API"+string([]byte{0xff}), 1)},
		{"too-large", strings.Repeat(" ", teamDecompositionPrepareLimit) + text},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := prepareTeamDecompositionCandidate([]byte(tc.raw), b.ProjectID)
			requireTeamContextError(t, err, "team_decomposition_prepare_invalid")
		})
	}
}

func TestTeamDecompositionPrepareActualGrantResultAndACK(t *testing.T) {
	ctx := context.Background()
	s, contexts, owner, _, task := initialDecompositionGrantFixture(t, true)
	require.NoError(t, s.EnsureExpertClaimForTask(ctx, owner, task.RunID, task.ID))
	grant, err := s.IssueGrant(ctx, owner, task.RunID, task.ID, "client1")
	require.NoError(t, err)
	p, err := s.ReadRoleBundle(ctx, owner, task.RunID, task.ID)
	require.NoError(t, err)
	authorized, err := s.AuthorizeRoleRelay(ctx, owner, TeamRoleRelayMetadata{Protocol: "team-context/v1", RunID: task.RunID, TaskID: task.ID, GrantID: grant.GrantID, GrantToken: grant.Token, ClientInstanceID: "client1", ModelStepIdempotencyKey: "prepare-request", BundleDigest: p.Bundle.Digest}, []byte(`{"model":"gpt-6-astra","stream":false,"input":[],"tools":[{"type":"function","name":"team_prepare_decomposition_baseline","parameters":{"type":"object"}}]}`))
	require.NoError(t, err)
	require.Contains(t, string(authorized.Request), "team_prepare_decomposition_baseline")
	require.Contains(t, string(authorized.Request), "copy that returned candidate")
	b := fullTeamBaselineForContext(t, p.Bundle.ProjectID)
	b.Digest = ""
	b.BudgetEstimate += " \ufffd"
	request, err := json.MarshalIndent(teamDecompositionPrepareRequest{b}, "", " ")
	require.NoError(t, err)
	// First actual completed model fact consumes the proposal step. No provider
	// or paid call is made by this offline service regression.
	teamCompletedJSONStep(t, s, owner, grant, "prepare-proposal", request)
	op, err := s.AdmitToolOperation(ctx, owner, grant.GrantID, grant.Token, "client1", "prepare-1", teamDecompositionPrepareTool, request)
	require.NoError(t, err)
	require.Equal(t, request, []byte(*op.RequestJSON))
	replay, err := s.AdmitToolOperation(ctx, owner, grant.GrantID, grant.Token, "client1", "prepare-1", teamDecompositionPrepareTool, request)
	require.NoError(t, err)
	require.Equal(t, op.ID, replay.ID)
	computed, err := prepareTeamDecompositionCandidate(request, p.Bundle.ProjectID)
	require.NoError(t, err)
	// Deliberately reverse inner wrapper keys and add formatting, as JS and Go
	// serialize embedded JSON differently. Original outer bytes remain evidence.
	candidateRaw, err := common.Marshal(computed)
	require.NoError(t, err)
	inner := "{\n\"decomposition_baseline\":" + string(candidateRaw) + ",\"schema_version\":1}"
	makeResult := func(text string) []byte {
		raw, e := common.Marshal(map[string]any{"success": true, "contentItems": []map[string]string{{"type": "inputText", "text": text}}})
		require.NoError(t, e)
		return raw
	}
	bad := makeResult(strings.Replace(inner, computed.Digest, strings.Repeat("f", 64), 1))
	requireTeamContextError(t, s.RecordToolResult(ctx, owner, op.ID, "client1", bad, "completed"), "team_decomposition_prepare_invalid")
	// The outer JSON contains a legal string, but its embedded JSON must not
	// silently replace a lone surrogate with the candidate's real U+FFFD.
	malformedText := strings.Replace(inner, "\ufffd", `\ud800`, 1)
	require.NotEqual(t, inner, malformedText)
	requireTeamContextError(t, s.RecordToolResult(ctx, owner, op.ID, "client1", makeResult(malformedText), "completed"), "team_decomposition_prepare_invalid")
	var observed model.TeamToolOperation
	require.NoError(t, s.DB.First(&observed, "id = ?", op.ID).Error)
	require.Equal(t, "admitted", observed.State)
	result := makeResult(inner)
	require.Error(t, s.RecordToolResult(ctx, TeamOwner{UserID: 2, AnswerUserID: owner.AnswerUserID}, op.ID, "client1", result, "completed"))
	require.NoError(t, s.RecordToolResult(ctx, owner, op.ID, "client1", result, "completed"))
	require.NoError(t, s.RecordToolResult(ctx, owner, op.ID, "client1", result, "completed"))
	require.NoError(t, s.DB.First(&observed, "id = ?", op.ID).Error)
	require.Equal(t, result, []byte(observed.ResultJSON))
	require.Equal(t, request, []byte(*observed.RequestJSON))
	resultDigest, err := TeamJSONDigest(result)
	require.NoError(t, err)
	require.Equal(t, resultDigest, observed.ResultDigest)
	roleResult := dto.TeamRoleResult{SchemaVersion: 1, TaskID: task.ID, RoleKey: task.RoleKey, ContractVersion: model.TeamRoleContractVersion,
		InputSnapshotID: p.Bundle.InputSnapshotID, ActivityKind: p.Bundle.ActivityKind, Outcome: "delivered", Summary: "candidate only; no implementation or user approval",
		NextRecipient: model.TeamRoleAssistant, DecompositionBaseline: computed, TestResults: []dto.TeamRoleTestResult{{AcceptanceID: p.Bundle.AcceptanceIDs[0], Status: "not_run", Reason: "digest computation is not an implementation test"}}}
	raw, err := common.Marshal(roleResult)
	require.NoError(t, err)
	step := teamCompletedJSONStep(t, s, owner, grant, "prepared-baseline-report", raw)
	candidate, err := s.SubmitRoleResult(ctx, owner, task.RunID, TeamRoleSubmitRequest{GrantID: grant.GrantID, GrantToken: grant.Token, ClientInstanceID: "client1", ModelStepID: step.ID, Result: raw})
	require.NoError(t, err)
	receipt := commitTeamRoleCandidate(t, s, contexts, owner, candidate)
	stored, err := contexts.Read(ctx, owner, receipt.SnapshotID)
	require.NoError(t, err)
	var envelope dto.TeamContextEnvelope
	require.NoError(t, common.Unmarshal([]byte(stored.EnvelopeJSON), &envelope))
	require.Equal(t, string(candidate.Content), envelope.Handoff.Content)
	confirmed, err := confirmedTeamDecompositionBaseline(envelope.Handoff.Content, stored.ProjectID)
	require.NoError(t, err)
	require.False(t, confirmed)
}

func TestTeamDecompositionPrepareEarlyPlanAndBundleGates(t *testing.T) {
	s, _, owner, config, task := initialDecompositionGrantFixture(t, true)
	p, err := s.ReadRoleBundle(context.Background(), owner, task.RunID, task.ID)
	require.NoError(t, err)
	var accepted model.TeamHandoffCandidate
	require.NoError(t, s.DB.First(&accepted, "id = ?", p.Run.AcceptedCandidateID).Error)
	base, err := (TeamContextService{DB: s.DB}).Read(context.Background(), owner, accepted.BaseReceiptID)
	require.NoError(t, err)
	var envelope dto.TeamContextEnvelope
	require.NoError(t, common.Unmarshal([]byte(base.EnvelopeJSON), &envelope))
	var original dto.TeamPlan
	require.NoError(t, common.Unmarshal([]byte(accepted.PlanJSON), &original))
	for _, kind := range []string{"ordinary", "small", "one-step", "write", "implementation"} {
		t.Run(kind, func(t *testing.T) {
			plan := original
			plan.Tasks = append([]dto.TeamPlannedTask(nil), original.Tasks...)
			cfg := config
			switch kind {
			case "ordinary":
				plan.Tasks[0].RoleKey = model.TeamRoleAssistant
				plan.Tasks[0].Purpose = ""
				plan.ComplexityAssessment = complexityAssessment(teamComplexityRoutine)
				plan.ComplexityAssessment.EvidenceRefs = []string{"context:" + base.ID}
			case "small":
				cfg.TemplateKey = model.TeamTemplateSmallElite
			case "one-step":
				plan.Tasks[0].MaxModelSteps = 1
			case "write":
				plan.Tasks[0].WritePaths = []string{"src"}
			case "implementation":
				plan.Tasks[0].ActivityKind = "implementation"
			}
			require.Error(t, ValidateTeamPlan(plan, cfg, envelope, base.ID, 8))
		})
	}
	var snapshot model.TeamExecutionSnapshot
	require.NoError(t, s.DB.First(&snapshot, "id = ?", p.Run.ConfigSnapshotID).Error)
	current, err := (TeamContextService{DB: s.DB}).Read(context.Background(), owner, p.Run.InputSnapshotID)
	require.NoError(t, err)
	input := TeamRoleBundleInput{Run: p.Run, Task: p.Task, Snapshot: snapshot, Context: *current, ActivityKind: p.Bundle.ActivityKind, AcceptanceIDs: p.Bundle.AcceptanceIDs, Inputs: p.Bundle.Inputs, NextAction: p.Bundle.Responsibility.NextAction, QuoteRef: p.Bundle.QuoteRef, Deadline: p.Bundle.Deadline}
	_, err = BuildRoleBundle(input)
	require.NoError(t, err)
	input.Task.StartedModelSteps = 1
	_, err = BuildRoleBundle(input)
	requireTeamContextError(t, err, "team_decomposition_prepare_invalid")
	require.NoError(t, validateTeamRoleTools(json.RawMessage(`[{"type":"function","name":"team_prepare_decomposition_baseline","parameters":{"type":"object"}}]`), []string{teamDecompositionPrepareTool}, ""))
	require.Error(t, validateTeamRoleTools(json.RawMessage(`[{"type":"function","name":"team_prepare_decomposition_baseline"}]`), []string{"read_file"}, ""))
}
