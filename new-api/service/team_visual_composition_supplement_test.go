package service

import (
	"errors"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type compositionSupplementFixture struct {
	compositionManifestFixture
	measurement model.TeamTask
	operation   *model.TeamToolOperation
	binding     *teamImageSelfBinding
	result      []byte
}

// Real original acceptance, later plan, self admission, report ACK and separate
// report acceptance. Native decoder measurements and the report auditor's exec
// result are explicit fixture boundaries, not a native worker integration.
func newCompositionSupplementFixture(t *testing.T) compositionSupplementFixture {
	return newCompositionSupplementFixtureFromSource(t, newCompositionManifestFixture(t, false), nil)
}

type compositionSupplementProducer func(*testing.T, compositionManifestFixture, TeamRoleInput, *model.TeamToolOperation, *teamImageSelfBinding) []byte

func newCompositionSupplementFixtureFromSource(t *testing.T, prior compositionManifestFixture, producer compositionSupplementProducer) compositionSupplementFixture {
	t.Helper()
	f, ctx := prior.f, t.Context()
	var workspace model.TeamWorkspaceBinding
	require.NoError(t, f.s.DB.First(&workspace, "id = ?", prior.run.BindingID).Error)
	stored, err := f.contexts.Read(ctx, f.owner, workspace.LatestReceiptID)
	require.NoError(t, err)
	var envelope dto.TeamContextEnvelope
	require.NoError(t, common.Unmarshal([]byte(stored.EnvelopeJSON), &envelope))
	envelope.ToolsCapabilities = []byte(strings.Replace(teamImageSelfTestCapability, `"exec",`, `"read_file","exec",`, 1))
	envelope.CapabilitiesDigest, err = TeamJSONDigest(envelope.ToolsCapabilities)
	require.NoError(t, err)
	envelope.BaseContextReceiptID, envelope.BaseDigest, envelope.IdempotencyKey = stored.ID, stored.Digest, "supplement-capability"
	envelope.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: stored.ID}
	_, err = f.contexts.Submit(ctx, f.owner, encodeTeamContext(t, envelope))
	require.NoError(t, err)
	run := f.startCompositionTurn(t, "measure-accepted-original")
	specRef, specSHA := "file:docs/manifest-check.json", ""
	var checkIDs []string
	for _, file := range envelope.FileContext {
		if "file:"+file.Path == specRef {
			specSHA = file.Digest
			standard, e := parseTeamImageVerificationSpec([]byte(file.Body))
			require.NoError(t, e)
			checkIDs = standard.Coverage[0].CheckIDs
		}
	}
	require.NotEmpty(t, specSHA)
	ref := "accepted:" + f.source.ID
	measure := dto.TeamPlannedTask{TaskKey: "measure-original", RoleKey: model.TeamRoleLeadArt, ActivityKind: "discovery", Goal: "Measure the unchanged accepted PNG with a MIME-only frozen standard", InputRefs: []string{ref, specRef}, InputBindings: []dto.TeamPlannedInputBinding{{Key: "candidate_assets", Ref: ref}, {Key: "asset_specification", Ref: specRef}}, AllowedTools: []string{teamImageVerificationTool}, AcceptanceIDs: []string{"accept1"}, AcceptanceCriteria: []string{"Audit the complete fixed measurement report against its original asset binding"}, ImageAcceptanceRules: []dto.TeamImageAcceptanceRule{{AcceptanceID: "accept1", Kind: "machine_image_v1", SpecRef: specRef, SpecSHA256: specSHA, CheckIDs: checkIDs}}, MaxModelSteps: 1}
	reviewer := dto.TeamPlannedTask{TaskKey: "audit-measurement", RoleKey: model.TeamRoleRegressionTesting, ActivityKind: "discovery", Goal: "Independently audit the exact measurement journal and original asset identity", Dependencies: []string{measure.TaskKey}, InputRefs: []string{"task:" + measure.TaskKey}, InputBindings: []dto.TeamPlannedInputBinding{{Key: "measurement_report", Ref: "task:" + measure.TaskKey}}, AllowedTools: []string{"exec"}, AcceptanceIDs: []string{"audit-report"}, AcceptanceCriteria: []string{"Report audit evidence remains separate from original image acceptance"}, MaxModelSteps: 2}
	consumer := dto.TeamPlannedTask{TaskKey: "consume-measurement", RoleKey: model.TeamRoleLeadArt, ActivityKind: "discovery", Goal: "Read explicit accepted measurement without regenerating the original", Dependencies: []string{measure.TaskKey}, InputRefs: []string{ref, "task:" + measure.TaskKey}, InputBindings: []dto.TeamPlannedInputBinding{{Key: "candidate_assets", Ref: ref}, {Key: "asset_measurements", Ref: "task:" + measure.TaskKey}}, AllowedTools: []string{"read_file"}, AcceptanceIDs: []string{"later-assembly"}, AcceptanceCriteria: []string{"Assembly and independent RGBA comparison remain required"}, MaxModelSteps: 1}
	plan := dto.TeamPlan{Version: 1, Action: "continue", Summary: "Supplement dimensions without changing the accepted source", Tasks: []dto.TeamPlannedTask{measure, reviewer, consumer}, ComplexityAssessment: complexityAssessment(teamComplexityRoutine)}
	plan.ComplexityAssessment.EvidenceRefs = []string{"context:" + run.InputSnapshotID}
	require.GreaterOrEqual(t, run.MaxModelSteps-run.StartedModelSteps, 4, "report1 + independent decision/report2 + readonly consumer1 must fit actual remaining budget")
	candidate, err := f.s.ProposePlan(ctx, f.owner, run.ID, run.Version, plan)
	require.NoError(t, err)
	commitTeamRoleCandidate(t, f.s, f.contexts, f.owner, candidate)
	bundle, grant := f.prepare(t, measure.TaskKey)
	var input TeamRoleInput
	for _, item := range bundle.Inputs {
		if strings.HasPrefix(item.Key, "image_self_policy_") {
			require.Empty(t, input.Key)
			input = item
		}
	}
	policy, spec, err := parseTeamImageSelfPolicy([]byte(input.Body))
	require.NoError(t, err)
	args := mustImageEvidenceJSON(t, teamImageSelfArgs{Mode: "self", SpecPath: policy.Spec.Path, SpecSHA256: policy.Spec.SHA256, PolicyDigest: input.Digest})
	op, err := f.s.AdmitToolOperation(ctx, f.owner, grant.GrantID, grant.Token, "client1", TeamBytesDigest([]byte("measure-original-self")), teamImageVerificationTool, args)
	require.NoError(t, err)
	require.NotNil(t, op.VerificationBindingJSON)
	bound, err := parseTeamImageSelfBinding([]byte(*op.VerificationBindingJSON))
	require.NoError(t, err)
	require.Len(t, bound.Artifacts, len(prior.images))
	expectedArtifacts := map[string]string{}
	for _, original := range prior.images {
		expectedArtifacts[original.ID] = original.LocalPath
	}
	for _, artifact := range bound.Artifacts {
		require.Equal(t, f.source.ID, artifact.Producer.TaskID)
		require.Equal(t, expectedArtifacts[artifact.Producer.ArtifactID], artifact.Path)
		delete(expectedArtifacts, artifact.Producer.ArtifactID)
	}
	require.Empty(t, expectedArtifacts)
	require.Equal(t, bundle.InputSnapshotID, bound.InputSnapshotID)
	require.NotEqual(t, prior.acceptance.SubmissionID, bound.OperationID)
	observed := teamImageOperationFile{Path: prior.image.LocalPath, SHA256: prior.image.LocalSHA256, SizeBytes: prior.image.LocalSize, MimeType: prior.image.LocalMimeType, Width: 2, Height: 1, AlphaMin: 255, AlphaMax: 255, ColorSpace: "unknown"}
	facts := teamImageSelfFacts{Schema: "team-image-self-verification/v1", OperationID: op.ID, BindingDigest: op.VerificationBindingDigest, PolicyDigest: bound.PolicyDigest, SpecPath: policy.Spec.Path, SpecSHA256: policy.Spec.SHA256, CoverageIDs: policy.CoverageIDs, Files: []teamImageVerificationFileResult{{AssetID: "layer", Path: observed.Path, Status: "pass", ReasonCode: "ok", Observed: mustImageEvidenceJSON(t, observed)}}, Checks: []teamImageVerificationCheckResult{{CheckID: "mime", AssetID: "layer", Kind: "mime", Expected: spec.Checks[0].Expected, Actual: spec.Checks[0].Expected, Status: "pass", ReasonCode: "ok"}}, Status: "pass"}
	raw := mustImageEvidenceJSON(t, map[string]any{"success": true, "facts": facts})
	if producer != nil {
		raw = producer(t, prior, input, op, bound)
	} else {
		require.Len(t, prior.images, 1, "default synthetic measurement fixture is only one image")
	}
	require.NoError(t, f.s.RecordToolResult(ctx, f.owner, op.ID, "client1", raw, "completed"))
	require.NoError(t, f.s.DB.First(op, "id = ?", op.ID).Error)
	f.deliver(t, bundle, grant, op, nil)
	prior.run, prior.consumer, prior.plan = *run, f.task(t, consumer.TaskKey), consumer
	// A submitted measurement alone cannot supply dimensions.
	_, err = prior.read(t)
	require.Error(t, err)
	reviewBundle, reviewGrant := f.prepare(t, reviewer.TaskKey)
	audit := teamRecordedTestOperation(t, f.s, f.owner, reviewGrant, "audit-exact-measurement-report")
	require.NoError(t, f.review(t, reviewGrant, measure.TaskKey, "accept-measurement-report", []string{"operation:" + audit.ID}))
	f.deliver(t, reviewBundle, reviewGrant, audit, nil)
	consumerBundle, _ := f.prepare(t, consumer.TaskKey)
	require.True(t, consumerBundle.Ready)
	current, err := f.s.Read(ctx, f.owner, f.runID)
	require.NoError(t, err)
	prior.run, prior.consumer = *current, f.task(t, consumer.TaskKey)
	return compositionSupplementFixture{compositionManifestFixture: prior, measurement: f.task(t, measure.TaskKey), operation: op, binding: bound, result: raw}
}

