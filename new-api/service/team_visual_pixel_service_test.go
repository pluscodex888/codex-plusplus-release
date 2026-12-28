package service

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// All plans, source submissions, local ACKs, grants and operation rows below
// pass through the real service. PNG bytes and measured results are shared
// synthetic golden fixtures; this package does not run the native decoder.
type visualPixelServiceFixture struct {
	s                       TeamRunService
	contexts                TeamContextService
	owner                   TeamOwner
	runID                   string
	spec                    []byte
	plan                    dto.TeamPlan
	referencePNG, actualPNG []byte
	comparison              teamVisualPixelComparison
}

func visualPixelGolden(t *testing.T, name string) ([]byte, []byte, teamVisualPixelComparison) {
	t.Helper()
	dir := filepath.Join("..", "..", "..", "..", "tools", "team-visual", "testdata", "golden-v1")
	raw, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	require.NoError(t, err)
	var manifest struct {
		Cases []struct {
			Name, Reference, Actual string
			Expected                *teamVisualPixelComparison
		}
	}
	require.NoError(t, common.Unmarshal(raw, &manifest))
	for _, item := range manifest.Cases {
		if item.Name != name {
			continue
		}
		require.NotNil(t, item.Expected)
		reference, err := os.ReadFile(filepath.Join(dir, item.Reference))
		require.NoError(t, err)
		actual, err := os.ReadFile(filepath.Join(dir, item.Actual))
		require.NoError(t, err)
		require.Equal(t, item.Expected.ReferenceSHA256, TeamBytesDigest(reference))
		require.Equal(t, item.Expected.ActualSHA256, TeamBytesDigest(actual))
		return reference, actual, *item.Expected
	}
	t.Fatalf("missing shared golden %q", name)
	return nil, nil, teamVisualPixelComparison{}
}

func visualPixelCrop(t *testing.T, s TeamRunService, owner TeamOwner, grant *dto.TeamExecutionGrant, png []byte, path, key string) *model.TeamToolOperation {
	t.Helper()
	request, result := imageOperationSyntheticEvidence(t, "crop_image")
	var args map[string]any
	require.NoError(t, common.Unmarshal(request, &args))
	args["output_path"] = path
	facts := result["facts"].(teamImageOperationFacts)
	facts.Output.Path, facts.Output.SHA256, facts.Output.SizeBytes = path, TeamBytesDigest(png), int64(len(png))
	facts.Preview.SourceSHA256 = facts.Output.SHA256
	result["facts"] = facts
	result["artifacts"] = []any{map[string]any{"path": path, "digest": facts.Output.SHA256, "state": "completed"}}
	op, err := s.AdmitToolOperation(context.Background(), owner, grant.GrantID, grant.Token, "client1", key, "crop_image", mustImageEvidenceJSON(t, args))
	require.NoError(t, err)
	require.NoError(t, s.RecordToolResult(context.Background(), owner, op.ID, "client1", mustImageEvidenceJSON(t, result), "completed"))
	require.NoError(t, s.DB.First(op, "id = ?", op.ID).Error)
	return op
}

