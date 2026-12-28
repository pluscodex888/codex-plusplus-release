package service

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

type visualExecutionFixture struct {
	f        contextOutputFixture
	visual   *visualConfirmationFixture
	decision *dto.TeamVisualDecisionResponse
	request  []byte
}

// No protection/decision/grant row is seeded. Complete file writes and role
// ACKs, candidate registration, authenticated test signatures, decision CAS,
// new user turn and plan/grant all use actual services. Image measurements and
// human events remain synthetic fixture input, not installed-client evidence.
func newVisualExecutionFixture(t *testing.T) visualExecutionFixture {
	t.Helper()
	return newVisualExecutionFixtureVariant(t, "")
}

func newVisualExecutionFixtureVariant(t *testing.T, variant string) visualExecutionFixture {
	t.Helper()
	ctx := context.Background()
	s, contexts, owner, envelope, receipt := teamRunFixture(t)
	require.NoError(t, s.DB.AutoMigrate(&model.TeamVisualDesignCandidate{}, &model.TeamVisualDecisionScope{}, &model.TeamVisualDisplayChallenge{}, &model.TeamVisualDecisionRecord{}, &model.TeamVisualStateAuthorization{}))
	var old model.TeamExecutionSnapshot
	require.NoError(t, s.DB.First(&old, 1).Error)
	var config model.TeamExecutionConfig
	require.NoError(t, common.Unmarshal([]byte(old.ConfigJSON), &config))
	config.TemplateKey, config.ExecutionConfigRevision = model.TeamTemplateHeavy, 2
	config.Roles = append(config.Roles, model.TeamExecutionRole{RoleKey: model.TeamRoleLeadArt, EffectiveModel: "gpt-5.6-sol", ContractVersion: model.TeamLeadArtContractVersion})
	configBytes := visualDesignJSON(t, config)
	old.ID, old.ExecutionConfigRevision = 0, 2
	old.ConfigJSON, old.Digest = string(configBytes), TeamBytesDigest(configBytes)
	require.NoError(t, s.DB.Create(&old).Error)
	require.NoError(t, s.DB.Model(&model.Team{}).Where("id = ?", 11).Update("execution_config_revision", 2).Error)
	envelope.ToolsCapabilities = visualDesignJSON(t, map[string]any{"tools": []string{"write_file", "create_file", "read_file", "inspect_image", "exec"}, "context_document_registry": map[string]any{"schema": "document_registry/v1", "write_evidence": "fixed-context-write/v1"}, "image_verification_spec_versions": []string{teamImageVerificationSpecV2}, "visual_operation_begin": map[string]any{"schema": dto.TeamVisualOperationBeginSchema, "tools": []string{"write_file", "create_file"}}})
	if variant == "missing_capability" || variant == "unsupported_tool" {
		var caps map[string]any
		require.NoError(t, common.Unmarshal(envelope.ToolsCapabilities, &caps))
		if variant == "missing_capability" {
			delete(caps, "visual_operation_begin")
		} else {
			caps["visual_operation_begin"] = map[string]any{"schema": dto.TeamVisualOperationBeginSchema, "tools": []string{"write_file"}}
		}
		envelope.ToolsCapabilities = visualDesignJSON(t, caps)
	}
	envelope.CapabilitiesDigest, _ = TeamJSONDigest(envelope.ToolsCapabilities)
	requirements := visualProtectionGolden(t, "requirements.txt")
	envelope.FileContext = append(envelope.FileContext, dto.TeamContextFile{Path: "docs/business.md", Scope: "project", State: "loaded", Body: string(requirements), Digest: TeamBytesDigest(requirements)})
	manifest, _, _ := visualDesignFixture(t)
	specBody := visualProtectionGolden(t, "spec-v2.json")
	parsed, err := parseTeamImageVerificationSpec(specBody)
	require.NoError(t, err)
	manifest.BaselineID, manifest.Revision = parsed.VisualScope.BaselineID, parsed.VisualScope.Revision
	manifest.RequirementIDs = []string{}
	seenReq := map[string]bool{}
	seenFiles := map[string]bool{}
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
		manifest.States[i].LayerSpecification = dto.TeamVisualDesignDocumentRef{Ref: "file:docs/image-spec.json", SHA256: TeamBytesDigest(specBody)}
		for _, doc := range []dto.TeamVisualDesignDocumentRef{manifest.States[i].Environment.Document, manifest.States[i].DataFixture, manifest.States[i].DataLayoutContract} {
			p := strings.TrimPrefix(doc.Ref, "file:")
			if !seenFiles[p] {
				envelope.FileContext = append(envelope.FileContext, dto.TeamContextFile{Path: p, Scope: "project", State: "loaded", Body: p, Digest: TeamBytesDigest([]byte(p))})
				seenFiles[p] = true
			}
		}
	}
	envelope.BaseContextReceiptID, envelope.BaseDigest, envelope.IdempotencyKey = receipt.SnapshotID, receipt.Digest, "execution-capabilities"
	envelope.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: receipt.SnapshotID}
	receipt, err = contexts.Submit(ctx, owner, encodeTeamContext(t, envelope))
	require.NoError(t, err)
	accepted, _ := startTeamRun(t, s, owner, receipt)
	plan := contextOutputPlan(t, receipt.SnapshotID, "write_file")
	plan.Tasks[0].AllowedTools = []string{"write_file", "read_file", "inspect_image"}
	plan.ComplexityAssessment = complexityAssessment(teamComplexityRoutine)
	plan.ComplexityAssessment.EvidenceRefs = []string{"context:" + receipt.SnapshotID}
	planned, err := s.ProposePlan(ctx, owner, accepted.RunID, accepted.Version, plan)
	require.NoError(t, err)
	commitTeamRoleCandidate(t, s, contexts, owner, planned)
	var task model.TeamTask
	require.NoError(t, s.DB.Where("run_id = ? AND task_key = ?", accepted.RunID, "code").First(&task).Error)
	bundle, err := s.PrepareRoleBundleFromPlan(ctx, owner, accepted.RunID, task.ID, "visual-scope-writer", time.Now().Unix()+600)
	require.NoError(t, err)
	grant, err := s.IssueGrant(ctx, owner, accepted.RunID, task.ID, "client1")
	require.NoError(t, err)
	f := contextOutputFixture{s, contexts, owner, task, bundle, grant, specBody, visualDesignJSON(t, map[string]any{"path": "docs/image-spec.json", "content": string(specBody)}), "write_file"}
	imageRequest, imageResult := imageOperationSyntheticEvidence(t, "inspect_image")
	imageOp, err := s.AdmitToolOperation(ctx, owner, grant.GrantID, grant.Token, "client1", "execution-image-inspect", "inspect_image", imageRequest)
	require.NoError(t, err)
	require.NoError(t, s.RecordToolResult(ctx, owner, imageOp.ID, "client1", visualDesignJSON(t, imageResult), "completed"))
	image := imageResult["facts"].(teamImageOperationFacts).Source
	manifest.Images = []dto.TeamVisualDesignImage{{ImageID: "original", ArtifactRef: "artifact:" + imageOp.ID + ":" + image.Path, SHA256: image.SHA256, WidthPX: int64(image.Width), HeightPX: int64(image.Height)}}
	for i := range manifest.States {
		manifest.States[i].ReferenceImageID = "original"
	}
	written := visualProtectionCandidate(t, f)
	committed := commitTeamRoleCandidate(t, s, contexts, owner, written, dto.TeamContextFile{Path: "docs/image-spec.json", Scope: "project", State: "loaded", Body: string(specBody), Digest: TeamBytesDigest(specBody)})
	stored, err := contexts.Read(ctx, owner, committed.SnapshotID)
	require.NoError(t, err)
	require.NoError(t, common.Unmarshal([]byte(stored.EnvelopeJSON), &envelope))
	envelope.BaseContextReceiptID, envelope.BaseDigest = stored.ID, stored.Digest
	envelope.ClientTurnID, envelope.IdempotencyKey = "visual-implement-turn", "visual-implement-context"
	envelope.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: stored.ID}
	receipt, err = contexts.Submit(ctx, owner, encodeTeamContext(t, envelope))
	require.NoError(t, err)
	accepted, err = s.Start(ctx, owner, dto.TeamStartRequest{Model: "team:11", ContextReceiptID: receipt.SnapshotID, ClientTurnID: envelope.ClientTurnID, IdempotencyKey: "visual-implement-start", Input: []byte(`"Implement the approved visual state"`), MaxModelSteps: 8, MaxCostQuota: 10000})
	require.NoError(t, err)
	require.NoError(t, s.ReconcileQuiescence(ctx, owner, accepted.RunID, "client1"))
	run, err := s.Read(ctx, owner, accepted.RunID)
	require.NoError(t, err)
	manifest.Scope, manifest.InputSnapshotID, manifest.GoalAnchorDigest = teamVisualCandidateScope(*run), run.InputSnapshotID, run.GoalAnchorDigest
	if variant == "unacknowledged_layer_spec" {
		// An actual loaded document may be a valid candidate attachment, but
		// only the ACKed v2 specification can authorize its protected paths.
		manifest.States[0].LayerSpecification = manifest.States[0].Environment.Document
	}
	candidate, err := (TeamVisualDesignCandidateService{DB: s.DB}).Register(ctx, owner, run.ID, "execution-candidate", visualDesignJSON(t, manifest))
	require.NoError(t, err)
	visual := &visualConfirmationFixture{f: imageOperationEvidenceFixture{s: s, contexts: contexts, owner: owner, grant: grant, bundle: bundle}, candidate: candidate, run: *run, now: time.Now().UTC().Truncate(time.Second), key: ed25519.NewKeyFromSeed(bytes.Repeat([]byte{9}, ed25519.SeedSize))}
	visual.service = TeamVisualConfirmationService{DB: s.DB, Now: func() time.Time { return visual.now }}
	visual.request = dto.TeamVisualDisplayRequest{Schema: dto.TeamVisualDisplayRequestSchema, DisplayRunID: run.ID, StateIDs: []string{}, SurfaceKind: "windows_desktop", SurfaceBindingRef: "visual-execution-surface", IdempotencyKey: "execution-display"}
	for _, state := range manifest.States {
		visual.request.StateIDs = append(visual.request.StateIDs, state.StateID)
	}
	decisionRequest, _ := visualDecisionRequest(t, visual, "approve", "execution-approve", true)
	decision, err := visualDecide(t, visual, decisionRequest)
	require.NoError(t, err)
	plan = contextOutputPlan(t, receipt.SnapshotID, "create_file")
	plan.Tasks[0].ContextOutputs = nil
	plan.Tasks[0].AllowedTools = []string{"create_file", "read_file"}
	plan.Tasks[0].WritePaths = []string{"web/checkout"}
	plan.Tasks[0].VisualDesignRefs = dto.TeamVisualDesignRefs{{SourceRunID: run.ID, CandidateID: candidate.CandidateID, StateIDs: []string{manifest.States[0].StateID}}}
	if variant == "recovery_document" {
		plan.Tasks[0].ContextOutputs = []dto.TeamContextOutput{{Path: "web/checkout/recovered-spec.json", Kind: "image_verification_spec"}}
	}
	if variant == "omitted_refs" {
		plan.Tasks[0].VisualDesignRefs = nil
	}
	if variant == "omitted_state" {
		plan.Tasks[0].WritePaths = []string{"web/checkout", "mobile/checkout"}
	}
	plan.ComplexityAssessment = complexityAssessment(teamComplexityRoutine)
	plan.ComplexityAssessment.EvidenceRefs = []string{"context:" + receipt.SnapshotID}
	planned, err = s.ProposePlan(ctx, owner, run.ID, run.Version, plan)
	require.NoError(t, err)
	commitTeamRoleCandidate(t, s, contexts, owner, planned)
	f.task = model.TeamTask{}
	require.NoError(t, s.DB.Where("run_id = ? AND task_key = ? AND plan_version = ?", run.ID, "code", planned.RunVersion).First(&f.task).Error)
	f.bundle, err = s.PrepareRoleBundleFromPlan(ctx, owner, run.ID, f.task.ID, "visual-execution-quote", time.Now().Unix()+600)
	require.NoError(t, err)
	if variant == "dispatch" {
		t.Setenv("TEAM_EXECUTION_ENABLED", "true")
		admission, e := s.EnqueueTaskDispatch(ctx, owner, run.ID, f.task.ID, "client1", "visual-dispatch", nil)
		require.NoError(t, e)
		f.grant, err = s.IssueGrantWithDispatchToken(ctx, owner, run.ID, f.task.ID, "client1", admission.ID, strings.Repeat("c3", 32))
	} else {
		f.grant, err = s.IssueGrant(ctx, owner, run.ID, f.task.ID, "client1")
	}
	if variant == "" || variant == "recovery_document" || variant == "dispatch" {
		require.NoError(t, err)
		require.NotNil(t, f.grant.VisualExecution)
	} else {
		requireTeamContextError(t, err, "team_visual_execution_unavailable")
		require.Empty(t, f.grant.GrantID)
		require.Empty(t, f.grant.Token)
		require.Nil(t, f.grant.VisualExecution)
		var count int64
		require.NoError(t, s.DB.Model(&model.TeamGrant{}).Where("task_id = ?", f.task.ID).Count(&count).Error)
		require.Zero(t, count)
	}
	request := visualDesignJSON(t, map[string]any{"path": "web/checkout/button.txt", "content": "fixture"})
	if variant == "recovery_document" {
		request = visualDesignJSON(t, map[string]any{"path": "web/checkout/recovered-spec.json", "content": string(verificationGolden(t, "spec"))})
	}
	return visualExecutionFixture{f, visual, decision, request}
}

