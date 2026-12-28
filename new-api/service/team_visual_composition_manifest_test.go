package service

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/require"
)

type compositionManifestFixture struct {
	f          *visualCompositionServiceFixture
	run        model.TeamRun
	consumer   model.TeamTask
	plan       dto.TeamPlannedTask
	image      model.TeamImageArtifact
	images     []model.TeamImageArtifact
	op         *model.TeamToolOperation
	acceptance model.TeamSemanticAcceptance
}

// The source uses real image relay admission, provider-response bookkeeping,
// local artifact ACK, RoleResult, independent verification and semantic
// acceptance. Provider bytes and native measurement are explicit fixtures.
func newCompositionManifestFixture(t *testing.T, citeMeasurement bool, secondWidth ...int) compositionManifestFixture {
	return newCompositionManifestFixtureWithOptions(t, citeMeasurement, compositionManifestOptions{}, secondWidth...)
}

type compositionManifestOptions struct {
	initialBudget int
	extraPNGs     []string
}

func newCompositionManifestFixtureWithOptions(t *testing.T, citeMeasurement bool, options compositionManifestOptions, secondWidth ...int) compositionManifestFixture {
	t.Helper()
	ctx := t.Context()
	s, contexts, owner, e, receipt := teamRunFixture(t)
	var prior model.TeamExecutionSnapshot
	require.NoError(t, s.DB.First(&prior, 1).Error)
	var config model.TeamExecutionConfig
	require.NoError(t, common.Unmarshal([]byte(prior.ConfigJSON), &config))
	config.TemplateKey, config.ExecutionConfigRevision = model.TeamTemplateHeavy, 2
	config.Roles = append(config.Roles, model.TeamExecutionRole{RoleKey: model.TeamRoleArt, EffectiveModel: "gpt-image-2", ContractVersion: model.TeamRoleContractVersion}, model.TeamExecutionRole{RoleKey: model.TeamRoleLeadArt, EffectiveModel: "gpt-5.6-sol", ContractVersion: model.TeamLeadArtContractVersion})
	configRaw := mustImageEvidenceJSON(t, config)
	prior.ID, prior.ExecutionConfigRevision, prior.ConfigJSON, prior.Digest = 0, 2, string(configRaw), TeamBytesDigest(configRaw)
	require.NoError(t, s.DB.Create(&prior).Error)
	require.NoError(t, s.DB.Model(&model.Team{}).Where("id = ?", 11).Update("execution_config_revision", 2).Error)
	// No expected dimensions exist in this standard. Only observed dimensions
	// can make it into the later composition source.
	spec := teamImageVerificationSpec{Schema: "team-image-verification-spec/v1", AssetList: []teamImageVerificationAsset{{AssetID: "layer", Path: "assets/layer.png"}}, Checks: []teamImageVerificationCheck{{CheckID: "mime", AssetID: "layer", Kind: "mime", Expected: json.RawMessage(`{"mime_type":"image/png"}`)}}, Coverage: []teamImageVerificationCoverage{{AcceptanceID: "accept1", Kind: "machine_image_v1", CheckIDs: []string{"mime"}}}}
	pngs := [][]byte{compositionServicePNG(t, "red-strip.png")}
	for _, name := range options.extraPNGs {
		id := strings.TrimSuffix(name, ".png")
		spec.AssetList = append(spec.AssetList, teamImageVerificationAsset{AssetID: id, Path: "assets/" + name})
		spec.Checks = append(spec.Checks, teamImageVerificationCheck{CheckID: "mime-" + id, AssetID: id, Kind: "mime", Expected: json.RawMessage(`{"mime_type":"image/png"}`)})
		spec.Coverage[0].CheckIDs = append(spec.Coverage[0].CheckIDs, "mime-"+id)
		pngs = append(pngs, compositionServicePNG(t, name))
	}
	specRaw := mustImageEvidenceJSON(t, spec)
	e.FileContext = append(e.FileContext, dto.TeamContextFile{Path: "docs/manifest-check.json", State: "loaded", Body: string(specRaw), Digest: TeamBytesDigest(specRaw)})
	e.ToolsCapabilities = json.RawMessage(`{"tools":["exec","read_file","verify_image_assets"]}`)
	e.CapabilitiesDigest, _ = TeamJSONDigest(e.ToolsCapabilities)
	e.BaseContextReceiptID, e.BaseDigest, e.IdempotencyKey = receipt.SnapshotID, receipt.Digest, "manifest-check-context"
	e.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: receipt.SnapshotID}
	receipt, err := contexts.Submit(ctx, owner, encodeTeamContext(t, e))
	require.NoError(t, err)
	var accepted *dto.TeamRunAccepted
	if options.initialBudget == 0 {
		accepted, _ = startTeamRun(t, s, owner, receipt)
	} else {
		accepted, err = s.Start(ctx, owner, dto.TeamStartRequest{Model: "team:11", ContextReceiptID: receipt.SnapshotID, ClientTurnID: e.ClientTurnID, IdempotencyKey: "manifest-native-start", Input: []byte(`"Preserve originals, measure and compose under independent review"`), MaxModelSteps: options.initialBudget, MaxCostQuota: 10000})
		require.NoError(t, err)
	}
	plan := simpleTeamPlan(receipt.SnapshotID)
	plan.ComplexityAssessment = complexityAssessment(teamComplexityRoutine)
	plan.ComplexityAssessment.EvidenceRefs = []string{"context:" + receipt.SnapshotID}
	source := &plan.Tasks[0]
	source.RoleKey, source.ActivityKind = model.TeamRoleArt, "discovery"
	source.MaxModelSteps = 2
	source.AllowedTools, source.WritePaths, source.AcceptanceIDs = nil, nil, []string{"accept1"}
	source.InputRefs = []string{"file:docs/manifest-check.json"}
	source.InputBindings = []dto.TeamPlannedInputBinding{{Key: "asset_specification", Ref: source.InputRefs[0]}, {Key: "reference_assets", Ref: source.InputRefs[0]}}
	if citeMeasurement {
		source.AcceptanceCriteria = []string{"Independent fixed measurement confirms the declared PNG MIME rule"}
		source.ImageAcceptanceRules = []dto.TeamImageAcceptanceRule{{AcceptanceID: "accept1", Kind: "machine_image_v1", SpecRef: source.InputRefs[0], SpecSHA256: TeamBytesDigest(specRaw), CheckIDs: spec.Coverage[0].CheckIDs}}
	}
	plan.Tasks[1].ActivityKind, plan.Tasks[1].MaxModelSteps = "discovery", 6
	plan.Tasks[1].AllowedTools = []string{teamImageVerificationTool, "exec"}
	plan.Tasks[1].InputBindings = []dto.TeamPlannedInputBinding{{Key: "candidate_assets", Ref: "task:code"}}
	candidate, err := s.ProposePlan(ctx, owner, accepted.RunID, accepted.Version, plan)
	require.NoError(t, err)
	commitTeamRoleCandidate(t, s, contexts, owner, candidate)
	f := &visualCompositionServiceFixture{visualPixelServiceFixture: visualPixelServiceFixture{s: s, contexts: contexts, owner: owner, runID: accepted.RunID}}
	bundle, grant := f.prepare(t, "code")
	f.source = f.task(t, "code")
	meta := TeamRoleRelayMetadata{Protocol: "team-context/v1", RunID: f.runID, TaskID: grant.TaskID, GrantID: grant.GrantID, GrantToken: grant.Token, ClientInstanceID: "client1", ModelStepIdempotencyKey: "manifest-image", BundleDigest: bundle.Digest}
	auth, err := s.AuthorizeRoleRelay(ctx, owner, meta, mustImageEvidenceJSON(t, map[string]any{"model": "gpt-image-2", "prompt": "fixture source layer", "n": len(pngs)}))
	require.NoError(t, err)
	var request dto.ImageRequest
	require.NoError(t, common.Unmarshal(auth.Request, &request))
	observer := &TeamRoleRelay{Service: s, Authorization: auth}
	_, err = observer.Reserve(ctx, &relaycommon.RelayInfo{UserId: owner.UserID, AnswerUserID: owner.AnswerUserID, OriginModelName: auth.Task.Model, Request: &request, PriceData: types.PriceData{UsePrice: true, ModelPrice: .001, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}}})
	require.NoError(t, err)
	require.NoError(t, observer.BeginWireSend(ctx, "images", auth.Request))
	data := []any{}
	for _, png := range pngs {
		data = append(data, map[string]any{"b64_json": base64.StdEncoding.EncodeToString(png)})
	}
	observer.ObserveImageResponse(mustImageEvidenceJSON(t, map[string]any{"data": data}))
	observer.Billing.recordBilling(10, nil)
	require.NoError(t, observer.Finish(ctx))
	var images []model.TeamImageArtifact
	require.NoError(t, s.DB.Where("step_id = ?", observer.Step.ID).Order("ordinal").Find(&images).Error)
	require.Len(t, images, len(pngs))
	for i := range images {
		localCommitID := "manifest-local-" + spec.AssetList[i].AssetID
		if i == 0 {
			localCommitID = "manifest-layer-local"
		}
		_, err = s.AcknowledgeImageArtifact(ctx, owner, f.runID, TeamImageArtifactACK{ArtifactID: images[i].ID, GrantID: grant.GrantID, GrantToken: grant.Token, ClientInstanceID: "client1", LocalCommitID: localCommitID, LocalPath: spec.AssetList[i].Path, SHA256: TeamBytesDigest(pngs[i]), Size: int64(len(pngs[i])), MimeType: "image/png"})
		require.NoError(t, err)
		require.NoError(t, s.DB.First(&images[i], "id = ?", images[i].ID).Error)
	}
	image := images[0]
	_, views, err := s.ImageDeliveryProjection(ctx, owner, f.runID)
	require.NoError(t, err)
	require.Len(t, views, 1)
	candidate, err = s.SubmitRoleResult(ctx, owner, f.runID, TeamRoleSubmitRequest{GrantID: grant.GrantID, GrantToken: grant.Token, ClientInstanceID: "client1", ModelStepID: observer.Step.ID, Result: mustImageEvidenceJSON(t, views[0].Result)})
	require.NoError(t, err)
	chain := leadArtDeliveryChain{s, contexts, owner, f.runID}
	chain.commit(t, candidate, []json.RawMessage{views[0].HistoryItem})
	reviewBundle, reviewGrant := f.prepare(t, "test")
	var input TeamRoleInput
	for _, item := range reviewBundle.Inputs {
		if strings.HasPrefix(item.Key, "image_verification_") {
			input = item
		}
	}
	binding, _, err := parseTeamImageVerificationBinding([]byte(input.Body))
	require.NoError(t, err)
	args := mustImageEvidenceJSON(t, teamImageVerificationArgs{SpecPath: binding.Spec.Path, SpecSHA256: binding.Spec.SHA256, SubmissionID: binding.Target.SubmissionID})
	op, err := s.AdmitToolOperation(ctx, owner, reviewGrant.GrantID, reviewGrant.Token, "client1", "measure-manifest", teamImageVerificationTool, args)
	require.NoError(t, err)
	observed := teamImageOperationFile{Path: image.LocalPath, SHA256: image.LocalSHA256, MimeType: "image/png", SizeBytes: image.LocalSize, Width: 2, Height: 1, AlphaMin: 255, AlphaMax: 255, ColorSpace: "unknown"}
	facts := teamImageVerificationFacts{Schema: "team-image-verification/v1", BindingDigest: input.Digest, SpecPath: binding.Spec.Path, SpecSHA256: binding.Spec.SHA256, SubmissionID: binding.Target.SubmissionID, CoverageIDs: binding.CoverageIDs, Files: []teamImageVerificationFileResult{{AssetID: "layer", Path: image.LocalPath, Status: "pass", ReasonCode: "ok", Observed: mustImageEvidenceJSON(t, observed)}}, Checks: []teamImageVerificationCheckResult{{CheckID: "mime", AssetID: "layer", Kind: "mime", Expected: spec.Checks[0].Expected, Actual: spec.Checks[0].Expected, Status: "pass", ReasonCode: "ok"}}, Status: "pass"}
	for i := 1; i < len(images); i++ {
		measured := observed
		measured.Path, measured.SHA256, measured.SizeBytes = images[i].LocalPath, images[i].LocalSHA256, images[i].LocalSize
		if strings.HasSuffix(measured.Path, "blue-square.png") {
			measured.Width, measured.Height, measured.AlphaMin, measured.AlphaMax, measured.HasTransparency = 2, 2, 128, 128, true
		} else {
			require.True(t, strings.HasSuffix(measured.Path, "reference.png"))
			measured.Width, measured.Height = 3, 2
		}
		facts.Files = append(facts.Files, teamImageVerificationFileResult{AssetID: spec.AssetList[i].AssetID, Path: measured.Path, Status: "pass", ReasonCode: "ok", Observed: mustImageEvidenceJSON(t, measured)})
		facts.Checks = append(facts.Checks, teamImageVerificationCheckResult{CheckID: spec.Checks[i].CheckID, AssetID: spec.AssetList[i].AssetID, Kind: "mime", Expected: spec.Checks[i].Expected, Actual: spec.Checks[i].Expected, Status: "pass", ReasonCode: "ok"})
	}
	require.NoError(t, s.RecordToolResult(ctx, owner, op.ID, "client1", mustImageEvidenceJSON(t, map[string]any{"success": true, "facts": facts}), "completed"))
	require.NoError(t, s.DB.First(op, "id = ?", op.ID).Error)
	ref := "operation:" + op.ID
	refs := []string{ref}
	if len(secondWidth) > 0 {
		second, err := s.AdmitToolOperation(ctx, owner, reviewGrant.GrantID, reviewGrant.Token, "client1", "second-manifest-measurement", teamImageVerificationTool, args)
		require.NoError(t, err)
		observed.Width = secondWidth[0]
		facts.Files[0].Observed = mustImageEvidenceJSON(t, observed)
		require.NoError(t, s.RecordToolResult(ctx, owner, second.ID, "client1", mustImageEvidenceJSON(t, map[string]any{"success": true, "facts": facts}), "completed"))
		refs = append(refs, "operation:"+second.ID)
	}
	if !citeMeasurement {
		generic := teamRecordedTestOperation(t, s, owner, reviewGrant, "accept-without-measurement-reference")
		refs = []string{"operation:" + generic.ID}
	}
	require.NoError(t, f.review(t, reviewGrant, "code", "accept-manifest-source", refs))
	f.deliver(t, reviewBundle, reviewGrant, op, nil)
	run := f.startCompositionTurn(t, "reuse-original-manifest")
	ref = "accepted:" + f.source.ID
	consumer := dto.TeamPlannedTask{TaskKey: "reuse", RoleKey: model.TeamRoleLeadArt, ActivityKind: "discovery", Goal: "Read accepted original asset without executing its old task", InputRefs: []string{ref}, InputBindings: []dto.TeamPlannedInputBinding{{Key: "candidate_assets", Ref: ref}}, AcceptanceIDs: []string{"later-assembly"}, AcceptanceCriteria: []string{"Independent complete assembly verification remains required"}, AllowedTools: []string{"read_file"}, MaxModelSteps: 1}
	nextPlan := dto.TeamPlan{Version: 1, Action: "continue", Summary: "Reuse accepted original", Tasks: []dto.TeamPlannedTask{consumer}, ComplexityAssessment: complexityAssessment(teamComplexityRoutine)}
	nextPlan.ComplexityAssessment.EvidenceRefs = []string{"context:" + run.InputSnapshotID}
	proposal, err := s.ProposePlan(ctx, owner, f.runID, run.Version, nextPlan)
	require.NoError(t, err)
	commitTeamRoleCandidate(t, s, contexts, owner, proposal)
	prepared, err := s.PrepareRoleBundleFromPlan(ctx, owner, f.runID, f.task(t, "reuse").ID, "reuse-manifest", time.Now().Unix()+600)
	require.NoError(t, err)
	require.True(t, prepared.Ready)
	current, err := s.Read(ctx, owner, f.runID)
	require.NoError(t, err)
	var acceptance model.TeamSemanticAcceptance
	require.NoError(t, s.DB.First(&acceptance, "review_task_id = ?", reviewGrant.TaskID).Error)
	return compositionManifestFixture{f: f, run: *current, consumer: f.task(t, "reuse"), plan: consumer, image: image, images: images, op: op, acceptance: acceptance}
}