func newVisualPixelServiceFixture(t *testing.T, golden string, replay bool, additionalID bool, configure ...func(*model.TeamExecutionConfig)) *visualPixelServiceFixture {
	t.Helper()
	ctx := context.Background()
	referencePNG, actualPNG, comparison := visualPixelGolden(t, golden)
	old := newImageOperationEvidenceFixture(t)
	refOp := visualPixelCrop(t, old.s, old.owner, old.grant, referencePNG, "assets/reference.png", "historical-reference")
	candidate, prior := registerVisualSourcesFromEarlierRun(t, old.s, old.owner, old.grant.RunID, []dto.TeamVisualDesignImage{{ImageID: "reference", ArtifactRef: "artifact:" + refOp.ID + ":assets/reference.png", SHA256: TeamBytesDigest(referencePNG), WidthPX: 4, HeightPX: 3}})
	require.NoError(t, old.s.Cancel(ctx, old.owner, prior.ID))
	require.NoError(t, old.s.ReconcileQuiescence(ctx, old.owner, prior.ID, "client1"))
	var manifest dto.TeamVisualDesignManifest
	require.NoError(t, common.Unmarshal([]byte(candidate.ManifestRaw), &manifest))
	spec := teamVisualPixelSpec{Schema: "team-visual-pixel-spec/v1", Reference: teamVisualPixelSpecReference{SourceRunID: prior.ID, CandidateID: candidate.CandidateID, StateID: manifest.States[0].StateID}, Actual: teamVisualPixelSpecActual{SourceTaskKey: "code", Path: "assets/crop.png"}, DecoderProfile: teamVisualPixelProfile}
	specRaw := mustImageEvidenceJSON(t, spec)
	var binding model.TeamWorkspaceBinding
	require.NoError(t, old.s.DB.First(&binding, "id = ?", prior.BindingID).Error)
	var receipt model.TeamContextReceipt
	require.NoError(t, old.s.DB.First(&receipt, "id = ?", binding.LatestReceiptID).Error)
	var envelope dto.TeamContextEnvelope
	require.NoError(t, common.Unmarshal([]byte(receipt.EnvelopeJSON), &envelope))
	envelope.FileContext = append(envelope.FileContext, dto.TeamContextFile{Path: "docs/pixel-spec.json", State: "loaded", Body: string(specRaw), Digest: TeamBytesDigest(specRaw)})
	capability := teamVisualPixelCapability{Schema: "team-visual-pixel-comparison/v1", Mode: "review", ReadOnly: true, DecoderProfile: teamVisualPixelProfile, MaxSpecBytes: 16384, MaxBindings: 8, MaxFileBytes: 67108864, MaxTotalFileBytes: 134217728, MaxPixels: 16777216, MaxSide: 8192, MaxSpans: 4096, MaxResultBytes: 262144}
	envelope.ToolsCapabilities = mustImageEvidenceJSON(t, map[string]any{"tools": []string{"exec", "crop_image", teamVisualPixelTool}, "cancel": true, "visual_pixel_comparison": capability})
	envelope.CapabilitiesDigest, _ = TeamJSONDigest(envelope.ToolsCapabilities)
	envelope.BaseContextReceiptID, envelope.BaseDigest, envelope.IdempotencyKey = receipt.ID, receipt.Digest, "pixel-loaded-source-spec"
	envelope.ClientTurnID = "pixel-new-work"
	envelope.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: receipt.ID}
	loaded, err := old.contexts.Submit(ctx, old.owner, encodeTeamContext(t, envelope))
	require.NoError(t, err)
	config := model.TeamExecutionConfig{SchemaVersion: 1, TeamID: 11, TemplateID: 1, TemplateKey: model.TeamTemplateHeavy, TemplateRevision: 4, ExecutionConfigRevision: 4}
	for _, role := range []string{model.TeamRoleAssistant, model.TeamRoleMainProgram, model.TeamRoleRegressionTesting, model.TeamRoleLeadArt} {
		version := model.TeamRoleContractVersion
		if role == model.TeamRoleLeadArt {
			version = model.TeamLeadArtContractVersion
		}
		config.Roles = append(config.Roles, model.TeamExecutionRole{RoleKey: role, ContractVersion: version, EffectiveModel: "gpt-5.6-sol", BaseRole: role == model.TeamRoleAssistant, ActivationMode: "on_assignment"})
	}
	for _, configureConfig := range configure {
		configureConfig(&config)
	}
	configRaw := mustImageEvidenceJSON(t, config)
	require.NoError(t, old.s.DB.Create(&model.TeamExecutionSnapshot{ID: 4, TeamID: 11, UserID: old.owner.UserID, ExecutionConfigRevision: 4, TemplateRevision: 4, ConfigJSON: string(configRaw), Digest: TeamBytesDigest(configRaw)}).Error)
	require.NoError(t, old.s.DB.Model(&model.Team{}).Where("id = 11").Updates(map[string]any{"execution_config_revision": 4, "template_key": model.TeamTemplateHeavy}).Error)
	accepted, err := old.s.Start(ctx, old.owner, dto.TeamStartRequest{Model: "team:11", ContextReceiptID: loaded.SnapshotID, ClientTurnID: "pixel-new-work", IdempotencyKey: "pixel-new-work", Input: json.RawMessage(`"compare the accepted original pair"`), MaxModelSteps: 64, MaxCostQuota: 10000})
	require.NoError(t, err)
	ref := "file:docs/pixel-spec.json"
	rule := dto.TeamImageAcceptanceRule{AcceptanceID: "rgba", Kind: teamVisualPixelRule, SpecRef: ref, SpecSHA256: TeamBytesDigest(specRaw), CheckIDs: []string{teamVisualPixelCheck}}
	plan := simpleTeamPlan(loaded.SnapshotID)
	plan.ComplexityAssessment = complexityAssessment(teamComplexityRoutine)
	plan.ComplexityAssessment.EvidenceRefs = []string{"context:" + loaded.SnapshotID}
	plan.Tasks[0].ActivityKind, plan.Tasks[0].InputRefs = "discovery", []string{ref}
	plan.Tasks[0].InputBindings = []dto.TeamPlannedInputBinding{{Key: teamVisualPixelSpecKey, Ref: ref}}
	plan.Tasks[0].AcceptanceIDs, plan.Tasks[0].ImageAcceptanceRules = []string{"rgba"}, []dto.TeamImageAcceptanceRule{rule}
	if additionalID {
		plan.Tasks[0].AcceptanceIDs = append(plan.Tasks[0].AcceptanceIDs, "visual-layout")
		plan.Tasks[0].AcceptanceCriteria = append(plan.Tasks[0].AcceptanceCriteria, "Independent layout and visual acceptance")
	}
	plan.Tasks[0].AllowedTools, plan.Tasks[0].WritePaths, plan.Tasks[0].MaxModelSteps = []string{"crop_image"}, []string{"assets"}, 8
	plan.Tasks[1].ActivityKind, plan.Tasks[1].AcceptanceIDs = "discovery", []string{"review-report"}
	plan.Tasks[1].AllowedTools, plan.Tasks[1].MaxModelSteps = []string{"exec", teamVisualPixelTool}, 12
	plan.Tasks[1].InputBindings = []dto.TeamPlannedInputBinding{{Key: "candidate_artifacts", Ref: "task:code"}}
	finalDeps := []string{"test"}
	if replay {
		leadRule := rule
		leadRule.AcceptanceID = "lead-rgba"
		plan.Tasks = append(plan.Tasks,
			dto.TeamPlannedTask{TaskKey: "lead", RoleKey: model.TeamRoleLeadArt, ActivityKind: "discovery", Goal: "Check the independently accepted original artifact", InputRefs: []string{"task:code", ref}, InputBindings: []dto.TeamPlannedInputBinding{{Key: "candidate_assets", Ref: "task:code"}, {Key: teamVisualPixelSpecKey, Ref: ref}}, Dependencies: []string{"code"}, AcceptanceIDs: []string{"lead-rgba"}, AcceptanceCriteria: []string{"Independent replay of the same frozen original pair"}, ImageAcceptanceRules: []dto.TeamImageAcceptanceRule{leadRule}, AllowedTools: []string{teamVisualPixelTool}, MaxModelSteps: 8},
			dto.TeamPlannedTask{TaskKey: "review-lead", RoleKey: model.TeamRoleRegressionTesting, ActivityKind: "discovery", Goal: "Independently repeat the original pair", InputRefs: []string{"task:lead"}, InputBindings: []dto.TeamPlannedInputBinding{{Key: "candidate_artifacts", Ref: "task:lead"}}, Dependencies: []string{"lead"}, AcceptanceIDs: []string{"lead-review-report"}, AcceptanceCriteria: []string{"Record independent measurement"}, AllowedTools: []string{teamVisualPixelTool}, MaxModelSteps: 8})
		finalDeps = append(finalDeps, "review-lead")
	}
	plan.Tasks = append(plan.Tasks, dto.TeamPlannedTask{TaskKey: "final", RoleKey: model.TeamRoleAssistant, ActivityKind: "handoff", Goal: "Close only independently accepted work", Dependencies: finalDeps, InputRefs: []string{"task:test"}, AcceptanceIDs: []string{"project-close"}, AcceptanceCriteria: []string{"All source and review obligations closed"}, AllowedTools: []string{}, MaxModelSteps: 8})
	require.NoError(t, ValidateTeamPlanClosure(plan), "real replay plan must retain original independent acceptance edges")
	proposal, err := old.s.ProposePlan(ctx, old.owner, accepted.RunID, accepted.Version, plan)
	require.NoError(t, err)
	commitTeamRoleCandidate(t, old.s, old.contexts, old.owner, proposal)
	f := &visualPixelServiceFixture{s: old.s, contexts: old.contexts, owner: old.owner, runID: accepted.RunID, spec: specRaw, plan: plan, referencePNG: referencePNG, actualPNG: actualPNG, comparison: comparison}
	sourceBundle, sourceGrant := f.prepare(t, "code")
	op := visualPixelCrop(t, f.s, f.owner, sourceGrant, actualPNG, "assets/crop.png", "actual-crop")
	f.deliver(t, sourceBundle, sourceGrant, op, []dto.TeamRoleDeliverable{{ArtifactRef: "artifact:" + op.ID + ":assets/crop.png", Digest: TeamBytesDigest(actualPNG), Status: "draft", AcceptanceIDs: plan.Tasks[0].AcceptanceIDs}})
	return f
}

