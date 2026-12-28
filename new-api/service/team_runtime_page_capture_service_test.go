package service

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func runtimePageCaptureCapabilities(t *testing.T) json.RawMessage {
	t.Helper()
	var caps map[string]any
	require.NoError(t, common.Unmarshal(compositionServiceCapabilities(t), &caps))
	caps["tools"] = append(caps["tools"].([]any), teamRuntimePageCaptureTool)
	caps["visual_operation_begin"] = map[string]any{"schema": dto.TeamVisualOperationBeginSchema, "tools": []string{"write_file", "create_file", teamVisualCompositionTool, teamRuntimePageCaptureTool}}
	caps["runtime_page_capture"] = teamRuntimePageCaptureCapability{Schema: "team-runtime-page-capture/v1", Mode: "fixed_page", MaxBindingBytes: teamRuntimePageCaptureBindingLimit, MaxResultBytes: teamRuntimePageCaptureResultLimit, MaxResources: 128, MaxPNGBytes: teamRuntimePageCapturePNGLimit, MaxEvidenceBytes: teamRuntimePageCaptureEvidenceLimit}
	caps["runtime_capture_spec_registration"] = map[string]any{"schema": "team-runtime-capture-spec-registration/v1", "kind": "runtime_capture_spec", "spec_schema": "team-runtime-capture-spec/v1", "max_spec_bytes": 16384}
	return mustImageEvidenceJSON(t, caps)
}

func TestTeamRuntimePageCaptureCapableClientPreservesOrdinaryTeamWrites(t *testing.T) {
	for _, template := range []string{model.TeamTemplateSmallElite, model.TeamTemplateMedium} {
		for _, tool := range []string{"write_file", "create_file"} {
			t.Run(template+"/"+tool, func(t *testing.T) {
				s, contexts, owner, _, receipt := teamRunFixture(t, func(e *dto.TeamContextEnvelope) {
					e.ToolsCapabilities = runtimePageCaptureCapabilities(t)
					e.CapabilitiesDigest, _ = TeamJSONDigest(e.ToolsCapabilities)
				})
				var snapshot model.TeamExecutionSnapshot
				require.NoError(t, s.DB.First(&snapshot, 1).Error)
				var config model.TeamExecutionConfig
				require.NoError(t, common.Unmarshal([]byte(snapshot.ConfigJSON), &config))
				config.TemplateKey, config.ExecutionConfigRevision = template, 2
				configRaw := mustImageEvidenceJSON(t, config)
				snapshot.ID, snapshot.ExecutionConfigRevision = 0, 2
				snapshot.ConfigJSON, snapshot.Digest = string(configRaw), TeamBytesDigest(configRaw)
				require.NoError(t, s.DB.Create(&snapshot).Error)
				require.NoError(t, s.DB.Model(&model.Team{}).Where("id = ?", 11).Update("execution_config_revision", 2).Error)
				run, _ := startTeamRun(t, s, owner, receipt)
				plan := simpleTeamPlan(receipt.SnapshotID)
				plan.Tasks[0].AllowedTools = []string{tool}
				candidate, err := s.ProposePlan(t.Context(), owner, run.RunID, run.Version, plan)
				require.NoError(t, err)
				commitTeamRoleCandidate(t, s, contexts, owner, candidate)
				var task model.TeamTask
				require.NoError(t, s.DB.Where("run_id = ? AND task_key = ?", run.RunID, "code").First(&task).Error)
				freezeTeamTestBundle(t, s, owner, task)
				grant, err := s.IssueGrant(t.Context(), owner, run.RunID, task.ID, "client1")
				require.NoError(t, err)
				body := "ordinary source"
				op, err := s.AdmitToolOperation(t.Context(), owner, grant.GrantID, grant.Token, "client1", "ordinary-write", tool, mustImageEvidenceJSON(t, map[string]any{"path": "src/main.txt", "content": body}))
				require.NoError(t, err, "a globally capable client does not turn an ordinary team into a heavy visual task")
				require.Nil(t, op.RequestJSON, "preserve ordinary journal retention")
				require.Empty(t, op.VisualBindingDigest)
				result := map[string]any{"success": true, "exit_code": 0, "contentItems": []any{}, "artifacts": []any{map[string]any{"path": "src/main.txt", "digest": TeamBytesDigest([]byte(body)), "state": "completed"}}}
				if tool == "create_file" {
					result = map[string]any{"creation": map[string]any{"path": "src/main.txt", "kind": "file", "created": true, "sha256": TeamBytesDigest([]byte(body)), "bytes": len(body)}}
				}
				raw := mustImageEvidenceJSON(t, result)
				require.NoError(t, s.RecordToolResult(t.Context(), owner, op.ID, "client1", raw, "completed"))
				require.NoError(t, s.RecordToolResult(t.Context(), owner, op.ID, "client1", raw, "completed"))
			})
		}
	}
}