func (f compositionManifestFixture) read(t *testing.T) (*teamVisualCompositionSource, error) {
	t.Helper()
	return readTeamVisualCompositionSource(f.f.s.DB.WithContext(t.Context()), f.run, f.consumer, f.plan, nil, teamVisualCompositionLayer{LayerID: "layer", SourceTaskKey: "code", Path: "assets/layer.png"}, true)
}

func TestTeamVisualCompositionManifestMeasuredAcceptedSource(t *testing.T) {
	f := newCompositionManifestFixture(t, true)
	actual, err := f.read(t)
	require.NoError(t, err)
	require.EqualValues(t, 2, actual.Width)
	require.EqualValues(t, 1, actual.Height)
	require.Equal(t, f.image.LocalSHA256, actual.SHA256)
	require.Equal(t, f.image.LocalSize, actual.SizeBytes)
	require.Equal(t, "accepted_dependency", actual.Origin.Access)
	require.Less(t, actual.Origin.PlanVersion, f.run.Version)
	var producer teamVisualCompositionImageManifestProducer
	require.NoError(t, common.DecodeJsonStrict(actual.Origin.Producer, &producer))
	require.Equal(t, teamVisualCompositionImageManifestProducer{Kind: "image_manifest", ImageArtifactID: f.image.ID, GrantID: f.image.GrantID, ModelStepID: f.image.StepID, ResponseDigest: f.image.ResponseDigest, LocalCommitID: f.image.LocalCommitID}, producer)
	var after model.TeamImageArtifact
	require.NoError(t, f.f.s.DB.First(&after, "id = ?", f.image.ID).Error)
	require.Equal(t, f.image, after, "reading does not rewrite the original local receipt or renew execution")
}

