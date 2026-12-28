package service

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

// Service authority is real; model/tool measurements and human events are
// explicit fixtures. The optional native joint can replace the producer
// boundary using these same frozen inputs while this database remains alive.
type visualCompositionServiceFixture struct {
	visualPixelServiceFixture
	source        model.TeamTask
	sourceOps     []*model.TeamToolOperation
	layers        [][]byte
	visual        *visualConfirmationFixture
	decision      *dto.TeamVisualDecisionResponse
	recipe        []byte
	composeBundle *TeamRoleBundle
	composeGrant  *dto.TeamExecutionGrant
}

func compositionServicePNG(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "tools", "team-visual", "testdata", "composition-joint-v1", name))
	require.NoError(t, err)
	return raw
}

func compositionServiceCrop(t *testing.T, f *visualCompositionServiceFixture, g *dto.TeamExecutionGrant, png []byte, path, key string, w, h int) *model.TeamToolOperation {
	t.Helper()
	request, result := imageOperationSyntheticEvidence(t, "crop_image")
	var args map[string]any
	require.NoError(t, common.Unmarshal(request, &args))
	rect := teamImageOperationRect{X: 0, Y: 0, Width: w, Height: h}
	args["output_path"], args["rect"] = path, rect
	facts := result["facts"].(teamImageOperationFacts)
	if w > facts.Source.Width || h > facts.Source.Height {
		// Large integration references use the supplied real PNG as both the
		// fixture's source and identity crop. Preserve all small legacy fixtures.
		facts.Source.Width, facts.Source.Height = w, h
		facts.Source.SHA256, facts.Source.SizeBytes = TeamBytesDigest(png), int64(len(png))
		facts.Source.HasTransparency, facts.Source.AlphaMin, facts.Source.AlphaMax = false, 255, 255
		facts.Output.SourceSHA256 = facts.Source.SHA256
		args["source_sha256"] = facts.Source.SHA256
	}
	facts.Output.Path, facts.Output.SHA256, facts.Output.SizeBytes = path, TeamBytesDigest(png), int64(len(png))
	facts.Output.Width, facts.Output.Height, facts.Output.Rect = w, h, &rect
	facts.Output.HasTransparency, facts.Output.AlphaMin, facts.Output.AlphaMax = false, 255, 255
	if strings.HasSuffix(path, "blue-square.png") {
		facts.Output.HasTransparency, facts.Output.AlphaMin, facts.Output.AlphaMax = true, 128, 128
	}
	facts.Preview.SourceSHA256, facts.Preview.Width, facts.Preview.Height = facts.Output.SHA256, w, h
	if side := max(w, h); side > 256 {
		facts.Preview.Width, facts.Preview.Height = max(1, w*256/side), max(1, h*256/side)
	}
	result["facts"], result["artifacts"] = facts, []any{map[string]any{"path": path, "digest": facts.Output.SHA256, "state": "completed"}}
	op, err := f.s.AdmitToolOperation(t.Context(), f.owner, g.GrantID, g.Token, "client1", key, "crop_image", mustImageEvidenceJSON(t, args))
	require.NoError(t, err)
	require.NoError(t, f.s.RecordToolResult(t.Context(), f.owner, op.ID, "client1", mustImageEvidenceJSON(t, result), "completed"))
	require.NoError(t, f.s.DB.First(op, "id = ?", op.ID).Error)
	return op
}

func compositionServiceCapabilities(t *testing.T) json.RawMessage {
	t.Helper()
	e := compositionWireExample(t)
	return mustImageEvidenceJSON(t, map[string]any{
		"tools":                                  []string{"write_file", "create_file", "read_file", "inspect_image", "crop_image", "exec", teamVisualCompositionTool, teamVisualPixelTool},
		"context_document_registry":              map[string]any{"schema": "document_registry/v1", "write_evidence": "fixed-context-write/v1"},
		"image_verification_spec_versions":       []string{teamImageVerificationSpecV2},
		"visual_operation_begin":                 map[string]any{"schema": dto.TeamVisualOperationBeginSchema, "tools": []string{"write_file", "create_file", teamVisualCompositionTool}},
		"visual_asset_composition":               e["capability"],
		"visual_composition_recipe_registration": e["registration_capability"],
		"visual_comparison_spec_registration":    map[string]any{"schema": "team-visual-comparison-spec-registration/v1", "kind": teamVisualPixelSpecKey, "spec_schema": "team-visual-pixel-spec/v1", "max_spec_bytes": 16384},
		"visual_pixel_comparison":                teamVisualPixelCapability{Schema: "team-visual-pixel-comparison/v1", Mode: "review", ReadOnly: true, DecoderProfile: teamVisualPixelProfile, MaxSpecBytes: 16384, MaxBindings: 8, MaxFileBytes: 67108864, MaxTotalFileBytes: 134217728, MaxPixels: 16777216, MaxSide: 8192, MaxSpans: 4096, MaxResultBytes: 262144},
	})
}

// The original two layers are accepted before the protected implementation
// scope is installed. A later plan must explicitly authorize historical reads;
// it cannot reacquire a crop grant or silently move these originals forward.
func newVisualCompositionSourceFixture(t *testing.T, sourceFiles ...teamVisualPixelSpecFile) (*visualCompositionServiceFixture, dto.TeamVisualDesignManifest, contextOutputFixture) {
	return newVisualCompositionSourceFixtureWithReference(t, 3, 2, sourceFiles...)
}

// Real-browser handoffs require a usable viewport. Keep the original 3x2
// protocol fixture untouched; register the matching actual PNG for larger ones.
func newVisualCompositionSourceFixtureWithReference(t *testing.T, referenceWidth, referenceHeight int, sourceFiles ...teamVisualPixelSpecFile) (*visualCompositionServiceFixture, dto.TeamVisualDesignManifest, contextOutputFixture) {
	return newVisualCompositionSourceFixtureWithLayout(t, referenceWidth, referenceHeight, nil, sourceFiles...)
}

