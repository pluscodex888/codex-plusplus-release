package service

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func fullTeamBaselineForContext(t *testing.T, projectID string) dto.TeamDecompositionBaseline {
	t.Helper()
	b := dto.TeamDecompositionBaseline{SchemaVersion: 1, State: "candidate", ProjectID: projectID,
		BlueprintID: "blueprint-full", Revision: 1, ScopeDigest: strings.Repeat("b", 64),
		Boundaries: []dto.TeamDecompositionBoundary{{BoundaryID: "boundary-api", Name: "API 与客户端", Surfaces: []string{"api", "client"}, Scope: "shared contract"}},
		Tasks: []dto.TeamDecompositionTask{{TaskID: "implement-api", Goal: "implement the agreed boundary", Dependencies: []string{}, ExecutionOwner: model.TeamRoleMainProgram,
			AcceptanceOwner: model.TeamRoleRegressionTesting, InputRefs: []string{"context:loaded"}, OutputRefs: []string{"planned:implementation"},
			InterfaceContract: "versioned API", AcceptanceIDs: []string{"api-compatible"}, WriteScope: []string{"src"}, NextAction: "assistant plans implementation"}},
		Risks:         []dto.TeamDecompositionRisk{{Risk: "protocol drift", Impact: "incompatible clients", Owner: model.TeamRoleMainProgram, ResumeCondition: "contract agreed"}},
		KnownUnknowns: []string{"runtime versions"}, BudgetEstimate: "bounded implementation and independent review", NextAction: "return candidate to assistant"}
	bytes, err := common.Marshal(b)
	require.NoError(t, err)
	b.Digest, err = TeamJSONDigest(bytes)
	require.NoError(t, err)
	return b
}

func baselineContextBytes(t *testing.T, baseline any) string {
	t.Helper()
	b, err := json.MarshalIndent(map[string]any{"schema_version": 1, "decomposition_baseline": baseline}, "", "  ")
	require.NoError(t, err)
	return " \n" + string(b) + "\n"
}

func TestTeamDecompositionBaselineFullAndLegacyRouting(t *testing.T) {
	projectID := strings.Repeat("a", 32)
	full := fullTeamBaselineForContext(t, projectID)
	confirmed := full
	confirmed.State = "confirmed" // Explicit client state, never promoted by decoding/ACK.
	draft := full
	draft.State = "draft"
	legacy := map[string]any{"state": "confirmed", "blueprint_id": "legacy", "revision": 1, "digest": full.Digest, "scope_digest": full.ScopeDigest}
	legacyStatus := map[string]any{"status": "confirmed", "blueprint_id": "legacy", "revision": 1, "digest": full.Digest}
	legacyCandidate := map[string]any{"state": "candidate", "status": "confirmed", "blueprint_id": "legacy", "revision": 1, "digest": full.Digest}
	for _, tc := range []struct {
		name      string
		value     any
		confirmed bool
	}{
		{"full-candidate", full, false}, {"full-confirmed", confirmed, true}, {"full-draft", draft, false},
		{"legacy-state", legacy, true}, {"legacy-status", legacyStatus, true}, {"legacy-state-precedes-status", legacyCandidate, false}, {"null", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := baselineContextBytes(t, tc.value)
			before := raw
			got, err := confirmedTeamDecompositionBaseline(raw, projectID)
			require.NoError(t, err)
			require.Equal(t, tc.confirmed, got)
			envelope := complexityEnvelope(raw)
			envelope.ProjectID = projectID
			plan := dto.TeamPlan{Version: 1, Action: "create"}
			err = validateTeamComplexityRouting(plan, model.TeamExecutionConfig{TemplateKey: model.TeamTemplateHeavy}, envelope, "receipt", nil)
			if tc.confirmed {
				require.NoError(t, err)
				plan.Tasks = []dto.TeamPlannedTask{initialDecompositionTask()}
				requireTeamContextError(t, validateTeamComplexityRouting(plan, model.TeamExecutionConfig{TemplateKey: model.TeamTemplateHeavy}, envelope, "receipt", nil), "team_decomposition_duplicate")
			} else {
				requireTeamContextError(t, err, "team_complexity_assessment_required")
			}
			require.Equal(t, before, raw, "decoding must not serialize the original HANDOFF")
		})
	}
}