// The DB/service lifecycle is real. Fixed writer and browser measurements are
// explicit boundaries, not claims of native execution or complete-page visual
// acceptance. The 3x2 approved reference exists only to exercise authority.
func newRuntimePageCaptureServiceFixture(t *testing.T, configure ...func(*teamRuntimeCaptureSpec)) (*visualCompositionServiceFixture, *TeamRoleBundle, *dto.TeamExecutionGrant, TeamRoleInput) {
	return newRuntimePageCaptureServiceFixtureWithReference(t, 3, 2, configure...)
}

func newRuntimePageCaptureServiceFixtureWithReference(t *testing.T, width, height int, configure ...func(*teamRuntimeCaptureSpec)) (*visualCompositionServiceFixture, *TeamRoleBundle, *dto.TeamExecutionGrant, TeamRoleInput) {
	t.Helper()
	files := []teamVisualPixelSpecFile{
		{Path: "web/candidate/index.html", Body: `<html><head><link rel="stylesheet" href="/main.css"></head><body><div data-team-visual-id="title"></div><script src="/app.js"></script></body></html>`},
		{Path: "web/candidate/main.css", Body: `body { margin: 0; background: #fff; }`},
		{Path: "web/candidate/app.js", Body: `fetch('/data.json').then(r=>r.json()).then(d=>document.querySelector('[data-team-visual-id="title"]').textContent=d.title)`},
		{Path: "web/candidate/data.json", Body: `{"title":"actual delivered data"}`},
	}
	manifest := teamRuntimeCaptureManifest{Schema: "team-runtime-candidate/v1", EntryResourceID: "entry", Resources: []teamRuntimeCaptureResource{}}
	for i := range files {
		files[i].SHA256 = TeamBytesDigest([]byte(files[i].Body))
		manifest.Resources = append(manifest.Resources, teamRuntimeCaptureResource{ID: []string{"entry", "style", "script", "data"}[i], Path: files[i].Path, RequestPath: []string{"/index.html", "/main.css", "/app.js", "/data.json"}[i], Kind: []string{"document", "stylesheet", "script", "fixture"}[i], MimeType: []string{"text/html", "text/css", "text/javascript", "application/json"}[i], SHA256: files[i].SHA256, SizeBytes: int64(len(files[i].Body)), Required: i != 3})
	}
	return newRuntimePageCaptureServiceFixtureWithPage(t, width, height, files, manifest, nil, configure...)
}

func newRuntimePageCaptureServiceFixtureWithPage(t *testing.T, width, height int, files []teamVisualPixelSpecFile, manifest teamRuntimeCaptureManifest, layout *teamVisualPixelSpecFile, configure ...func(*teamRuntimeCaptureSpec)) (*visualCompositionServiceFixture, *TeamRoleBundle, *dto.TeamExecutionGrant, TeamRoleInput) {
	return newRuntimePageCaptureServiceFixtureWithPageReview(t, width, height, files, manifest, layout, false, configure...)
}