func (f *visualPixelServiceFixture) task(t *testing.T, key string) model.TeamTask {
	t.Helper()
	var task model.TeamTask
	require.NoError(t, f.s.DB.Where("run_id = ? AND task_key = ?", f.runID, key).First(&task).Error)
	return task
}

func (f *visualPixelServiceFixture) prepare(t *testing.T, key string) (*TeamRoleBundle, *dto.TeamExecutionGrant) {
	t.Helper()
	task := f.task(t, key)
	bundle, err := f.s.PrepareRoleBundleFromPlan(context.Background(), f.owner, f.runID, task.ID, "pixel-fixture-quote", time.Now().Unix()+600)
	require.NoError(t, err)
	require.True(t, bundle.Ready)
	grant, err := f.s.IssueGrant(context.Background(), f.owner, f.runID, task.ID, "client1")
	require.NoError(t, err)
	return bundle, grant
}

func (f *visualPixelServiceFixture) deliver(t *testing.T, bundle *TeamRoleBundle, grant *dto.TeamExecutionGrant, operation *model.TeamToolOperation, deliverables []dto.TeamRoleDeliverable) {
	t.Helper()
	result := dto.TeamRoleResult{SchemaVersion: 1, TaskID: grant.TaskID, RoleKey: grant.RoleKey, ContractVersion: bundle.Contract.ContractVersion, InputSnapshotID: bundle.InputSnapshotID, ActivityKind: bundle.ActivityKind, Outcome: "delivered", Summary: "Actual journal evidence; independent acceptance still required", NextRecipient: model.TeamRoleRegressionTesting, Deliverables: deliverables, Evidence: []dto.TeamRoleEvidence{{Source: "tool_journal", Version: operation.ResultDigest, ActualResultRef: "operation:" + operation.ID}}}
	if grant.RoleKey == model.TeamRoleRegressionTesting {
		result.NextRecipient = model.TeamRoleAssistant
	}
	raw := mustImageEvidenceJSON(t, result)
	step := teamCompletedJSONStep(t, f.s, f.owner, grant, "deliver-"+grant.TaskID, raw)
	candidate, err := f.s.SubmitRoleResult(context.Background(), f.owner, f.runID, TeamRoleSubmitRequest{GrantID: grant.GrantID, GrantToken: grant.Token, ClientInstanceID: "client1", ModelStepID: step.ID, Result: raw})
	require.NoError(t, err)
	commitTeamRoleCandidate(t, f.s, f.contexts, f.owner, candidate)
}