func TestTeamVisualCompositionManifestIgnoresUncitedMeasurement(t *testing.T) {
	f := newCompositionManifestFixture(t, false)
	actual, err := f.read(t)
	require.Nil(t, actual)
	requireTeamContextError(t, err, "team_visual_composition_source_dimensions_missing")
}

func TestTeamVisualCompositionManifestDoesNotChooseOneConflictingMeasurement(t *testing.T) {
	for _, width := range []int{2, 3} {
		name := "same"
		if width == 3 {
			name = "conflicting"
		}
		t.Run(name, func(t *testing.T) {
			f := newCompositionManifestFixture(t, true, width)
			actual, err := f.read(t)
			if width == 2 {
				require.NoError(t, err)
				require.EqualValues(t, 2, actual.Width)
			} else {
				require.Error(t, err)
				require.Nil(t, actual)
			}
		})
	}
}

func TestTeamVisualCompositionManifestRejectsChangedProof(t *testing.T) {
	for _, name := range []string{"owner", "project", "local-size", "local-sha", "local-path", "local-commit", "producer-response", "operation-state", "operation-result-digest", "operation-grant", "operation-request", "measurement-size", "measurement-sha", "measurement-path", "review-target", "acceptance-ref", "acceptance-step"} {
		t.Run(name, func(t *testing.T) {
			f := newCompositionManifestFixture(t, true)
			db := f.f.s.DB
			switch name {
			case "owner":
				f.run.OwnerKey = strings.Repeat("f", 64)
			case "project":
				f.run.ProjectID = "other-project"
			case "local-size":
				require.NoError(t, db.Model(&f.image).Update("local_size", f.image.LocalSize+1).Error)
			case "local-sha":
				require.NoError(t, db.Model(&f.image).Update("local_sha256", strings.Repeat("b", 64)).Error)
			case "local-path":
				require.NoError(t, db.Model(&f.image).Update("local_path", "assets/other.png").Error)
			case "local-commit":
				require.NoError(t, db.Model(&f.image).Update("local_commit_id", "").Error)
			case "producer-response":
				require.NoError(t, db.Model(&f.image).Update("response_digest", strings.Repeat("b", 64)).Error)
			case "operation-state":
				require.NoError(t, db.Model(f.op).Update("state", "unknown").Error)
			case "operation-result-digest":
				require.NoError(t, db.Model(f.op).Update("result_digest", strings.Repeat("b", 64)).Error)
			case "operation-grant":
				require.NoError(t, db.Model(f.op).Update("grant_id", common.GetUUID()).Error)
			case "operation-request":
				require.NoError(t, db.Model(f.op).Update("request_digest", strings.Repeat("b", 64)).Error)
			case "measurement-size", "measurement-sha", "measurement-path":
				var result map[string]any
				require.NoError(t, common.Unmarshal([]byte(f.op.ResultJSON), &result))
				observed := result["facts"].(map[string]any)["files"].([]any)[0].(map[string]any)["observed"].(map[string]any)
				if name == "measurement-size" {
					observed["size_bytes"] = f.image.LocalSize + 1
				}
				if name == "measurement-sha" {
					observed["sha256"] = strings.Repeat("c", 64)
				}
				if name == "measurement-path" {
					observed["path"] = "assets/other.png"
				}
				raw := mustImageEvidenceJSON(t, result)
				digest, err := TeamJSONDigest(raw)
				require.NoError(t, err)
				require.NoError(t, db.Model(f.op).Updates(map[string]any{"result_json": string(raw), "result_digest": digest}).Error)
			case "review-target":
				require.NoError(t, db.Model(&f.acceptance).Update("review_task_id", f.consumer.ID).Error)
			case "acceptance-ref":
				var decision TeamReviewDecision
				require.NoError(t, common.Unmarshal([]byte(f.acceptance.EvidenceJSON), &decision))
				decision.EvidenceRefs = []string{"operation:" + common.GetUUID()}
				raw := mustImageEvidenceJSON(t, decision)
				digest, err := TeamJSONDigest(raw)
				require.NoError(t, err)
				require.NoError(t, db.Model(&f.acceptance).Updates(map[string]any{"evidence_json": string(raw), "decision_digest": digest}).Error)
			case "acceptance-step":
				require.NoError(t, db.Model(&model.TeamModelStep{}).Where("id = ?", f.acceptance.ModelStepID).Update("state", "unknown").Error)
			}
			actual, err := f.read(t)
			require.Error(t, err)
			require.Nil(t, actual)
		})
	}
}