func newRuntimePageCaptureServiceFixtureWithPageReview(t *testing.T, width, height int, files []teamVisualPixelSpecFile, manifest teamRuntimeCaptureManifest, layout *teamVisualPixelSpecFile, review bool, configure ...func(*teamRuntimeCaptureSpec)) (*visualCompositionServiceFixture, *TeamRoleBundle, *dto.TeamExecutionGrant, TeamRoleInput) {
	t.Helper()
	manifestRaw := mustImageEvidenceJSON(t, manifest)
	files = append(files, teamVisualPixelSpecFile{Path: "web/candidate/manifest.json", SHA256: TeamBytesDigest(manifestRaw), Body: string(manifestRaw)})
	f, visual, _ := newVisualCompositionSourceFixtureWithLayout(t, width, height, layout, files...)
	run := f.startCompositionTurn(t, "capture-spec-turn")
	f.approveCompositionA(t, visual, *run)
	spec := teamRuntimeCaptureSpec{Schema: "team-runtime-capture-spec/v1", Reference: teamVisualCompositionRecipeReference{SourceRunID: run.ID, CandidateID: f.visual.candidate.CandidateID, StateID: visual.States[0].StateID}, Candidate: teamRuntimeCaptureCandidate{SourceTaskKey: f.source.TaskKey, ManifestPath: "web/candidate/manifest.json"}, EnvironmentProfileID: "fixture-profile", Viewport: teamRuntimeCaptureViewport{WidthCSS: 3, HeightCSS: 2, DPR: 1}, Observations: []teamRuntimeCaptureObservation{{ID: "title", TestID: "title", ExpectedText: "actual delivered data"}}, Output: teamRuntimeCaptureOutput{PNGPath: "web/checkout/runtime.png", EvidencePath: "web/checkout/runtime.json"}}
	for _, apply := range configure {
		apply(&spec)
	}
	specRaw := mustImageEvidenceJSON(t, spec)
	var pixelRaw []byte
	if review {
		pixelRaw = mustImageEvidenceJSON(t, teamVisualPixelSpec{Schema: "team-visual-pixel-spec/v1", Reference: teamVisualPixelSpecReference{SourceRunID: run.ID, CandidateID: f.visual.candidate.CandidateID, StateID: spec.Reference.StateID}, Actual: teamVisualPixelSpecActual{SourceTaskKey: "capture", Path: spec.Output.PNGPath}, DecoderProfile: teamVisualPixelProfile})
	}
	plan := contextOutputPlan(t, run.InputSnapshotID, "write_file")
	plan.Tasks[0].TaskKey = "capture-spec-writer"
	plan.Tasks[0].AllowedTools = []string{"write_file", "read_file"}
	plan.Tasks[0].ContextOutputs = []dto.TeamContextOutput{{Path: "docs/capture.json", Kind: teamRuntimeCaptureSpecKind}}
	if review {
		plan.Tasks[0].ContextOutputs = append(plan.Tasks[0].ContextOutputs, dto.TeamContextOutput{Path: "docs/page-comparison.json", Kind: teamVisualPixelSpecContextOutput})
	}
	plan.Tasks[0].MaxModelSteps = 4
	plan.Tasks[1].Dependencies = []string{"capture-spec-writer"}
	plan.Tasks[1].InputRefs = []string{"task:capture-spec-writer"}
	plan.Tasks[1].InputBindings = []dto.TeamPlannedInputBinding{{Key: "candidate_artifacts", Ref: "task:capture-spec-writer"}}
	plan.ComplexityAssessment = complexityAssessment(teamComplexityRoutine)
	plan.ComplexityAssessment.EvidenceRefs = []string{"context:" + run.InputSnapshotID}
	proposal, err := f.s.ProposePlan(t.Context(), f.owner, run.ID, run.Version, plan)
	require.NoError(t, err)
	commitTeamRoleCandidate(t, f.s, f.contexts, f.owner, proposal)
	bundle, grant := f.prepare(t, "capture-spec-writer")
	op, err := f.s.AdmitToolOperation(t.Context(), f.owner, grant.GrantID, grant.Token, "client1", "capture-spec-write", "write_file", mustImageEvidenceJSON(t, map[string]any{"path": "docs/capture.json", "content": string(specRaw)}))
	require.NoError(t, err)
	require.NoError(t, f.s.RecordToolResult(t.Context(), f.owner, op.ID, "client1", mustImageEvidenceJSON(t, map[string]any{"success": true, "exit_code": 0, "contentItems": []any{}, "artifacts": []any{map[string]any{"path": "docs/capture.json", "digest": TeamBytesDigest(specRaw), "state": "completed"}}}), "completed"))
	require.NoError(t, f.s.DB.First(op, "id = ?", op.ID).Error)
	result := dto.TeamRoleResult{SchemaVersion: 1, TaskID: grant.TaskID, RoleKey: grant.RoleKey, ContractVersion: bundle.Contract.ContractVersion, InputSnapshotID: bundle.InputSnapshotID, ActivityKind: bundle.ActivityKind, Outcome: "delivered", Summary: "Capture spec; no capture or acceptance claimed", NextRecipient: model.TeamRoleRegressionTesting, Deliverables: []dto.TeamRoleDeliverable{{ArtifactRef: "artifact:" + op.ID + ":docs/capture.json", Digest: TeamBytesDigest(specRaw), Status: "draft", AcceptanceIDs: bundle.AcceptanceIDs}}, Evidence: []dto.TeamRoleEvidence{{Source: "tool_journal", Version: op.ResultDigest, ActualResultRef: "operation:" + op.ID}}}
	if review {
		pixelOp, e := f.s.AdmitToolOperation(t.Context(), f.owner, grant.GrantID, grant.Token, "client1", "pixel-spec-write", "write_file", mustImageEvidenceJSON(t, map[string]any{"path": "docs/page-comparison.json", "content": string(pixelRaw)}))
		require.NoError(t, e)
		require.NoError(t, f.s.RecordToolResult(t.Context(), f.owner, pixelOp.ID, "client1", mustImageEvidenceJSON(t, map[string]any{"success": true, "exit_code": 0, "contentItems": []any{}, "artifacts": []any{map[string]any{"path": "docs/page-comparison.json", "digest": TeamBytesDigest(pixelRaw), "state": "completed"}}}), "completed"))
		require.NoError(t, f.s.DB.First(pixelOp, "id = ?", pixelOp.ID).Error)
		result.Deliverables = append(result.Deliverables, dto.TeamRoleDeliverable{ArtifactRef: "artifact:" + pixelOp.ID + ":docs/page-comparison.json", Digest: TeamBytesDigest(pixelRaw), Status: "draft", AcceptanceIDs: bundle.AcceptanceIDs})
		result.Evidence = append(result.Evidence, dto.TeamRoleEvidence{Source: "tool_journal", Version: pixelOp.ResultDigest, ActualResultRef: "operation:" + pixelOp.ID})
	}
	raw := mustImageEvidenceJSON(t, result)
	step := teamCompletedJSONStep(t, f.s, f.owner, grant, "capture-spec-report", raw)
	delivery, err := f.s.SubmitRoleResult(t.Context(), f.owner, run.ID, TeamRoleSubmitRequest{GrantID: grant.GrantID, GrantToken: grant.Token, ClientInstanceID: "client1", ModelStepID: step.ID, Result: raw})
	require.NoError(t, err)
	loadedFiles := []dto.TeamContextFile{{Path: "docs/capture.json", Scope: "project", State: "loaded", Body: string(specRaw), Digest: TeamBytesDigest(specRaw)}, {Path: spec.Candidate.ManifestPath, Scope: "project", State: "loaded", Body: string(manifestRaw), Digest: TeamBytesDigest(manifestRaw)}}
	if review {
		loadedFiles = append(loadedFiles, dto.TeamContextFile{Path: "docs/page-comparison.json", Scope: "project", State: "loaded", Body: string(pixelRaw), Digest: TeamBytesDigest(pixelRaw)})
	}
	committed := commitTeamRoleCandidate(t, f.s, f.contexts, f.owner, delivery, loadedFiles...)
	var continuation model.TeamContextContinuation
	require.NoError(t, f.s.DB.Where("run_id = ? AND trigger_candidate_id = ?", run.ID, delivery.ID).First(&continuation).Error)
	require.NoError(t, f.s.ReconcileQuiescence(t.Context(), f.owner, run.ID, "client1"))
	continued := continuationTestPlan(t, contextOutputFixture{s: f.s, contexts: f.contexts, owner: f.owner, task: f.task(t, "capture-spec-writer")}, continuation)
	ref := "accepted:" + f.source.ID
	capture := dto.TeamPlannedTask{TaskKey: "capture", RoleKey: model.TeamRoleLeadArt, ActivityKind: "discovery", Goal: "Observe original delivered candidate bytes", InputRefs: []string{ref, "file:docs/capture.json", "file:" + spec.Candidate.ManifestPath}, InputBindings: []dto.TeamPlannedInputBinding{{Key: teamRuntimeCandidateSourceKey, Ref: ref}, {Key: teamRuntimeCandidateSpecKey, Ref: "file:docs/capture.json"}, {Key: teamRuntimeCandidateManifestKey, Ref: "file:" + spec.Candidate.ManifestPath}}, AllowedTools: []string{teamRuntimePageCaptureTool}, WritePaths: []string{"web/checkout"}, AcceptanceIDs: []string{"capture-report"}, AcceptanceCriteria: []string{"Independent review of captured facts; function remains not_run"}, VisualDesignRefs: dto.TeamVisualDesignRefs{{SourceRunID: run.ID, CandidateID: f.visual.candidate.CandidateID, StateIDs: []string{spec.Reference.StateID}}}, MaxModelSteps: 4}
	reviewer := dto.TeamPlannedTask{TaskKey: "review-capture", RoleKey: model.TeamRoleRegressionTesting, ActivityKind: "discovery", Goal: "Independently inspect capture provenance", Dependencies: []string{"capture"}, InputRefs: []string{"task:capture"}, InputBindings: []dto.TeamPlannedInputBinding{{Key: "candidate_artifacts", Ref: "task:capture"}}, AllowedTools: []string{"read_file"}, AcceptanceIDs: []string{"capture-review"}, AcceptanceCriteria: []string{"Independent facts only"}, MaxModelSteps: 4}
	if review {
		capture.InputRefs = append(capture.InputRefs, "file:docs/page-comparison.json")
		capture.InputBindings = append(capture.InputBindings, dto.TeamPlannedInputBinding{Key: teamVisualPixelSpecKey, Ref: "file:docs/page-comparison.json"})
		capture.AcceptanceIDs = []string{"capture-rgba"}
		capture.AcceptanceCriteria = []string{"Independent exact RGBA of the frozen reference and captured page; no other criterion implied"}
		capture.ImageAcceptanceRules = []dto.TeamImageAcceptanceRule{{AcceptanceID: "capture-rgba", Kind: teamVisualPixelRule, SpecRef: "file:docs/page-comparison.json", SpecSHA256: TeamBytesDigest(pixelRaw), CheckIDs: []string{teamVisualPixelCheck}}}
		reviewer.AllowedTools = []string{teamVisualPixelTool}
	}
	continued.Tasks = append(continued.Tasks, capture, reviewer)
	continued.ComplexityAssessment = complexityAssessment(teamComplexityRoutine)
	continued.ComplexityAssessment.EvidenceRefs = []string{"context:" + committed.SnapshotID}
	current, err := f.s.Read(t.Context(), f.owner, run.ID)
	require.NoError(t, err)
	proposal, err = f.s.ProposePlan(t.Context(), f.owner, run.ID, current.Version, continued)
	require.NoError(t, err)
	commitTeamRoleCandidate(t, f.s, f.contexts, f.owner, proposal)
	bundle, grant = f.prepare(t, "capture")
	var selected TeamRoleInput
	for _, input := range bundle.Inputs {
		if strings.HasPrefix(input.Key, teamRuntimePageCaptureInputPrefix) {
			require.Empty(t, selected.Key)
			selected = input
		}
	}
	require.NotEmpty(t, selected.Key)
	return f, bundle, grant, selected
}