func visualPixelBundleBinding(t *testing.T, bundle *TeamRoleBundle) (TeamRoleInput, teamVisualPixelBinding) {
	t.Helper()
	var found []TeamRoleInput
	for _, input := range bundle.Inputs {
		if strings.HasPrefix(input.Key, teamVisualPixelInputPrefix) {
			found = append(found, input)
		}
	}
	require.Len(t, found, 1)
	binding, err := parseTeamVisualPixelBinding([]byte(found[0].Body))
	require.NoError(t, err)
	return found[0], *binding
}

func (f *visualPixelServiceFixture) compare(t *testing.T, bundle *TeamRoleBundle, grant *dto.TeamExecutionGrant, key, state string) (*model.TeamToolOperation, []byte) {
	t.Helper()
	input, binding := visualPixelBundleBinding(t, bundle)
	args := mustImageEvidenceJSON(t, teamVisualPixelArgs{BindingDigest: input.Digest})
	op, err := f.s.AdmitToolOperation(context.Background(), f.owner, grant.GrantID, grant.Token, "client1", key, teamVisualPixelTool, args)
	require.NoError(t, err)
	again, err := f.s.AdmitToolOperation(context.Background(), f.owner, grant.GrantID, grant.Token, "client1", key, teamVisualPixelTool, args)
	require.NoError(t, err)
	require.Equal(t, op.ID, again.ID)
	ready := func(path, sha string, size int64) teamVisualPixelFileObservation {
		return teamVisualPixelFileObservation{Path: path, ExpectedSHA256: sha, Status: "ready", ReasonCode: "ok", Observed: &teamVisualPixelObserved{SHA256: sha, SizeBytes: size}}
	}
	status, reason := "equal", "ok"
	if !f.comparison.Equal {
		status, reason = "different", "pixels_differ"
	}
	facts := teamVisualPixelFacts{Schema: "team-visual-pixel-comparison/v1", BindingDigest: input.Digest, DecoderProfile: teamVisualPixelProfile, Reference: ready(binding.Reference.Path, binding.Reference.SHA256, binding.Reference.SizeBytes), Actual: ready(binding.Actual.Path, binding.Actual.SHA256, binding.Actual.SizeBytes), Status: status, ReasonCode: reason, Comparison: &f.comparison}
	if state == "blocked" {
		facts.Actual.Status, facts.Actual.ReasonCode, facts.Actual.Observed = "blocked", "asset_missing", nil
		facts.Status, facts.ReasonCode, facts.Comparison = "blocked", "asset_missing", nil
		state = "completed"
	}
	raw := mustImageEvidenceJSON(t, teamVisualPixelResult{Success: true, Facts: facts})
	require.NoError(t, f.s.RecordToolResult(context.Background(), f.owner, op.ID, "client1", raw, state))
	require.NoError(t, f.s.DB.First(op, "id = ?", op.ID).Error)
	return op, raw
}

func (f *visualPixelServiceFixture) review(t *testing.T, grant *dto.TeamExecutionGrant, sourceKey, suffix string, refs []string) error {
	t.Helper()
	source := f.task(t, sourceKey)
	var submission model.TeamRoleSubmission
	require.NoError(t, f.s.DB.First(&submission, "task_id = ?", source.ID).Error)
	raw := mustImageEvidenceJSON(t, TeamReviewDecision{SubmissionID: submission.ID, ResultDigest: submission.ResultDigest, Decision: "accept", EvidenceRefs: refs, Reason: "Only the exact frozen criterion is independently observed"})
	step := teamCompletedJSONStep(t, f.s, f.owner, grant, suffix, raw)
	return f.s.AcceptRoleReview(context.Background(), f.owner, f.runID, grant.TaskID, step.ID, raw)
}