// A project layout document is frozen before the candidate is approved. It is
// independent of the later rendered page, rather than inferred from its pixels.
func newVisualCompositionSourceFixtureWithLayout(t *testing.T, referenceWidth, referenceHeight int, layout *teamVisualPixelSpecFile, sourceFiles ...teamVisualPixelSpecFile) (*visualCompositionServiceFixture, dto.TeamVisualDesignManifest, contextOutputFixture) {
	t.Helper()
	ctx := t.Context()
	s, contexts, owner, envelope, receipt := teamRunFixture(t)
	require.NoError(t, s.DB.AutoMigrate(&model.TeamVisualDesignCandidate{}, &model.TeamVisualDecisionScope{}, &model.TeamVisualDisplayChallenge{}, &model.TeamVisualDecisionRecord{}, &model.TeamVisualStateAuthorization{}))
	var old model.TeamExecutionSnapshot
	require.NoError(t, s.DB.First(&old, 1).Error)
	var config model.TeamExecutionConfig
	require.NoError(t, common.Unmarshal([]byte(old.ConfigJSON), &config))
	config.TemplateKey, config.ExecutionConfigRevision = model.TeamTemplateHeavy, 2
	config.Roles = append(config.Roles, model.TeamExecutionRole{RoleKey: model.TeamRoleLeadArt, EffectiveModel: "gpt-5.6-sol", ContractVersion: model.TeamLeadArtContractVersion})
	configRaw := mustImageEvidenceJSON(t, config)
	old.ID, old.ExecutionConfigRevision = 0, 2
	old.ConfigJSON, old.Digest = string(configRaw), TeamBytesDigest(configRaw)
	require.NoError(t, s.DB.Create(&old).Error)
	require.NoError(t, s.DB.Model(&model.Team{}).Where("id = ?", 11).Update("execution_config_revision", 2).Error)
	envelope.ToolsCapabilities = compositionServiceCapabilities(t)
	if len(sourceFiles) > 0 {
		envelope.ToolsCapabilities = runtimePageCaptureCapabilities(t)
	}
	envelope.CapabilitiesDigest, _ = TeamJSONDigest(envelope.ToolsCapabilities)
	requirements := visualProtectionGolden(t, "requirements.txt")
	envelope.FileContext = append(envelope.FileContext, dto.TeamContextFile{Path: "docs/business.md", Scope: "project", State: "loaded", Body: string(requirements), Digest: TeamBytesDigest(requirements)})
	manifest, _, _ := visualDesignFixture(t)
	spec := visualProtectionGolden(t, "spec-v2.json")
	parsed, err := parseTeamImageVerificationSpec(spec)
	require.NoError(t, err)
	manifest.BaselineID, manifest.Revision = parsed.VisualScope.BaselineID, parsed.VisualScope.Revision
	manifest.RequirementIDs = []string{}
	seenReq, seenFiles := map[string]bool{}, map[string]bool{}
	if layout != nil {
		require.Equal(t, TeamBytesDigest([]byte(layout.Body)), layout.SHA256)
		envelope.FileContext = append(envelope.FileContext, dto.TeamContextFile{Path: layout.Path, Scope: "project", State: "loaded", Body: layout.Body, Digest: layout.SHA256})
		seenFiles[layout.Path] = true
	}
	for i, state := range parsed.VisualScope.States {
		manifest.States[i].StateID, manifest.States[i].PageID = state.StateID, state.PageID
		manifest.States[i].RequirementIDs = []string{}
		for _, doc := range state.RequirementDocuments {
			manifest.States[i].RequirementIDs = append(manifest.States[i].RequirementIDs, doc.RequirementID)
			if !seenReq[doc.RequirementID] {
				manifest.RequirementIDs = append(manifest.RequirementIDs, doc.RequirementID)
				seenReq[doc.RequirementID] = true
			}
		}
		manifest.States[i].LayerSpecification = dto.TeamVisualDesignDocumentRef{Ref: "file:docs/image-spec.json", SHA256: TeamBytesDigest(spec)}
		if layout != nil {
			manifest.States[i].DataLayoutContract = dto.TeamVisualDesignDocumentRef{Ref: "file:" + layout.Path, SHA256: layout.SHA256}
			// This optional page fixture must freeze the same viewport as its
			// layout and reference image, not retain the generic 1280x720 seed.
			manifest.States[i].Environment.ViewportWidth = int64(referenceWidth)
			manifest.States[i].Environment.ViewportHeight = int64(referenceHeight)
		}
		for _, doc := range []dto.TeamVisualDesignDocumentRef{manifest.States[i].Environment.Document, manifest.States[i].DataFixture, manifest.States[i].DataLayoutContract} {
			p := strings.TrimPrefix(doc.Ref, "file:")
			if !seenFiles[p] {
				envelope.FileContext = append(envelope.FileContext, dto.TeamContextFile{Path: p, Scope: "project", State: "loaded", Body: p, Digest: TeamBytesDigest([]byte(p))})
				seenFiles[p] = true
			}
		}
	}
	envelope.BaseContextReceiptID, envelope.BaseDigest, envelope.IdempotencyKey = receipt.SnapshotID, receipt.Digest, "composition-capabilities"
	envelope.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: receipt.SnapshotID}
	receipt, err = contexts.Submit(ctx, owner, encodeTeamContext(t, envelope))
	require.NoError(t, err)
	accepted, err := s.Start(ctx, owner, dto.TeamStartRequest{Model: "team:11", ContextReceiptID: receipt.SnapshotID, ClientTurnID: envelope.ClientTurnID, IdempotencyKey: "composition-start", Input: []byte(`"compose the independently accepted PNG layers"`), MaxModelSteps: 64, MaxCostQuota: 10000})
	require.NoError(t, err)
	f := &visualCompositionServiceFixture{visualPixelServiceFixture: visualPixelServiceFixture{s: s, contexts: contexts, owner: owner, runID: accepted.RunID}, layers: [][]byte{compositionServicePNG(t, "red-strip.png"), compositionServicePNG(t, "blue-square.png")}}
	f.referencePNG = compositionServicePNG(t, "reference.png")
	if referenceWidth != 3 || referenceHeight != 2 {
		require.GreaterOrEqual(t, referenceWidth, 64)
		require.GreaterOrEqual(t, referenceHeight, 48)
		canvas := image.NewRGBA(image.Rect(0, 0, referenceWidth, referenceHeight))
		draw.Draw(canvas, canvas.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
		var encoded bytes.Buffer
		require.NoError(t, png.Encode(&encoded, canvas))
		f.referencePNG = encoded.Bytes()
	}
	if layout != nil {
		// An explicit page design must freeze its real reference before delivery.
		// Keep generic blank-page and original small protocol fixtures unchanged.
		f.referencePNG = pageResourceFrozenReference(t, referenceWidth, referenceHeight, *layout)
	}
	plan := simpleTeamPlan(receipt.SnapshotID)
	plan.ComplexityAssessment = complexityAssessment(teamComplexityRoutine)
	plan.ComplexityAssessment.EvidenceRefs = []string{"context:" + receipt.SnapshotID}
	plan.Tasks[0].ActivityKind = "discovery"
	plan.Tasks[0].AllowedTools = []string{"crop_image"}
	plan.Tasks[0].WritePaths = []string{"assets"}
	if len(sourceFiles) > 0 {
		plan.Tasks[0].AllowedTools = append(plan.Tasks[0].AllowedTools, "write_file")
		plan.Tasks[0].WritePaths = append(plan.Tasks[0].WritePaths, "web")
	}
	plan.Tasks[0].MaxModelSteps = 8
	plan.Tasks[0].AcceptanceIDs = []string{"accept1"}
	plan.Tasks[1].ActivityKind = "discovery"
	plan.Tasks[1].AllowedTools = []string{"exec"}
	plan.Tasks[1].MaxModelSteps = 8
	plan.Tasks[1].InputBindings = []dto.TeamPlannedInputBinding{{Key: "candidate_artifacts", Ref: "task:code"}}
	w := contextOutputPlan(t, receipt.SnapshotID, "write_file").Tasks[0]
	w.TaskKey = "scope-writer"
	w.MaxModelSteps = 8
	plan.Tasks = append(plan.Tasks, w, dto.TeamPlannedTask{TaskKey: "final", RoleKey: model.TeamRoleAssistant, ActivityKind: "handoff", Goal: "Keep all independent obligations", Dependencies: []string{"test"}, InputRefs: []string{"task:test"}, AcceptanceIDs: []string{"closed"}, AcceptanceCriteria: []string{"All actual work reviewed"}, AllowedTools: []string{}, MaxModelSteps: 8})
	proposal, err := s.ProposePlan(ctx, owner, accepted.RunID, accepted.Version, plan)
	require.NoError(t, err)
	commitTeamRoleCandidate(t, s, contexts, owner, proposal)
	bundle, grant := f.prepare(t, "code")
	f.source = f.task(t, "code")
	paths := []string{"assets/red-strip.png", "assets/blue-square.png", "assets/reference.png"}
	pngs := append(append([][]byte{}, f.layers...), f.referencePNG)
	widths, heights := []int{2, 2, referenceWidth}, []int{1, 2, referenceHeight}
	result := dto.TeamRoleResult{SchemaVersion: 1, TaskID: grant.TaskID, RoleKey: grant.RoleKey, ContractVersion: bundle.Contract.ContractVersion, InputSnapshotID: bundle.InputSnapshotID, ActivityKind: bundle.ActivityKind, Outcome: "delivered", Summary: "Original crop bytes; independent acceptance remains required", NextRecipient: model.TeamRoleRegressionTesting}
	for i, path := range paths {
		op := compositionServiceCrop(t, f, grant, pngs[i], path, "layer-"+common.GetUUID(), widths[i], heights[i])
		f.sourceOps = append(f.sourceOps, op)
		result.Deliverables = append(result.Deliverables, dto.TeamRoleDeliverable{ArtifactRef: "artifact:" + op.ID + ":" + path, Digest: TeamBytesDigest(pngs[i]), Status: "draft", AcceptanceIDs: []string{"accept1"}})
		result.Evidence = append(result.Evidence, dto.TeamRoleEvidence{Source: "tool_journal", Version: op.ResultDigest, ActualResultRef: "operation:" + op.ID})
	}
	for _, file := range sourceFiles {
		op, e := s.AdmitToolOperation(ctx, owner, grant.GrantID, grant.Token, "client1", "source-"+common.GetUUID(), "write_file", mustImageEvidenceJSON(t, map[string]any{"path": file.Path, "content": file.Body}))
		require.NoError(t, e)
		fixed := mustImageEvidenceJSON(t, map[string]any{"success": true, "exit_code": 0, "contentItems": []any{}, "artifacts": []any{map[string]any{"path": file.Path, "digest": file.SHA256, "state": "completed"}}})
		require.NoError(t, s.RecordToolResult(ctx, owner, op.ID, "client1", fixed, "completed"))
		require.NoError(t, s.DB.First(op, "id = ?", op.ID).Error)
		result.Deliverables = append(result.Deliverables, dto.TeamRoleDeliverable{ArtifactRef: "artifact:" + op.ID + ":" + file.Path, Digest: file.SHA256, Status: "draft", AcceptanceIDs: []string{"accept1"}})
		result.Evidence = append(result.Evidence, dto.TeamRoleEvidence{Source: "tool_journal", Version: op.ResultDigest, ActualResultRef: "operation:" + op.ID})
	}
	raw := mustImageEvidenceJSON(t, result)
	step := teamCompletedJSONStep(t, s, owner, grant, "layer-delivery", raw)
	delivery, err := s.SubmitRoleResult(ctx, owner, f.runID, TeamRoleSubmitRequest{GrantID: grant.GrantID, GrantToken: grant.Token, ClientInstanceID: "client1", ModelStepID: step.ID, Result: raw})
	require.NoError(t, err)
	commitTeamRoleCandidate(t, s, contexts, owner, delivery)
	reviewBundle, reviewGrant := f.prepare(t, "test")
	checked := teamRecordedTestOperation(t, s, owner, reviewGrant, "accepted-original-assets")
	require.NoError(t, f.review(t, reviewGrant, "code", "accept-original-assets", []string{"operation:" + checked.ID}))
	require.NoError(t, s.DB.First(&f.source, "id = ?", f.source.ID).Error)
	require.Equal(t, "succeeded", f.source.State)
	f.deliver(t, reviewBundle, reviewGrant, checked, nil)
	writerBundle, writerGrant := f.prepare(t, "scope-writer")
	writer := contextOutputFixture{s, contexts, owner, f.task(t, "scope-writer"), writerBundle, writerGrant, spec, mustImageEvidenceJSON(t, map[string]any{"path": "docs/image-spec.json", "content": string(spec)}), "write_file"}
	written := visualProtectionCandidate(t, writer)
	commitTeamRoleCandidate(t, s, contexts, owner, written, dto.TeamContextFile{Path: "docs/image-spec.json", Scope: "project", State: "loaded", Body: string(spec), Digest: TeamBytesDigest(spec)})
	manifest.Images = []dto.TeamVisualDesignImage{{ImageID: "reference", ArtifactRef: "artifact:" + f.sourceOps[2].ID + ":assets/reference.png", SHA256: TeamBytesDigest(f.referencePNG), WidthPX: int64(referenceWidth), HeightPX: int64(referenceHeight)}}
	for i := range manifest.States {
		manifest.States[i].ReferenceImageID = "reference"
	}
	return f, manifest, writer
}