func TestTeamRuntimePageCaptureServiceAdmitBeginRecordAndACK(t *testing.T) {
	f, bundle, grant, input := newRuntimePageCaptureServiceFixture(t)
	args := mustImageEvidenceJSON(t, teamRuntimePageCaptureArgs{BindingDigest: input.Digest})
	op, err := f.s.AdmitToolOperation(t.Context(), f.owner, grant.GrantID, grant.Token, "client1", "capture-once", teamRuntimePageCaptureTool, args)
	require.NoError(t, err)
	require.NotEqual(t, input.Digest, op.VisualBindingDigest)
	binding, err := parseTeamRuntimePageCaptureBinding([]byte(input.Body))
	require.NoError(t, err)
	spec, err := parseTeamRuntimeCaptureSpec([]byte(binding.Spec.Body))
	require.NoError(t, err)
	execution := teamRuntimePageCaptureExecution{OperationID: op.ID, GrantID: op.GrantID, VisualBindingDigest: op.VisualBindingDigest, StartID: strings.Repeat("f", 32)}
	require.Error(t, f.s.RecordToolResult(t.Context(), f.owner, op.ID, "client1", runtimePageCaptureResultJSON(t, *spec, binding.Scope, execution, input.Digest, true), "completed"))
	request := dto.TeamToolOperationBeginRequest{OperationID: op.ID, GrantID: grant.GrantID, GrantToken: grant.Token, ClientInstanceID: "client1", RequestDigest: op.RequestDigest, BindingDigest: op.VisualBindingDigest}
	start, err := f.s.BeginToolOperation(t.Context(), f.owner, f.runID, request)
	require.NoError(t, err)
	execution.StartID = start.StartID
	_, err = f.s.BeginToolOperation(t.Context(), f.owner, f.runID, request)
	requireTeamContextError(t, err, "team_operation_already_begun")
	raw := runtimePageCaptureResultJSON(t, *spec, binding.Scope, execution, input.Digest, true)
	require.NoError(t, f.s.RecordToolResult(t.Context(), f.owner, op.ID, "client1", raw, "completed"))
	require.NoError(t, f.s.RecordToolResult(t.Context(), f.owner, op.ID, "client1", raw, "completed"))
	facts, err := teamRoleFacts(f.s.DB, f.task(t, "capture"), *bundle)
	require.NoError(t, err)
	found := false
	for _, fact := range facts {
		if fact.Ref == "operation:"+op.ID {
			found = true
			require.NotEmpty(t, fact.RuntimePageCapture)
			require.Empty(t, fact.TestOutcome)
			require.Empty(t, fact.AcceptanceIDs)
		}
	}
	require.True(t, found)
	var captureResult teamRuntimePageCaptureResult
	require.NoError(t, common.Unmarshal(raw, &captureResult))
	require.NoError(t, f.s.DB.First(op, "id = ?", op.ID).Error)
	f.deliver(t, bundle, grant, op, []dto.TeamRoleDeliverable{
		{ArtifactRef: "artifact:" + op.ID + ":" + spec.Output.PNGPath, Digest: captureResult.Facts.Screenshot.RawSHA256, Status: "draft", AcceptanceIDs: bundle.AcceptanceIDs},
		{ArtifactRef: "artifact:" + op.ID + ":" + spec.Output.EvidencePath, Digest: captureResult.Facts.Evidence.RawSHA256, Status: "draft", AcceptanceIDs: bundle.AcceptanceIDs},
	})
	reviewer, _ := f.prepare(t, "review-capture")
	require.Len(t, reviewer.ReviewTargets, 1)
	current, err := f.s.Read(t.Context(), f.owner, f.runID)
	require.NoError(t, err)
	source, submission, sourceBundle, err := readTeamVisualPixelSource(f.s.DB, *current, grant.TaskID)
	require.NoError(t, err)
	pixelSpec := teamVisualPixelSpec{Actual: teamVisualPixelSpecActual{SourceTaskKey: "capture", Path: spec.Output.PNGPath}}
	actual, err := readTeamVisualPixelActual(f.s.DB, *current, *source, *submission, *sourceBundle, pixelSpec, "assigned_review")
	require.NoError(t, err)
	require.Equal(t, captureResult.Facts.Screenshot.RawSHA256, actual.SHA256)
	require.Equal(t, "image/png", actual.MimeType)
	pixelSpec.Actual.Path = spec.Output.EvidencePath
	_, err = readTeamVisualPixelActual(f.s.DB, *current, *source, *submission, *sourceBundle, pixelSpec, "assigned_review")
	require.Error(t, err, "JSON evidence is not the captured PNG")
	// Revocation permits original same-byte outbox ACK, never a new Begin.
	require.NoError(t, f.s.Cancel(t.Context(), f.owner, f.runID))
	require.NoError(t, f.s.RecordToolResult(t.Context(), f.owner, op.ID, "client1", raw, "completed"))
	_, err = f.s.BeginToolOperation(t.Context(), f.owner, f.runID, request)
	require.Error(t, err)
}