func TestTeamVisualExecutionActualACKApproveGrantBeginAndRecovery(t *testing.T) {
	f := newVisualExecutionFixture(t)
	op, err := f.f.s.AdmitToolOperation(t.Context(), f.f.owner, f.f.grant.GrantID, f.f.grant.Token, "client1", "protected-create", "create_file", f.request)
	require.NoError(t, err)
	require.NotEmpty(t, op.VisualBindingDigest)
	require.NotNil(t, op.RequestJSON)
	before, err := f.f.s.ReadToolOperationStart(t.Context(), f.f.owner, op.RunID, op.ID)
	require.NoError(t, err)
	require.Equal(t, "not_started", before.State)
	require.False(t, before.MayExecute)
	r := dto.TeamToolOperationBeginRequest{OperationID: op.ID, GrantID: op.GrantID, GrantToken: f.f.grant.Token, ClientInstanceID: "client1", RequestDigest: op.RequestDigest, BindingDigest: op.VisualBindingDigest}
	started, err := f.f.s.BeginToolOperation(t.Context(), f.f.owner, op.RunID, r)
	require.NoError(t, err)
	require.True(t, started.MayExecute)
	_, err = f.f.s.BeginToolOperation(t.Context(), f.f.owner, op.RunID, r)
	requireTeamContextError(t, err, "team_operation_already_begun")
	recovered, err := f.f.s.ReadToolOperationStart(t.Context(), f.f.owner, op.RunID, op.ID)
	require.NoError(t, err)
	require.Equal(t, "started", recovered.State)
	require.False(t, recovered.MayExecute)
	require.Equal(t, started.StartID, recovered.StartID)
	_, err = f.f.s.ReadToolOperationStart(t.Context(), TeamOwner{UserID: 999, AnswerUserID: f.f.owner.AnswerUserID}, op.RunID, op.ID)
	require.Error(t, err)
	revoke := visualRevokeRequest(t, f.visual, f.decision, []string{f.visual.request.StateIDs[0]}, "execution-revoke", f.decision.CurrentScopeVersion)
	_, err = visualRevoke(t, f.visual, revoke)
	require.NoError(t, err)
	_, err = f.f.s.RenewGrant(t.Context(), f.f.owner, op.RunID, op.GrantID, f.f.grant.Token, "client1")
	require.Error(t, err)
	result := []byte(`{"creation":{"path":"web/checkout/button.txt","kind":"file","created":true}}`)
	require.NoError(t, f.f.s.RecordToolResult(t.Context(), f.f.owner, op.ID, "client1", result, "completed"))
	recovered, err = f.f.s.ReadToolOperationStart(t.Context(), f.f.owner, op.RunID, op.ID)
	require.NoError(t, err)
	require.False(t, recovered.MayExecute)
}