// startCompositionTurn is an actual user turn used only to continue fixture
// setup after the acknowledged A specification. It does not mutate old tasks.
func (f *visualCompositionServiceFixture) startCompositionTurn(t *testing.T, key string) *model.TeamRun {
	t.Helper()
	ctx := t.Context()
	run, err := f.s.Read(ctx, f.owner, f.runID)
	require.NoError(t, err)
	var binding model.TeamWorkspaceBinding
	require.NoError(t, f.s.DB.First(&binding, "id = ?", run.BindingID).Error)
	stored, err := f.contexts.Read(ctx, f.owner, binding.LatestReceiptID)
	require.NoError(t, err)
	var envelope dto.TeamContextEnvelope
	require.NoError(t, common.Unmarshal([]byte(stored.EnvelopeJSON), &envelope))
	envelope.BaseContextReceiptID, envelope.BaseDigest = stored.ID, stored.Digest
	envelope.ClientTurnID, envelope.IdempotencyKey = key, key
	envelope.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: stored.ID}
	receipt, err := f.contexts.Submit(ctx, f.owner, encodeTeamContext(t, envelope))
	require.NoError(t, err)
	accepted, err := f.s.Start(ctx, f.owner, dto.TeamStartRequest{Model: "team:11", ContextReceiptID: receipt.SnapshotID, ClientTurnID: key, IdempotencyKey: key, Input: []byte(`"continue the approved composition using the existing accepted originals"`), MaxModelSteps: 64, MaxCostQuota: 10000})
	require.NoError(t, err)
	require.Equal(t, f.runID, accepted.RunID)
	require.NoError(t, f.s.ReconcileQuiescence(ctx, f.owner, f.runID, "client1"))
	run, err = f.s.Read(ctx, f.owner, f.runID)
	require.NoError(t, err)
	return run
}