func TestTeamVisualCompositionSupplementActualAcceptedMeasurement(t *testing.T) {
	f := newCompositionSupplementFixture(t)
	actual, err := f.read(t)
	require.NoError(t, err)
	require.EqualValues(t, 2, actual.Width)
	require.EqualValues(t, 1, actual.Height)
	require.Equal(t, f.image.LocalSHA256, actual.SHA256)
	require.Equal(t, f.f.source.ID, actual.Origin.TaskID)
	require.Equal(t, "succeeded", f.measurement.State)
	var image model.TeamImageArtifact
	var acceptance model.TeamSemanticAcceptance
	require.NoError(t, f.f.s.DB.First(&image, "id = ?", f.image.ID).Error)
	require.NoError(t, f.f.s.DB.First(&acceptance, "id = ?", f.acceptance.ID).Error)
	require.Equal(t, f.image, image)
	require.Equal(t, f.acceptance, acceptance, "supplement does not rewrite the original semantic acceptance")
	_, _, _, err = readTeamAcceptedSource(f.f.s.DB, f.run, f.measurement.ID)
	requireTeamContextError(t, err, "team_accepted_source_invalid")
}

func TestTeamVisualCompositionSupplementRejectsChangedAuthority(t *testing.T) {
	f := newCompositionSupplementFixture(t)
	auditTaskID := f.f.task(t, "audit-measurement").ID
	for _, change := range []string{"unbound", "missing-input-ref", "pending", "source-acceptance", "measurement-acceptance", "dependency", "source-edge", "unknown", "uncited-result", "result-digest", "request-digest", "binding-digest", "producer-id", "path", "sha", "size", "project", "owner"} {
		t.Run(change, func(t *testing.T) {
			rollback := errors.New("rollback only this negative fixture")
			err := f.f.s.DB.Transaction(func(tx *gorm.DB) error {
				local := f.compositionManifestFixture
				local.plan.InputBindings = append([]dto.TeamPlannedInputBinding(nil), f.plan.InputBindings...)
				switch change {
				case "unbound":
					local.plan.InputBindings = local.plan.InputBindings[:1]
				case "missing-input-ref":
					local.plan.InputRefs = local.plan.InputRefs[:1]
				case "pending":
					require.NoError(t, tx.Model(&model.TeamTask{}).Where("id = ?", f.measurement.ID).Update("state", "handed_off").Error)
				case "source-acceptance":
					require.NoError(t, tx.Model(&model.TeamSemanticAcceptance{}).Where("id = ?", f.acceptance.ID).Update("decision_digest", strings.Repeat("a", 64)).Error)
				case "measurement-acceptance":
					require.NoError(t, tx.Model(&model.TeamSemanticAcceptance{}).Where("review_task_id = ?", auditTaskID).Update("decision_digest", strings.Repeat("a", 64)).Error)
				case "dependency", "source-edge":
					a, b := f.consumer.ID, f.measurement.ID
					if change == "source-edge" {
						a, b = f.measurement.ID, f.f.source.ID
					}
					require.NoError(t, tx.Where("task_id = ? AND depends_on_id = ?", a, b).Delete(&model.TeamTaskDependency{}).Error)
				case "unknown":
					require.NoError(t, tx.Model(&model.TeamToolOperation{}).Where("id = ?", f.operation.ID).Update("state", "unknown").Error)
				case "uncited-result":
					// Even a valid alternate observation cannot replace the exact
					// result digest cited by the immutable acknowledged report.
					var result map[string]any
					require.NoError(t, common.Unmarshal(f.result, &result))
					result["facts"].(map[string]any)["files"].([]any)[0].(map[string]any)["observed"].(map[string]any)["width"] = 3
					raw := mustImageEvidenceJSON(t, result)
					digest, e := TeamJSONDigest(raw)
					require.NoError(t, e)
					require.NoError(t, tx.Model(&model.TeamToolOperation{}).Where("id = ?", f.operation.ID).Updates(map[string]any{"result_json": model.TeamDocument(raw), "result_digest": digest}).Error)
				case "result-digest", "request-digest", "binding-digest":
					column := strings.ReplaceAll(change, "-", "_")
					if change == "binding-digest" {
						column = "verification_binding_digest"
					}
					require.NoError(t, tx.Model(&model.TeamToolOperation{}).Where("id = ?", f.operation.ID).Update(column, strings.Repeat("b", 64)).Error)
				case "producer-id", "path", "sha", "size":
					column, value := "local_commit_id", any("changed")
					if change == "path" {
						column, value = "local_path", "assets/other.png"
					}
					if change == "sha" {
						column, value = "local_sha256", strings.Repeat("b", 64)
					}
					if change == "size" {
						column, value = "local_size", f.image.LocalSize+1
					}
					require.NoError(t, tx.Model(&model.TeamImageArtifact{}).Where("id = ?", f.image.ID).Update(column, value).Error)
				case "project":
					local.run.ProjectID = "another-project"
				case "owner":
					local.run.OwnerKey = strings.Repeat("f", 64)
				}
				actual, e := readTeamVisualCompositionSource(tx, local.run, local.consumer, local.plan, nil, teamVisualCompositionLayer{LayerID: "layer", SourceTaskKey: "code", Path: "assets/layer.png"}, true)
				require.Error(t, e)
				require.Nil(t, actual)
				return rollback
			})
			require.ErrorIs(t, err, rollback)
		})
	}
}