func TestTeamVisualExecutionRevokeBeforeBeginAndUnrelatedState(t *testing.T) {
	for _, unrelated := range []bool{false, true} {
		t.Run(map[bool]string{false: "affected", true: "unrelated"}[unrelated], func(t *testing.T) {
			f := newVisualExecutionFixture(t)
			op, err := f.f.s.AdmitToolOperation(t.Context(), f.f.owner, f.f.grant.GrantID, f.f.grant.Token, "client1", "before-withdraw", "create_file", f.request)
			require.NoError(t, err)
			index := 0
			if unrelated {
				index = 1
			}
			revoke := visualRevokeRequest(t, f.visual, f.decision, []string{f.visual.request.StateIDs[index]}, "before-begin", f.decision.CurrentScopeVersion)
			_, err = visualRevoke(t, f.visual, revoke)
			require.NoError(t, err)
			r := dto.TeamToolOperationBeginRequest{OperationID: op.ID, GrantID: op.GrantID, GrantToken: f.f.grant.Token, ClientInstanceID: "client1", RequestDigest: op.RequestDigest, BindingDigest: op.VisualBindingDigest}
			started, err := f.f.s.BeginToolOperation(t.Context(), f.f.owner, op.RunID, r)
			if unrelated {
				require.NoError(t, err)
				require.True(t, started.MayExecute)
			} else {
				require.Error(t, err)
				require.Nil(t, started)
				requireTeamContextError(t, f.f.s.RecordToolResult(t.Context(), f.f.owner, op.ID, "client1", []byte(`{"success":true}`), "completed"), "team_operation_not_started")
				require.NoError(t, f.f.s.RecordToolResult(t.Context(), f.f.owner, op.ID, "client1", []byte(`{"reason":"withdrawn before start"}`), "canceled"))
			}
		})
	}
}