func (f *visualCompositionServiceFixture) approveCompositionA(t *testing.T, manifest dto.TeamVisualDesignManifest, run model.TeamRun) {
	t.Helper()
	manifest.Scope, manifest.InputSnapshotID, manifest.GoalAnchorDigest = teamVisualCandidateScope(run), run.InputSnapshotID, run.GoalAnchorDigest
	candidate, err := (TeamVisualDesignCandidateService{DB: f.s.DB}).Register(t.Context(), f.owner, run.ID, "composition-A", mustImageEvidenceJSON(t, manifest))
	require.NoError(t, err)
	v := &visualConfirmationFixture{f: imageOperationEvidenceFixture{s: f.s, contexts: f.contexts, owner: f.owner}, candidate: candidate, run: run, now: time.Now().UTC().Truncate(time.Second), key: ed25519.NewKeyFromSeed(bytes.Repeat([]byte{11}, ed25519.SeedSize))}
	v.service = TeamVisualConfirmationService{DB: f.s.DB, Now: func() time.Time { return v.now }}
	v.request = dto.TeamVisualDisplayRequest{Schema: dto.TeamVisualDisplayRequestSchema, DisplayRunID: run.ID, StateIDs: []string{manifest.States[0].StateID}, SurfaceKind: "windows_desktop", SurfaceBindingRef: "composition-A-surface", IdempotencyKey: "composition-A-display"}
	request, _ := visualDecisionRequest(t, v, "approve", "composition-A-approve", true)
	f.decision, err = visualDecide(t, v, request)
	require.NoError(t, err)
	f.visual = v
}

func (f *visualCompositionServiceFixture) prepare(t *testing.T, key string) (*TeamRoleBundle, *dto.TeamExecutionGrant) {
	t.Helper()
	run, err := f.s.Read(t.Context(), f.owner, f.runID)
	require.NoError(t, err)
	var task model.TeamTask
	require.NoError(t, f.s.DB.Where("run_id = ? AND plan_version = ? AND task_key = ?", f.runID, run.Version, key).First(&task).Error)
	bundle, err := f.s.PrepareRoleBundleFromPlan(t.Context(), f.owner, f.runID, task.ID, "composition-quote", time.Now().Unix()+600)
	require.NoError(t, err)
	require.True(t, bundle.Ready)
	grant, err := f.s.IssueGrant(t.Context(), f.owner, f.runID, task.ID, "client1")
	require.NoError(t, err)
	return bundle, grant
}

func newVisualCompositionServiceFixture(t *testing.T) *visualCompositionServiceFixture {
	t.Helper()
	f, manifest, _ := newVisualCompositionSourceFixture(t)
	return prepareVisualCompositionFixture(t, f, manifest, []string{"assets/red-strip.png", "assets/blue-square.png"}, nil)
}