func TestTeamDecompositionBaselineFullRejectsAmbiguousOrForeignContext(t *testing.T) {
	projectID := strings.Repeat("a", 32)
	b := fullTeamBaselineForContext(t, projectID)
	b.State = "confirmed"
	raw, err := common.Marshal(b)
	require.NoError(t, err)
	for _, tc := range []struct{ name, raw string }{
		{"root-unknown", strings.Replace(string(raw), `"schema_version":1`, `"schema_version":1,"unexpected":true`, 1)},
		{"boundary-unknown", strings.Replace(string(raw), `"boundary_id":`, `"unexpected":true,"boundary_id":`, 1)},
		{"task-unknown", strings.Replace(string(raw), `"task_id":`, `"unexpected":true,"task_id":`, 1)},
		{"risk-unknown", strings.Replace(string(raw), `"risk":`, `"unexpected":true,"risk":`, 1)},
		{"duplicate-root", strings.Replace(string(raw), `"revision":1`, `"revision":1,"revision":2`, 1)},
		{"duplicate-nested", strings.Replace(string(raw), `"task_id":`, `"task_id":"other","task_id":`, 1)},
		{"schema-zero", strings.Replace(string(raw), `"schema_version":1`, `"schema_version":0`, 1)},
		{"schema-missing", strings.Replace(string(raw), `"schema_version":1,`, ``, 1)},
		{"cross-project-confirmed", strings.Replace(string(raw), projectID, strings.Repeat("c", 32), 1)},
		{"cross-project-candidate", strings.Replace(strings.Replace(string(raw), projectID, strings.Repeat("c", 32), 1), `"confirmed"`, `"candidate"`, 1)},
		{"legacy-status-in-full", strings.Replace(string(raw), `"state":"confirmed"`, `"state":"candidate","status":"confirmed"`, 1)},
		{"confirmed-missing-identity", strings.Replace(string(raw), `"blueprint_id":"blueprint-full"`, `"blueprint_id":""`, 1)},
		{"legacy-unknown", `{"state":"confirmed","blueprint_id":"legacy","revision":1,"digest":"` + b.Digest + `","unexpected":true}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := confirmedTeamDecompositionBaseline(`{"decomposition_baseline":`+tc.raw+`}`, projectID)
			require.Error(t, err)
			require.False(t, got)
		})
	}
}

func initialDecompositionGrantFixture(t *testing.T, prepareTool ...bool) (TeamRunService, TeamContextService, TeamOwner, model.TeamExecutionConfig, model.TeamTask) {
	t.Helper()
	ctx := context.Background()
	s, contexts, owner, envelope, receipt := teamRunFixture(t)
	if len(prepareTool) > 0 && prepareTool[0] {
		envelope.BaseContextReceiptID, envelope.BaseDigest = receipt.SnapshotID, receipt.Digest
		envelope.IdempotencyKey = "prepare-capability"
		envelope.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: receipt.SnapshotID}
		envelope.ToolsCapabilities = json.RawMessage(`{"tools":["exec","apply_patch","prepare_decomposition_baseline"],"cancel":true}`)
		var err error
		envelope.CapabilitiesDigest, err = TeamJSONDigest(envelope.ToolsCapabilities)
		require.NoError(t, err)
		receipt, err = contexts.Submit(ctx, owner, encodeTeamContext(t, envelope))
		require.NoError(t, err)
	}
	// Freeze a heavy configuration before Start. All later calls use its actual snapshot.
	var snapshot model.TeamExecutionSnapshot
	require.NoError(t, s.DB.First(&snapshot, "id = ?", 1).Error)
	var config model.TeamExecutionConfig
	require.NoError(t, common.Unmarshal([]byte(snapshot.ConfigJSON), &config))
	config.TemplateKey = model.TeamTemplateHeavy
	config.ExecutionConfigRevision++
	configBytes, err := common.Marshal(config)
	require.NoError(t, err)
	require.NoError(t, s.DB.Create(&model.TeamExecutionSnapshot{ID: 2, TeamID: snapshot.TeamID, UserID: snapshot.UserID,
		ExecutionConfigRevision: config.ExecutionConfigRevision, TemplateRevision: snapshot.TemplateRevision,
		ConfigJSON: string(configBytes), Digest: TeamBytesDigest(configBytes)}).Error)
	require.NoError(t, s.DB.Model(&model.Team{}).Where("id = ?", snapshot.TeamID).
		Updates(map[string]any{"execution_config_revision": config.ExecutionConfigRevision, "template_key": model.TeamTemplateHeavy}).Error)
	run, _ := startTeamRun(t, s, owner, receipt)
	assessment := complexityAssessment(teamComplexityComplex)
	assessment.EvidenceRefs = []string{"context:" + receipt.SnapshotID}
	taskSpec := initialDecompositionTask()
	if len(prepareTool) > 0 && prepareTool[0] {
		taskSpec.AllowedTools = []string{teamDecompositionPrepareTool}
	}
	taskSpec.InputRefs = []string{"context:" + receipt.SnapshotID}
	plan := dto.TeamPlan{Version: 1, Action: "create", Summary: "bounded first decomposition", ComplexityAssessment: assessment, Tasks: []dto.TeamPlannedTask{taskSpec}}
	planCandidate, err := s.ProposePlan(ctx, owner, run.RunID, run.Version, plan)
	require.NoError(t, err)
	commitTeamRoleCandidate(t, s, contexts, owner, planCandidate)
	var task model.TeamTask
	require.NoError(t, s.DB.Where("run_id = ? AND purpose = ?", run.RunID, teamInitialDecomposition).First(&task).Error)
	require.NoError(t, s.DB.AutoMigrate(&model.TeamRoleQuote{}, &model.Channel{}, &model.Ability{}))
	require.NoError(t, s.DB.Create(&model.Channel{Id: 950, Type: 1, Name: "initial expert", Status: common.ChannelStatusEnabled, Models: task.Model, Group: "default"}).Error)
	require.NoError(t, s.DB.Create(&model.Ability{Group: "default", Model: task.Model, ChannelId: 950, Enabled: true}).Error)
	current, err := s.Read(ctx, owner, run.RunID)
	require.NoError(t, err)
	prices := []byte(`{"default":{"model_price":0.001}}`)
	priceDigest, err := TeamJSONDigest(prices)
	require.NoError(t, err)
	quote := model.TeamRoleQuote{ID: common.GetUUID(), OwnerKey: current.OwnerKey, RunID: current.ID, TaskID: task.ID,
		InputSnapshotID: current.InputSnapshotID, Model: task.Model, ReasoningEffort: task.ReasoningEffort, PricesJSON: model.TeamDocument(prices),
		PriceDigest: priceDigest, EstimatedQuota: 100, ExpiresAt: time.Now().Unix() + 600, CreatedAt: time.Now().Unix()}
	require.NoError(t, s.DB.Create(&quote).Error)
	bound, err := s.PrepareRoleBundleFromPlan(ctx, owner, run.RunID, task.ID, quote.ID, quote.ExpiresAt)
	require.NoError(t, err)
	require.True(t, bound.Ready)
	return s, contexts, owner, config, task
}

func TestTeamDecompositionBaselineActualRoleHandoffACKKeepsFullCandidateBytes(t *testing.T) {
	ctx := context.Background()
	s, contexts, owner, config, task := initialDecompositionGrantFixture(t)
	require.NoError(t, s.EnsureExpertClaimForTask(ctx, owner, task.RunID, task.ID))
	grant, err := s.IssueGrant(ctx, owner, task.RunID, task.ID, "client1")
	require.NoError(t, err)
	prepared, err := s.ReadRoleBundle(ctx, owner, task.RunID, task.ID)
	require.NoError(t, err)
	baseline := fullTeamBaselineForContext(t, prepared.Bundle.ProjectID)
	result := dto.TeamRoleResult{SchemaVersion: 1, TaskID: task.ID, RoleKey: task.RoleKey, ContractVersion: model.TeamRoleContractVersion,
		InputSnapshotID: prepared.Bundle.InputSnapshotID, ActivityKind: prepared.Bundle.ActivityKind, Outcome: "delivered", Summary: "bounded blueprint candidate; no implementation performed",
		NextRecipient: model.TeamRoleAssistant, DecompositionBaseline: &baseline,
		TestResults: []dto.TeamRoleTestResult{{AcceptanceID: prepared.Bundle.AcceptanceIDs[0], Status: "not_run", Reason: "candidate proposal is not an implementation test"}}}
	resultRaw, err := common.Marshal(result)
	require.NoError(t, err)
	step := teamCompletedJSONStep(t, s, owner, grant, "full-baseline-result", resultRaw)
	candidate, err := s.SubmitRoleResult(ctx, owner, task.RunID, TeamRoleSubmitRequest{GrantID: grant.GrantID, GrantToken: grant.Token, ClientInstanceID: "client1", ModelStepID: step.ID, Result: resultRaw})
	require.NoError(t, err)
	original := string(candidate.Content)
	committed := commitTeamRoleCandidate(t, s, contexts, owner, candidate)
	stored, err := contexts.Read(ctx, owner, committed.SnapshotID)
	require.NoError(t, err)
	var envelope dto.TeamContextEnvelope
	require.NoError(t, common.Unmarshal([]byte(stored.EnvelopeJSON), &envelope))
	require.Equal(t, original, envelope.Handoff.Content)
	require.Equal(t, candidate.FileDigest, TeamBytesDigest([]byte(envelope.Handoff.Content)))
	confirmed, err := confirmedTeamDecompositionBaseline(envelope.Handoff.Content, stored.ProjectID)
	require.NoError(t, err)
	require.False(t, confirmed, "ordinary local ACK must not confirm the expert's candidate")
	requireTeamContextError(t, validateTeamComplexityRouting(dto.TeamPlan{Version: 1, Action: "continue"}, config, envelope, committed.SnapshotID, nil), "team_complexity_assessment_required")
	var reread model.TeamHandoffCandidate
	require.NoError(t, s.DB.First(&reread, "id = ?", candidate.ID).Error)
	require.Equal(t, "accepted", reread.State)
	require.Equal(t, original, string(reread.Content))
	var submission model.TeamRoleSubmission
	require.NoError(t, s.DB.Where("candidate_id = ?", candidate.ID).First(&submission).Error)
	require.Equal(t, resultRaw, []byte(submission.ResultJSON), "original completed RoleResult bytes remain immutable")
}