func TestTeamRuntimePageCaptureRejectsCollectionOnlyAndOwnsGap(t *testing.T) {
	f := newRuntimeCandidateServiceFixture(t, "write_file")
	run, err := f.f.s.Read(t.Context(), f.f.owner, f.f.runID)
	require.NoError(t, err)
	task := f.f.task(t, "test")
	var plan dto.TeamPlannedTask
	require.NoError(t, common.Unmarshal([]byte(task.Specification), &plan))
	plan.AllowedTools = []string{teamRuntimePageCaptureTool}
	envelope, err := teamVisualExecutionEnvelope(f.f.s.DB, *run, run.InputSnapshotID)
	require.NoError(t, err)
	envelope.ToolsCapabilities = runtimePageCaptureCapabilities(t)
	_, err = f.f.s.prepareTeamRuntimePageCaptureInputs(t.Context(), f.f.owner, *run, task, plan, *envelope, f.bundle.ReviewTargets)
	requireTeamContextError(t, err, "team_runtime_page_capture_candidate_build_provenance_missing")
	var count int64
	require.NoError(t, f.f.s.DB.Model(&model.TeamToolOperationStart{}).Where("run_id = ?", run.ID).Count(&count).Error)
	require.Zero(t, count)
	var gap model.TeamGap
	require.NoError(t, f.f.s.DB.First(&gap, "task_id = ? AND gap_key = ?", task.ID, "runtime_page_capture:"+task.ID).Error)
	require.Equal(t, model.TeamRoleMainProgram, gap.ResolutionOwner)
	require.NotEmpty(t, gap.NextAction)
}