func prepareVisualCompositionFixture(t *testing.T, f *visualCompositionServiceFixture, manifest dto.TeamVisualDesignManifest, layerPaths []string, additionalInputs []dto.TeamPlannedInputBinding) *visualCompositionServiceFixture {
	t.Helper()
	require.Len(t, layerPaths, 2)
	run := f.startCompositionTurn(t, "composition-recipe-turn")
	f.approveCompositionA(t, manifest, *run)
	stateID := manifest.States[0].StateID
	recipe := teamVisualCompositionRecipe{Schema: "team-visual-asset-composition-spec/v1", Reference: teamVisualCompositionRecipeReference{SourceRunID: run.ID, CandidateID: f.visual.candidate.CandidateID, StateID: stateID}, Canvas: teamVisualCompositionCanvas{Width: 3, Height: 2, BackgroundRGBA: []int64{255, 255, 255, 255}}, OutputPath: "web/checkout/composed.png", Layers: []teamVisualCompositionLayer{
		{LayerID: "red", SourceTaskKey: f.source.TaskKey, Path: layerPaths[0], X: 0, Y: 1, Opacity: 255, Clip: teamVisualCompositionRect{Width: 3, Height: 2}},
		{LayerID: "blue", SourceTaskKey: f.source.TaskKey, Path: layerPaths[1], X: 1, Y: 0, Opacity: 255, Clip: teamVisualCompositionRect{Width: 3, Height: 2}},
	}}
	f.recipe = mustImageEvidenceJSON(t, recipe)
	pixelSpec := teamVisualPixelSpec{Schema: "team-visual-pixel-spec/v1", Reference: teamVisualPixelSpecReference{SourceRunID: run.ID, CandidateID: f.visual.candidate.CandidateID, StateID: stateID}, Actual: teamVisualPixelSpecActual{SourceTaskKey: "compose", Path: recipe.OutputPath}, DecoderProfile: teamVisualPixelProfile}
	f.spec = mustImageEvidenceJSON(t, pixelSpec)
	plan := contextOutputPlan(t, run.InputSnapshotID, "write_file")
	plan.Tasks[0].TaskKey = "recipe-writer"
	plan.Tasks[0].AllowedTools = []string{"write_file", "read_file"}
	plan.Tasks[0].MaxModelSteps = 8
	plan.Tasks[0].ContextOutputs = []dto.TeamContextOutput{{Path: "docs/composition.json", Kind: teamVisualCompositionRecipeKey}, {Path: "docs/comparison.json", Kind: teamVisualPixelSpecKey}}
	plan.Tasks[1].Dependencies = []string{"recipe-writer"}
	plan.Tasks[1].InputRefs = []string{"task:recipe-writer"}
	plan.Tasks[1].InputBindings = []dto.TeamPlannedInputBinding{{Key: "candidate_artifacts", Ref: "task:recipe-writer"}}
	plan.Tasks[1].AllowedTools = []string{"read_file"}
	plan.Tasks[1].MaxModelSteps = 8
	plan.ComplexityAssessment = complexityAssessment(teamComplexityRoutine)
	plan.ComplexityAssessment.EvidenceRefs = []string{"context:" + run.InputSnapshotID}
	proposal, err := f.s.ProposePlan(t.Context(), f.owner, run.ID, run.Version, plan)
	require.NoError(t, err)
	commitTeamRoleCandidate(t, f.s, f.contexts, f.owner, proposal)
	bundle, grant := f.prepare(t, "recipe-writer")
	result := dto.TeamRoleResult{SchemaVersion: 1, TaskID: grant.TaskID, RoleKey: grant.RoleKey, ContractVersion: bundle.Contract.ContractVersion, InputSnapshotID: bundle.InputSnapshotID, ActivityKind: bundle.ActivityKind, Outcome: "delivered", Summary: "Full original recipe and pair standard; no composition or approval claimed", NextRecipient: model.TeamRoleRegressionTesting}
	files := []dto.TeamContextFile{}
	for i, p := range []string{"docs/composition.json", "docs/comparison.json"} {
		body := [][]byte{f.recipe, f.spec}[i]
		request := mustImageEvidenceJSON(t, map[string]any{"path": p, "content": string(body)})
		op, e := f.s.AdmitToolOperation(t.Context(), f.owner, grant.GrantID, grant.Token, "client1", "register-"+common.GetUUID(), "write_file", request)
		require.NoError(t, e)
		fixed := mustImageEvidenceJSON(t, map[string]any{"success": true, "exit_code": 0, "contentItems": []any{map[string]any{"type": "inputText", "text": "actual fixed-write boundary fixture"}}, "artifacts": []any{map[string]any{"path": p, "digest": TeamBytesDigest(body), "state": "completed"}}})
		require.NoError(t, f.s.RecordToolResult(t.Context(), f.owner, op.ID, "client1", fixed, "completed"))
		require.NoError(t, f.s.DB.First(op, "id = ?", op.ID).Error)
		result.Deliverables = append(result.Deliverables, dto.TeamRoleDeliverable{ArtifactRef: "artifact:" + op.ID + ":" + p, Digest: TeamBytesDigest(body), Status: "draft", AcceptanceIDs: bundle.AcceptanceIDs})
		result.Evidence = append(result.Evidence, dto.TeamRoleEvidence{Source: "tool_journal", Version: op.ResultDigest, ActualResultRef: "operation:" + op.ID})
		files = append(files, dto.TeamContextFile{Path: p, Scope: "project", State: "loaded", Body: string(body), Digest: TeamBytesDigest(body)})
	}
	raw := mustImageEvidenceJSON(t, result)
	step := teamCompletedJSONStep(t, f.s, f.owner, grant, "recipe-registration-result", raw)
	candidate, err := f.s.SubmitRoleResult(t.Context(), f.owner, run.ID, TeamRoleSubmitRequest{GrantID: grant.GrantID, GrantToken: grant.Token, ClientInstanceID: "client1", ModelStepID: step.ID, Result: raw})
	require.NoError(t, err)
	committed := commitTeamRoleCandidate(t, f.s, f.contexts, f.owner, candidate, files...)
	var row model.TeamContextContinuation
	require.NoError(t, f.s.DB.Where("run_id = ? AND trigger_candidate_id = ?", run.ID, candidate.ID).First(&row).Error)
	require.NoError(t, f.s.ReconcileQuiescence(t.Context(), f.owner, run.ID, "client1"))
	var writer model.TeamTask
	require.NoError(t, f.s.DB.First(&writer, "id = ?", grant.TaskID).Error)
	continued := continuationTestPlan(t, contextOutputFixture{s: f.s, contexts: f.contexts, owner: f.owner, task: writer}, row)
	for i := range continued.Tasks {
		continued.Tasks[i].MaxModelSteps = 8
	}
	ref := "accepted:" + f.source.ID
	composer := dto.TeamPlannedTask{TaskKey: "compose", RoleKey: model.TeamRoleLeadArt, ActivityKind: "discovery", Goal: "Assemble every frozen PNG layer on the approved canvas", InputRefs: []string{ref, "file:docs/composition.json", "file:docs/comparison.json"}, InputBindings: []dto.TeamPlannedInputBinding{{Key: "candidate_assets", Ref: ref}, {Key: teamVisualCompositionRecipeKey, Ref: "file:docs/composition.json"}, {Key: teamVisualPixelSpecKey, Ref: "file:docs/comparison.json"}}, AllowedTools: []string{teamVisualCompositionTool}, WritePaths: []string{"web/checkout"}, AcceptanceIDs: []string{"composed-rgba"}, AcceptanceCriteria: []string{"Independent complete RGBA equality of the frozen PNG pair"}, ImageAcceptanceRules: []dto.TeamImageAcceptanceRule{{AcceptanceID: "composed-rgba", Kind: teamVisualPixelRule, SpecRef: "file:docs/comparison.json", SpecSHA256: TeamBytesDigest(f.spec), CheckIDs: []string{teamVisualPixelCheck}}}, VisualDesignRefs: dto.TeamVisualDesignRefs{{SourceRunID: run.ID, CandidateID: f.visual.candidate.CandidateID, StateIDs: []string{stateID}}}, MaxModelSteps: 8}
	for _, input := range additionalInputs {
		composer.InputRefs = append(composer.InputRefs, input.Ref)
		composer.InputBindings = append(composer.InputBindings, input)
	}
	reviewer := dto.TeamPlannedTask{TaskKey: "compare-composed", RoleKey: model.TeamRoleRegressionTesting, ActivityKind: "discovery", Goal: "Independently measure the submitted B original", InputRefs: []string{"task:compose"}, InputBindings: []dto.TeamPlannedInputBinding{{Key: "candidate_artifacts", Ref: "task:compose"}}, Dependencies: []string{"compose"}, AllowedTools: []string{teamVisualPixelTool}, AcceptanceIDs: []string{"comparison-report"}, AcceptanceCriteria: []string{"Actual comparison report"}, MaxModelSteps: 8}
	continued.Tasks = append(continued.Tasks, composer, reviewer)
	continued.ComplexityAssessment = complexityAssessment(teamComplexityRoutine)
	continued.ComplexityAssessment.EvidenceRefs = []string{"context:" + committed.SnapshotID}
	current, err := f.s.Read(t.Context(), f.owner, run.ID)
	require.NoError(t, err)
	next, err := f.s.ProposePlan(t.Context(), f.owner, run.ID, current.Version, continued)
	require.NoError(t, err)
	commitTeamRoleCandidate(t, f.s, f.contexts, f.owner, next)
	f.plan = continued
	f.composeBundle, f.composeGrant = f.prepare(t, "compose")
	require.NoError(t, f.s.DB.First(&f.source, "id = ?", f.source.ID).Error)
	require.Equal(t, "succeeded", f.source.State)
	require.Less(t, f.source.PlanVersion, f.composeGrant.RunVersion)
	return f
}