func TestTeamVisualPixelsServiceOriginalSourceToIndependentAcceptance(t *testing.T) {
	f := newVisualPixelServiceFixture(t, "same_pixels_distinct_idat", false, false)
	bundle, grant := f.prepare(t, "test")
	input, binding := visualPixelBundleBinding(t, bundle)
	require.Equal(t, "assigned_review", binding.Actual.Access)
	require.Equal(t, f.task(t, "code").ID, binding.ReviewTarget.TaskID)
	require.Equal(t, string(f.spec), binding.Spec.Body)
	require.NotEqual(t, binding.Reference.SHA256, binding.Actual.SHA256, "raw bytes can differ while every decoded RGBA pixel matches")
	require.Equal(t, []teamVisualPixelAcceptanceRule{{AcceptanceID: "rgba", Kind: teamVisualPixelRule, SpecRef: "file:docs/pixel-spec.json", SpecSHA256: TeamBytesDigest(f.spec), CheckIDs: []string{teamVisualPixelCheck}}}, binding.AcceptanceRules)
	require.Equal(t, input.Digest, TeamBytesDigest([]byte(input.Body)))
	op, _ := f.compare(t, bundle, grant, "independent-original-pair", "completed")
	// Reuse the exact same declared acceptance IDs for a different target.
	// Only the server-bound target may consume this actual journal operation.
	otherTarget := f.task(t, "code")
	otherTarget.ID = f.task(t, "final").ID
	filter, err := prepareTeamVisualPixelAcceptanceFilter(otherTarget)
	require.NoError(t, err)
	facts, err := teamRoleFacts(f.s.DB, f.task(t, "test"), *bundle)
	require.NoError(t, err)
	var ownFact *TeamRoleEvidenceFact
	for i := range facts {
		if facts[i].Ref == "operation:"+op.ID {
			ownFact = &facts[i]
		}
	}
	require.NotNil(t, ownFact)
	require.Equal(t, []string{"rgba"}, ownFact.AcceptanceIDs)
	wrongTarget, err := filter.factForTarget(f.s.DB, *ownFact)
	require.NoError(t, err)
	require.Empty(t, wrongTarget.TestOutcome)
	require.Empty(t, wrongTarget.AcceptanceIDs)
	require.NoError(t, f.review(t, grant, "code", "accept-exact-rgba", []string{"operation:" + op.ID}))
	require.Equal(t, "succeeded", f.task(t, "code").State)
	require.NotEqual(t, "succeeded", f.task(t, "test").State, "one source criterion never completes the reviewer or final project")
}

func TestTeamVisualPixelsServiceLeadArtAndIndependentOneLevelReplay(t *testing.T) {
	f := newVisualPixelServiceFixture(t, "same_bytes", true, false)
	bundle, grant := f.prepare(t, "test")
	op, _ := f.compare(t, bundle, grant, "source-independent", "completed")
	require.NoError(t, f.review(t, grant, "code", "accept-before-lead", []string{"operation:" + op.ID}))
	f.deliver(t, bundle, grant, op, nil)
	leadBundle, leadGrant := f.prepare(t, "lead")
	leadInput, leadBinding := visualPixelBundleBinding(t, leadBundle)
	require.Equal(t, "accepted_dependency", leadBinding.Actual.Access)
	require.Nil(t, leadBinding.ReviewTarget)
	require.Empty(t, leadBinding.AcceptanceRules)
	leadOp, _ := f.compare(t, leadBundle, leadGrant, "lead-actual-pair", "completed")
	f.deliver(t, leadBundle, leadGrant, leadOp, nil)
	reviewBundle, reviewGrant := f.prepare(t, "review-lead")
	_, replay := visualPixelBundleBinding(t, reviewBundle)
	require.Equal(t, leadGrant.TaskID, replay.ReviewTarget.TaskID)
	require.Equal(t, f.task(t, "code").ID, replay.Actual.TaskID)
	require.Equal(t, leadBinding.SpecOrigin, replay.SpecOrigin)
	require.Equal(t, leadBinding.Spec, replay.Spec)
	require.Equal(t, &teamVisualPixelReplayOrigin{OperationID: leadOp.ID, BindingDigest: leadInput.Digest, ResultDigest: leadOp.ResultDigest}, replay.ReplayOrigin)
	require.Equal(t, "lead-rgba", replay.AcceptanceRules[0].AcceptanceID)
	err := f.review(t, reviewGrant, "lead", "old-op-cannot-be-independent", []string{"operation:" + leadOp.ID})
	require.Error(t, err)
	newOp, _ := f.compare(t, reviewBundle, reviewGrant, "new-independent-pair", "completed")
	require.NotEqual(t, leadOp.ID, newOp.ID)
	require.NoError(t, f.review(t, reviewGrant, "lead", "accept-lead-exact-pair", []string{"operation:" + newOp.ID}))
	require.Equal(t, "succeeded", f.task(t, "lead").State)
	require.Equal(t, model.TeamRoleRegressionTesting, f.task(t, "lead").AcceptanceOwner)
}