func TestTeamVisualCompositionSupplementHistoricalMeasurement(t *testing.T) {
	f := newCompositionSupplementFixture(t)
	run := f.f.startCompositionTurn(t, "reuse-accepted-measurement")
	sourceRef, measureRef := "accepted:"+f.f.source.ID, "accepted:"+f.measurement.ID
	consumer := dto.TeamPlannedTask{TaskKey: "historical-measurement-consumer", RoleKey: model.TeamRoleLeadArt, ActivityKind: "discovery", Goal: "Read the exact accepted measurement from the preceding plan", InputRefs: []string{sourceRef, measureRef}, InputBindings: []dto.TeamPlannedInputBinding{{Key: "candidate_assets", Ref: sourceRef}, {Key: "asset_measurements", Ref: measureRef}}, AllowedTools: []string{"read_file"}, AcceptanceCriteria: []string{"Full assembly remains independent"}, MaxModelSteps: 2}
	plan := dto.TeamPlan{Version: 1, Action: "continue", Summary: "Reuse measurement without execution replay", Tasks: []dto.TeamPlannedTask{consumer}, ComplexityAssessment: complexityAssessment(teamComplexityRoutine)}
	plan.ComplexityAssessment.EvidenceRefs = []string{"context:" + run.InputSnapshotID}
	proposal, err := f.f.s.ProposePlan(t.Context(), f.f.owner, run.ID, run.Version, plan)
	require.NoError(t, err)
	commitTeamRoleCandidate(t, f.f.s, f.f.contexts, f.f.owner, proposal)
	bundle, _ := f.f.prepare(t, consumer.TaskKey)
	require.True(t, bundle.Ready)
	current, err := f.f.s.Read(t.Context(), f.f.owner, run.ID)
	require.NoError(t, err)
	f.run, f.consumer, f.plan = *current, f.f.task(t, consumer.TaskKey), consumer
	actual, err := f.read(t)
	require.NoError(t, err)
	require.EqualValues(t, 2, actual.Width)
	require.NoError(t, f.f.s.RecordToolResult(t.Context(), f.f.owner, f.operation.ID, "client1", f.result, "completed"), "exact durable result replay remains valid after a real later user turn")
}