func compositionServiceBinding(t *testing.T, bundle *TeamRoleBundle) (TeamRoleInput, teamVisualCompositionBinding) {
	t.Helper()
	var found []TeamRoleInput
	for _, input := range bundle.Inputs {
		if strings.HasPrefix(input.Key, teamVisualCompositionInputPrefix) {
			found = append(found, input)
		}
	}
	require.Len(t, found, 1)
	b, err := parseTeamVisualCompositionBinding([]byte(found[0].Body))
	require.NoError(t, err)
	return found[0], *b
}

func (f *visualCompositionServiceFixture) admitComposition(t *testing.T, key string) (*model.TeamToolOperation, TeamRoleInput, teamVisualCompositionBinding) {
	t.Helper()
	input, b := compositionServiceBinding(t, f.composeBundle)
	args := mustImageEvidenceJSON(t, teamVisualCompositionArgs{BindingDigest: input.Digest})
	g := f.composeGrant
	op, err := f.s.AdmitToolOperation(t.Context(), f.owner, g.GrantID, g.Token, "client1", key, teamVisualCompositionTool, args)
	require.NoError(t, err)
	again, err := f.s.AdmitToolOperation(t.Context(), f.owner, g.GrantID, g.Token, "client1", key, teamVisualCompositionTool, args)
	require.NoError(t, err)
	require.Equal(t, op.ID, again.ID)
	require.NotEmpty(t, op.VisualBindingDigest)
	require.NotEqual(t, input.Digest, op.VisualBindingDigest, "composition and A authorization are distinct digests")
	return op, input, b
}

func (f *visualCompositionServiceFixture) beginComposition(t *testing.T, op *model.TeamToolOperation) *dto.TeamToolOperationBeginResponse {
	t.Helper()
	g := f.composeGrant
	r := dto.TeamToolOperationBeginRequest{OperationID: op.ID, GrantID: g.GrantID, GrantToken: g.Token, ClientInstanceID: "client1", RequestDigest: op.RequestDigest, BindingDigest: op.VisualBindingDigest}
	start, err := f.s.BeginToolOperation(t.Context(), f.owner, op.RunID, r)
	require.NoError(t, err)
	require.True(t, start.MayExecute)
	_, err = f.s.BeginToolOperation(t.Context(), f.owner, op.RunID, r)
	requireTeamContextError(t, err, "team_operation_already_begun")
	return start
}