func TestTeamVisualPixelsServiceNoPassFromDifferentBlockedUnknownOrOtherCriteria(t *testing.T) {
	for _, scenario := range []string{"different", "blocked", "unknown", "other-criterion"} {
		t.Run(scenario, func(t *testing.T) {
			golden, state := "same_bytes", "completed"
			if scenario == "different" {
				golden = "one_channel_delta_one"
			}
			if scenario == "blocked" || scenario == "unknown" {
				state = scenario
			}
			f := newVisualPixelServiceFixture(t, golden, false, scenario == "other-criterion")
			bundle, grant := f.prepare(t, "test")
			op, _ := f.compare(t, bundle, grant, "non-accepting-result", state)
			require.Error(t, f.review(t, grant, "code", "do-not-accept", []string{"operation:" + op.ID}))
			require.Equal(t, "handed_off", f.task(t, "code").State)
		})
	}
}

func TestTeamVisualPixelsServiceGenericPassCannotCoverExclusiveID(t *testing.T) {
	f := newVisualPixelServiceFixture(t, "same_bytes", false, false)
	_, grant := f.prepare(t, "test")
	op, err := f.s.AdmitToolOperation(context.Background(), f.owner, grant.GrantID, grant.Token, "client1", "generic-pass", "exec", []byte(`{"command":"fixture"}`))
	require.NoError(t, err)
	require.NoError(t, f.s.RecordToolResult(context.Background(), f.owner, op.ID, "client1", []byte(`{"test_outcome":"pass","acceptance_ids":["rgba"]}`), "completed"))
	requireTeamContextError(t, f.review(t, grant, "code", "generic-cannot-authorize-pixels", []string{"operation:" + op.ID}), "team_role_evidence_required")
	require.Equal(t, "handed_off", f.task(t, "code").State)
}

func TestTeamVisualPixelsServiceLegacyFactsAndOldMachineCannotClaimNewKind(t *testing.T) {
	fact := TeamRoleEvidenceFact{Kind: "tool_result", TestOutcome: "pass", AcceptanceIDs: []string{"rgba", "ordinary"}, ImageVerification: json.RawMessage(`{"schema":"team-image-verification/v1"}`)}
	for _, old := range []string{"", `{"historical_unknown_field":true}`, `{"image_acceptance_rules":[{"kind":"machine_image_v1","acceptance_id":"rgba"}]}`} {
		filter, err := prepareTeamVisualPixelAcceptanceFilter(model.TeamTask{Specification: model.TeamDocument(old)})
		require.NoError(t, err)
		got, err := filter.factForTarget(nil, fact)
		require.NoError(t, err)
		assert.Equal(t, fact, got)
	}
	raw := mustImageEvidenceJSON(t, dto.TeamPlannedTask{ImageAcceptanceRules: []dto.TeamImageAcceptanceRule{{Kind: teamVisualPixelRule, AcceptanceID: "rgba"}}})
	filter, err := prepareTeamVisualPixelAcceptanceFilter(model.TeamTask{Specification: model.TeamDocument(raw)})
	require.NoError(t, err)
	got, err := filter.factForTarget(nil, fact)
	require.NoError(t, err)
	require.Equal(t, []string{"ordinary"}, got.AcceptanceIDs)
	require.Equal(t, "pass", got.TestOutcome, "non-pixel criteria retain their old evidence semantics")
}