func TestTeamRuntimePageCaptureServiceRejectsSourceScopeAndResultTampering(t *testing.T) {
	f, bundle, grant, input := newRuntimePageCaptureServiceFixture(t)
	args := mustImageEvidenceJSON(t, teamRuntimePageCaptureArgs{BindingDigest: input.Digest})
	run, err := f.s.Read(t.Context(), f.owner, f.runID)
	require.NoError(t, err)
	task := f.task(t, "capture")
	var plan dto.TeamPlannedTask
	require.NoError(t, common.Unmarshal([]byte(task.Specification), &plan))
	envelope, err := teamVisualExecutionEnvelope(f.s.DB, *run, run.InputSnapshotID)
	require.NoError(t, err)
	// One valid output root must not authorize the other file.
	scoped := plan
	scoped.WritePaths = []string{"web/checkout/runtime.png"}
	_, err = buildTeamRuntimePageCaptureInputs(f.s.DB, *run, task, scoped, *envelope, bundle.ReviewTargets, true)
	requireTeamContextError(t, err, "team_runtime_page_capture_visual_authority_missing")
	var sourceOp model.TeamToolOperation
	require.NoError(t, f.s.DB.Where("task_id = ? AND tool_name = ?", f.source.ID, "write_file").Order("created_at,id").First(&sourceOp).Error)
	original := sourceOp.RequestJSON
	require.NotNil(t, original)
	// A current delivered resource with changed original request evidence must
	// never acquire a browser start, even if the manifest hashes are unchanged.
	tampered := model.TeamDocument(`{"path":"web/candidate/index.html","content":"changed"}`)
	require.NoError(t, f.s.DB.Model(&sourceOp).Update("request_json", &tampered).Error)
	_, err = f.s.AdmitToolOperation(t.Context(), f.owner, grant.GrantID, grant.Token, "client1", "changed-source", teamRuntimePageCaptureTool, args)
	require.Error(t, err)
	require.NoError(t, f.s.DB.Model(&sourceOp).Update("request_json", original).Error)
	op, err := f.s.AdmitToolOperation(t.Context(), f.owner, grant.GrantID, grant.Token, "client1", "capture-boundaries", teamRuntimePageCaptureTool, args)
	require.NoError(t, err)
	// Revalidate original inputs again at Begin, after admission.
	require.NoError(t, f.s.DB.Model(&sourceOp).Update("request_json", &tampered).Error)
	request := dto.TeamToolOperationBeginRequest{OperationID: op.ID, GrantID: grant.GrantID, GrantToken: grant.Token, ClientInstanceID: "client1", RequestDigest: op.RequestDigest, BindingDigest: op.VisualBindingDigest}
	_, err = f.s.BeginToolOperation(t.Context(), f.owner, f.runID, request)
	require.Error(t, err)
	require.NoError(t, f.s.DB.Model(&sourceOp).Update("request_json", original).Error)
	start, err := f.s.BeginToolOperation(t.Context(), f.owner, f.runID, request)
	require.NoError(t, err)
	binding, err := parseTeamRuntimePageCaptureBinding([]byte(input.Body))
	require.NoError(t, err)
	spec, err := parseTeamRuntimeCaptureSpec([]byte(binding.Spec.Body))
	require.NoError(t, err)
	execution := teamRuntimePageCaptureExecution{OperationID: op.ID, GrantID: op.GrantID, VisualBindingDigest: op.VisualBindingDigest, StartID: start.StartID}
	raw := runtimePageCaptureResultJSON(t, *spec, binding.Scope, execution, input.Digest, true)
	for _, change := range []string{"start", "digest-domain", "scope", "environment", "second-output", "partial", "acceptance"} {
		t.Run(change, func(t *testing.T) {
			var value map[string]any
			require.NoError(t, common.Unmarshal(raw, &value))
			facts := value["facts"].(map[string]any)
			switch change {
			case "start":
				facts["execution"].(map[string]any)["start_id"] = strings.Repeat("e", 32)
			case "digest-domain":
				facts["execution"].(map[string]any)["visual_binding_digest"] = input.Digest
			case "scope":
				facts["scope"].(map[string]any)["workspace_epoch"] = "replaced-epoch"
			case "environment":
				facts["environment"] = nil
			case "second-output":
				facts["evidence"].(map[string]any)["path"] = "web/checkout/not-authorized.json"
			case "partial":
				value["artifacts"] = value["artifacts"].([]any)[:1]
			case "acceptance":
				value["acceptance_ids"] = []string{"capture-report"}
			}
			require.Error(t, f.s.RecordToolResult(t.Context(), f.owner, op.ID, "client1", mustImageEvidenceJSON(t, value), "completed"))
		})
	}
	require.NoError(t, f.s.RecordToolResult(t.Context(), f.owner, op.ID, "client1", raw, "unknown"))
	require.NoError(t, f.s.RecordToolResult(t.Context(), f.owner, op.ID, "client1", raw, "unknown"))
	_, err = f.s.BeginToolOperation(t.Context(), f.owner, f.runID, request)
	require.Error(t, err)
	_, err = teamRoleFacts(f.s.DB, task, *bundle)
	requireTeamContextError(t, err, "team_operations_pending")
	retired := *run
	require.NoError(t, f.s.DB.Model(&retired).Updates(map[string]any{"worker_epoch": retired.WorkerEpoch + 1, "updated_at": time.Now().Unix()}).Error)
	require.NoError(t, f.s.RecordToolResult(t.Context(), f.owner, op.ID, "client1", raw, "unknown"), "same-byte original facts survive worker retirement")
}