// This result is an explicit producer-boundary fixture. The independent A
// bytes were hand calculated, not computed by the composition product. The
// native joint replaces this result using the actual worker and disk output.
func (f *visualCompositionServiceFixture) compositionResult(t *testing.T, op *model.TeamToolOperation, input TeamRoleInput, b teamVisualCompositionBinding, start *dto.TeamToolOperationBeginResponse) []byte {
	t.Helper()
	f.actualPNG = append([]byte{}, f.referencePNG...)
	c := &teamVisualCompositionComposition{Schema: "team-visual-composition-pixels/v1", Profile: teamVisualCompositionProfile, PNGSHA256: TeamBytesDigest(f.actualPNG), PNGSize: int64(len(f.actualPNG)), RGBASHA256: "eb48c96bbf3c0944a325a527fd693c1e47104e99d45f7a39aee7e4948da102c7", Width: 3, Height: 2, Layers: []teamVisualCompositionLayerFact{}}
	covers := []teamVisualCompositionRect{{X: 0, Y: 1, Width: 2, Height: 1}, {X: 1, Y: 0, Width: 2, Height: 2}}
	facts := teamVisualCompositionFacts{Schema: "team-visual-asset-composition-result/v1", ToolName: teamVisualCompositionTool, BindingDigest: input.Digest, RecipeSHA256: b.Recipe.SHA256, Scope: b.Scope, Status: "completed", ReasonCode: "none", Execution: teamVisualCompositionExecution{OperationID: op.ID, GrantID: op.GrantID, VisualBindingDigest: op.VisualBindingDigest, StartID: start.StartID}, Files: []teamVisualCompositionFileObservation{}, Composition: c}
	for i, l := range b.Layers {
		facts.Files = append(facts.Files, teamVisualCompositionFileObservation{Index: int64(i), LayerID: l.LayerID, Path: l.Source.Path, ExpectedSHA256: l.Source.SHA256, Status: "verified", ReasonCode: "none", Observed: &teamVisualCompositionFileObservationObserved{SHA256: l.Source.SHA256, SizeBytes: l.Source.SizeBytes}})
		c.Layers = append(c.Layers, teamVisualCompositionLayerFact{Index: int64(i), SourceSHA256: l.Source.SHA256, SourceSize: l.Source.SizeBytes, SourceWidth: l.Source.Width, SourceHeight: l.Source.Height, X: l.X, Y: l.Y, Opacity: l.Opacity, Clip: l.Clip, Coverage: covers[i], SampledPixels: covers[i].Width * covers[i].Height})
	}
	return mustImageEvidenceJSON(t, teamVisualCompositionResult{Success: true, Facts: facts, Artifacts: []teamVisualCompositionArtifact{{Path: b.OutputPath, Digest: c.PNGSHA256, State: "completed"}}})
}

func (f *visualCompositionServiceFixture) deliverComposition(t *testing.T, op *model.TeamToolOperation, raw []byte) {
	t.Helper()
	require.NoError(t, f.s.RecordToolResult(t.Context(), f.owner, op.ID, "client1", raw, "completed"))
	require.NoError(t, f.s.RecordToolResult(t.Context(), f.owner, op.ID, "client1", raw, "completed"))
	require.NoError(t, f.s.DB.First(op, "id = ?", op.ID).Error)
	_, b := compositionServiceBinding(t, f.composeBundle)
	var result teamVisualCompositionResult
	require.NoError(t, common.Unmarshal(raw, &result))
	f.deliver(t, f.composeBundle, f.composeGrant, op, []dto.TeamRoleDeliverable{{ArtifactRef: "artifact:" + op.ID + ":" + b.OutputPath, Digest: result.Facts.Composition.PNGSHA256, Status: "draft", AcceptanceIDs: []string{"composed-rgba"}}})
}

func TestTeamVisualCompositionServiceRegistrationAcceptedAssetsBeginAndIndependentComparison(t *testing.T) {
	f := newVisualCompositionServiceFixture(t)
	op, input, b := f.admitComposition(t, "compose-once")
	require.Len(t, b.Layers, 2)
	require.Equal(t, f.source.ID, b.Layers[0].Source.Origin.TaskID)
	require.Equal(t, f.source.ID, b.Layers[1].Source.Origin.TaskID)
	require.NotEqual(t, b.Layers[0].Source.SHA256, b.Reference.SHA256)
	require.NotEqual(t, b.Layers[1].Source.SHA256, b.Reference.SHA256)
	require.Equal(t, "accepted_dependency", b.Layers[0].Source.Origin.Access)
	require.Equal(t, f.source.PlanVersion, b.Layers[0].Source.Origin.PlanVersion)
	require.Less(t, f.source.PlanVersion, b.Scope.PlanVersion)
	require.Equal(t, string(f.recipe), b.Recipe.Body)
	require.NotEqual(t, b.Scope.InputSnapshotID, b.Layers[0].Source.Origin.InputSnapshotID)
	before, err := f.s.ReadToolOperationStart(t.Context(), f.owner, f.runID, op.ID)
	require.NoError(t, err)
	require.Equal(t, "not_started", before.State)
	start := f.beginComposition(t, op)
	raw := f.compositionResult(t, op, input, b, start)
	f.deliverComposition(t, op, raw)
	var task model.TeamTask
	require.NoError(t, f.s.DB.First(&task, "id = ?", f.composeGrant.TaskID).Error)
	facts, err := teamRoleFacts(f.s.DB, task, *f.composeBundle)
	require.NoError(t, err)
	for _, fact := range facts {
		if fact.Ref == "operation:"+op.ID || fact.Ref == "artifact:"+op.ID+":"+b.OutputPath {
			require.NotEmpty(t, fact.VisualComposition)
			require.Empty(t, fact.ImageFacts)
			require.Empty(t, fact.TestOutcome)
			require.Empty(t, fact.AcceptanceIDs)
		}
	}
	reviewBundle, reviewGrant := f.prepare(t, "compare-composed")
	_, pixel := visualPixelBundleBinding(t, reviewBundle)
	require.Equal(t, task.ID, pixel.ReviewTarget.TaskID)
	require.Equal(t, b.OutputPath, pixel.Actual.Path)
	require.Nil(t, pixel.ReplayOrigin)
	f.comparison = teamVisualPixelComparison{Schema: "team-visual-pixels/v1", ReferenceSHA256: b.Reference.SHA256, ActualSHA256: TeamBytesDigest(f.actualPNG), ReferencePixelsSHA256: "eb48c96bbf3c0944a325a527fd693c1e47104e99d45f7a39aee7e4948da102c7", ActualPixelsSHA256: "eb48c96bbf3c0944a325a527fd693c1e47104e99d45f7a39aee7e4948da102c7", Width: 3, Height: 2, ComparedPixels: 6, RowDiffPixels: []int64{0, 0}, Equal: true, Spans: []teamVisualPixelSpan{}}
	comparison, _ := f.compare(t, reviewBundle, reviewGrant, "independent-composed-rgba", "completed")
	require.NoError(t, f.review(t, reviewGrant, "compose", "accept-composed-rgba", []string{"operation:" + comparison.ID}))
	require.NoError(t, f.s.DB.First(&task, "id = ?", task.ID).Error)
	require.Equal(t, "succeeded", task.State)
	current, err := f.s.Read(t.Context(), f.owner, f.runID)
	require.NoError(t, err)
	require.NotEqual(t, "completed", current.State, "PNG equality never completes the full visual business obligations")
}