func TestTeamVisualPixelsServiceFrozenSourceAndScopeCannotBeSubstituted(t *testing.T) {
	for _, scenario := range []string{"original-plan-binding", "original-result", "dependency-edge", "review-owner", "candidate-owner", "frozen-request", "caller-path"} {
		t.Run(scenario, func(t *testing.T) {
			f := newVisualPixelServiceFixture(t, "same_bytes", false, false)
			bundle, grant := f.prepare(t, "test")
			input, binding := visualPixelBundleBinding(t, bundle)
			request := mustImageEvidenceJSON(t, teamVisualPixelArgs{BindingDigest: input.Digest})
			source := f.task(t, "code")
			switch scenario {
			case "original-plan-binding":
				var plan dto.TeamPlannedTask
				require.NoError(t, common.Unmarshal([]byte(source.Specification), &plan))
				plan.InputBindings = nil
				require.NoError(t, f.s.DB.Model(&source).Update("specification", string(mustImageEvidenceJSON(t, plan))).Error)
			case "original-result":
				require.NoError(t, f.s.DB.Model(&model.TeamRoleSubmission{}).Where("task_id = ?", source.ID).Update("result_digest", strings.Repeat("a", 64)).Error)
			case "dependency-edge":
				require.NoError(t, f.s.DB.Where("task_id = ? AND depends_on_id = ?", grant.TaskID, source.ID).Delete(&model.TeamTaskDependency{}).Error)
			case "review-owner":
				require.NoError(t, f.s.DB.Model(&source).Update("acceptance_owner", model.TeamRoleLeadArt).Error)
			case "candidate-owner":
				// Corrupt persisted provenance directly: the normal model hook
				// intentionally forbids all candidate updates.
				require.NoError(t, f.s.DB.Table("team_visual_design_candidates").Where("id = ?", binding.Reference.CandidateID).Update("owner_key", "foreign-owner").Error)
			case "caller-path":
				request = mustImageEvidenceJSON(t, map[string]any{"binding_digest": input.Digest, "path": "assets/other.png"})
			case "frozen-request":
				op, err := f.s.AdmitToolOperation(context.Background(), f.owner, grant.GrantID, grant.Token, "client1", "before-tamper", teamVisualPixelTool, request)
				require.NoError(t, err)
				require.NoError(t, f.s.DB.Model(op).Update("request_json", string(mustImageEvidenceJSON(t, teamVisualPixelArgs{BindingDigest: strings.Repeat("0", 64)}))).Error)
				require.NoError(t, f.s.DB.First(op, "id = ?", op.ID).Error)
				_, _, err = readTeamVisualPixelOperationBinding(f.s.DB, *op, false)
				require.Error(t, err)
				return
			}
			_, err := f.s.AdmitToolOperation(context.Background(), f.owner, grant.GrantID, grant.Token, "client1", "must-not-admit", teamVisualPixelTool, request)
			require.Error(t, err)
			var count int64
			require.NoError(t, f.s.DB.Model(&model.TeamToolOperation{}).Where("task_id = ? AND tool_name = ?", grant.TaskID, teamVisualPixelTool).Count(&count).Error)
			require.Zero(t, count)
		})
	}
}

func TestTeamVisualPixelsServiceNoSpecKeepsLegacyBundlePath(t *testing.T) {
	f := newImageOperationEvidenceFixture(t)
	var run model.TeamRun
	require.NoError(t, f.s.DB.First(&run, "id = ?", f.grant.RunID).Error)
	for _, legacy := range []string{"", "{\"historic_field\":\"unchanged\"}"} {
		require.NoError(t, f.s.DB.Model(&model.TeamTask{}).Where("id = ?", f.grant.TaskID).Update("specification", legacy).Error)
		inputs, err := f.s.prepareTeamVisualPixelInputs(context.Background(), f.owner, run, f.reviewer, dto.TeamPlannedTask{}, dto.TeamContextEnvelope{}, nil)
		require.NoError(t, err)
		require.Nil(t, inputs)
	}
	var gaps int64
	require.NoError(t, f.s.DB.Model(&model.TeamGap{}).Where("run_id = ?", run.ID).Count(&gaps).Error)
	require.Zero(t, gaps)
	require.True(t, teamVisualProtectionReadOnly(teamVisualPixelTool))
	require.False(t, teamVisualProtectionReadOnly("invented_compare_image_pixels"))
}

func TestTeamVisualPixelsServiceOwnedGapAndUnacceptedLeadDependency(t *testing.T) {
	for _, scenario := range []string{"capability", "tool-assignment", "unaccepted-source"} {
		t.Run(scenario, func(t *testing.T) {
			f := newVisualPixelServiceFixture(t, "same_bytes", true, false)
			var run model.TeamRun
			require.NoError(t, f.s.DB.First(&run, "id = ?", f.runID).Error)
			task := f.task(t, "test")
			var plan dto.TeamPlannedTask
			require.NoError(t, common.Unmarshal([]byte(task.Specification), &plan))
			var receipt model.TeamContextReceipt
			require.NoError(t, f.s.DB.First(&receipt, "id = ?", run.InputSnapshotID).Error)
			var envelope dto.TeamContextEnvelope
			require.NoError(t, common.Unmarshal([]byte(receipt.EnvelopeJSON), &envelope))
			code, owner := "team_visual_pixel_capability_missing", model.TeamRoleAssistant
			switch scenario {
			case "capability":
				envelope.ToolsCapabilities = mustImageEvidenceJSON(t, map[string]any{"tools": []string{teamVisualPixelTool}})
			case "tool-assignment":
				plan.AllowedTools = []string{"exec"}
				code = "team_visual_pixel_tool_not_assigned"
			case "unaccepted-source":
				task = f.task(t, "lead")
				require.NoError(t, common.Unmarshal([]byte(task.Specification), &plan))
				code, owner = "team_visual_pixel_source_unavailable", model.TeamRoleLeadArt
			}
			_, err := f.s.prepareTeamVisualPixelInputs(context.Background(), f.owner, run, task, plan, envelope, nil)
			requireTeamContextError(t, err, code)
			var gap model.TeamGap
			require.NoError(t, f.s.DB.Where("run_id = ? AND task_id = ?", run.ID, task.ID).First(&gap).Error)
			require.Equal(t, owner, gap.ResolutionOwner)
			require.Equal(t, "handed_off", f.task(t, "code").State)
		})
	}
}