func TestTeamVisualCompositionServiceRejectsUnboundExecutionAndUnknownTypedFacts(t *testing.T) {
	f := newVisualCompositionServiceFixture(t)
	op, input, b := f.admitComposition(t, "compose-boundary")
	start := f.beginComposition(t, op)
	valid := f.compositionResult(t, op, input, b, start)
	for _, name := range []string{"operation", "grant", "start", "visual-digest", "root-acceptance", "unknown-typed"} {
		t.Run(name, func(t *testing.T) {
			var r map[string]any
			require.NoError(t, common.Unmarshal(valid, &r))
			facts := r["facts"].(map[string]any)
			execution := facts["execution"].(map[string]any)
			state := "completed"
			switch name {
			case "operation":
				execution["operation_id"] = common.GetUUID()
			case "grant":
				execution["grant_id"] = common.GetUUID()
			case "start":
				execution["start_id"] = common.GetUUID()
			case "visual-digest":
				execution["visual_binding_digest"] = input.Digest
			case "root-acceptance":
				r["acceptance_ids"] = []string{"composed-rgba"}
			case "unknown-typed":
				state = "unknown"
			}
			require.Error(t, f.s.RecordToolResult(t.Context(), f.owner, op.ID, "client1", mustImageEvidenceJSON(t, r), state))
			var stored model.TeamToolOperation
			require.NoError(t, f.s.DB.First(&stored, "id = ?", op.ID).Error)
			require.Equal(t, "admitted", stored.State)
		})
	}
	require.NoError(t, f.s.RecordToolResult(t.Context(), f.owner, op.ID, "client1", []byte(`{"dispatch":"may_have_started"}`), "unknown"))
	startFact, err := f.s.ReadToolOperationStart(t.Context(), f.owner, f.runID, op.ID)
	require.NoError(t, err)
	require.False(t, startFact.MayExecute)
	require.NoError(t, f.s.RecordToolResult(t.Context(), f.owner, op.ID, "client1", valid, "completed"), "actual outbox reconciliation may report its same original completed result without a second Begin")
}

func TestTeamVisualCompositionServiceRevokeBeforeBeginCannotWrite(t *testing.T) {
	f := newVisualCompositionServiceFixture(t)
	op, _, _ := f.admitComposition(t, "compose-before-revoke")
	revoke := visualRevokeRequest(t, f.visual, f.decision, f.visual.request.StateIDs, "compose-revoke", f.decision.CurrentScopeVersion)
	_, err := visualRevoke(t, f.visual, revoke)
	require.NoError(t, err)
	g := f.composeGrant
	_, err = f.s.BeginToolOperation(t.Context(), f.owner, f.runID, dto.TeamToolOperationBeginRequest{OperationID: op.ID, GrantID: g.GrantID, GrantToken: g.Token, ClientInstanceID: "client1", RequestDigest: op.RequestDigest, BindingDigest: op.VisualBindingDigest})
	require.Error(t, err)
	actual, err := f.s.ReadToolOperationStart(t.Context(), f.owner, f.runID, op.ID)
	require.NoError(t, err)
	require.Equal(t, "not_started", actual.State)
	require.NoError(t, f.s.RecordToolResult(t.Context(), f.owner, op.ID, "client1", []byte(`{"dispatch":"not_started"}`), "canceled"))
}

func TestTeamVisualCompositionCapabilityAndNativeToolAreExplicit(t *testing.T) {
	for _, name := range []string{"supported", "descriptor-missing", "descriptor-extra", "read-only-claim", "begin-missing", "old-begin-tools", "tool-not-installed"} {
		t.Run(name, func(t *testing.T) {
			var caps map[string]any
			require.NoError(t, common.Unmarshal(compositionServiceCapabilities(t), &caps))
			switch name {
			case "descriptor-missing":
				delete(caps, "visual_asset_composition")
			case "descriptor-extra":
				caps["visual_asset_composition"].(map[string]any)["trusted"] = true
			case "read-only-claim":
				caps["visual_asset_composition"].(map[string]any)["read_only"] = true
			case "begin-missing":
				delete(caps, "visual_operation_begin")
			case "old-begin-tools":
				caps["visual_operation_begin"].(map[string]any)["tools"] = []string{"write_file", "create_file"}
			case "tool-not-installed":
				caps["tools"] = []string{"write_file", "create_file"}
			}
			require.Equal(t, name == "supported", hasTeamVisualCompositionCapability(mustImageEvidenceJSON(t, caps)))
		})
	}
	native := []byte(`[{"type":"function","name":"team_compose_image_assets","parameters":{"type":"object","properties":{"binding_digest":{"type":"string"}},"required":["binding_digest"],"additionalProperties":false}}]`)
	require.NoError(t, validateTeamRoleTools(native, []string{teamVisualCompositionTool}, ""))
	require.Error(t, validateTeamRoleTools(native, []string{"crop_image"}, ""))
	require.False(t, teamVisualProtectionReadOnly(teamVisualCompositionTool))
}