// Continuation rows are explicit authorization fixtures, as in the existing
// review tests. Original delivery and the new comparison use real operations.
func TestTeamVisualPixelsServiceHistoricalReviewRequiresOriginalContinuationMap(t *testing.T) {
	for _, authorized := range []bool{true, false} {
		t.Run(map[bool]string{true: "assigned", false: "unmapped"}[authorized], func(t *testing.T) {
			f := newVisualPixelServiceFixture(t, "same_bytes", false, false)
			var run model.TeamRun
			require.NoError(t, f.s.DB.First(&run, "id = ?", f.runID).Error)
			source, reviewer := f.task(t, "code"), f.task(t, "test")
			var submission model.TeamRoleSubmission
			require.NoError(t, f.s.DB.First(&submission, "task_id = ?", source.ID).Error)
			var original model.TeamRoleBundleRecord
			require.NoError(t, f.s.DB.First(&original, "task_id = ?", source.ID).Error)
			run.Version++
			run.WorkerEpoch++
			run.ContextContinuationID = common.GetUUID()
			require.NoError(t, f.s.DB.Save(&run).Error)
			require.NoError(t, f.s.DB.Model(&reviewer).Update("state", "canceled").Error)
			reviewer.ID, reviewer.PlanVersion, reviewer.WorkerEpoch, reviewer.State = common.GetUUID(), run.Version, run.WorkerEpoch, "ready"
			var plan dto.TeamPlannedTask
			require.NoError(t, common.Unmarshal([]byte(reviewer.Specification), &plan))
			plan.InputRefs = []string{"continuation:" + source.ID}
			plan.InputBindings = []dto.TeamPlannedInputBinding{{Key: "candidate_artifacts", Ref: plan.InputRefs[0]}}
			reviewer.Specification = model.TeamDocument(mustImageEvidenceJSON(t, plan))
			require.NoError(t, f.s.DB.Create(&reviewer).Error)
			require.NoError(t, f.s.DB.Create(&model.TeamTaskDependency{RunID: run.ID, TaskID: reviewer.ID, DependsOnID: source.ID}).Error)
			digest, err := TeamJSONDigest([]byte(source.Specification))
			require.NoError(t, err)
			obligation := model.TeamContextContinuationObligation{TaskID: source.ID, TaskKey: source.TaskKey, RoleKey: source.RoleKey, TaskState: source.State, SpecificationDigest: digest, SourcePlanVersion: source.PlanVersion, SubmissionID: submission.ID, SubmissionState: submission.State, ResultDigest: submission.ResultDigest, SourceBundleID: original.ID, SourceBundleDigest: original.Digest, AcceptanceOwner: source.AcceptanceOwner, AcceptanceIDs: []string{"rgba"}}
			bindings := []model.TeamContextContinuationReviewBinding{}
			if authorized {
				bindings = append(bindings, model.TeamContextContinuationReviewBinding{SourceTaskID: source.ID, ReviewTaskID: reviewer.ID})
			}
			continuation := model.TeamContextContinuation{ID: run.ContextContinuationID, RunID: run.ID, TriggerCandidateID: run.AcceptedCandidateID, CommittedReceiptID: run.InputSnapshotID, RegistryDigest: TeamBytesDigest([]byte("explicit continuation fixture")), SourcePlanVersion: source.PlanVersion, TargetPlanVersion: run.Version, State: "accepted", ObligationsJSON: model.TeamDocument(mustImageEvidenceJSON(t, []model.TeamContextContinuationObligation{obligation})), ReviewBindingsJSON: model.TeamDocument(mustImageEvidenceJSON(t, bindings))}
			require.NoError(t, f.s.DB.Create(&continuation).Error)
			bundle, err := f.s.PrepareRoleBundleFromPlan(context.Background(), f.owner, run.ID, reviewer.ID, "continuation-quote", time.Now().Unix()+600)
			if !authorized {
				require.Error(t, err)
				require.Nil(t, bundle)
				return
			}
			require.NoError(t, err)
			_, binding := visualPixelBundleBinding(t, bundle)
			require.Equal(t, source.PlanVersion, binding.Actual.PlanVersion)
			require.Equal(t, run.Version, binding.Scope.PlanVersion)
			require.Equal(t, original.Digest, binding.SpecOrigin.SourceBundleDigest)
			grant, err := f.s.IssueGrant(context.Background(), f.owner, run.ID, reviewer.ID, "client1")
			require.NoError(t, err)
			op, _ := f.compare(t, bundle, grant, "new-continuation-comparison", "completed")
			require.NoError(t, f.review(t, grant, "code", "accept-original-obligation", []string{"operation:" + op.ID}))
		})
	}
}
