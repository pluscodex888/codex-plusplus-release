package service

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

type imageOperationEvidenceFixture struct {
	s        TeamRunService
	contexts TeamContextService
	owner    TeamOwner
	grant    *dto.TeamExecutionGrant
	bundle   *TeamRoleBundle
	reviewer model.TeamTask
}

func newImageOperationEvidenceFixture(t *testing.T) imageOperationEvidenceFixture {
	t.Helper()
	s, contexts, owner, e, receipt := teamRunFixture(t)
	e.ToolsCapabilities = json.RawMessage(`{"tools":["exec","apply_patch","inspect_image","crop_image"],"cancel":true}`)
	e.CapabilitiesDigest, _ = TeamJSONDigest(e.ToolsCapabilities)
	e.BaseContextReceiptID, e.BaseDigest, e.IdempotencyKey = receipt.SnapshotID, receipt.Digest, "image-tool-capabilities"
	e.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: receipt.SnapshotID}
	var err error
	receipt, err = contexts.Submit(context.Background(), owner, encodeTeamContext(t, e))
	require.NoError(t, err)
	run, _ := startTeamRun(t, s, owner, receipt)
	plan := simpleTeamPlan(receipt.SnapshotID)
	plan.Tasks[0].AllowedTools, plan.Tasks[0].WritePaths = []string{"exec", "inspect_image", "crop_image"}, []string{"assets"}
	// Discovery can prepare an independent review bundle before implementation
	// prerequisites are supplied; no model is invoked by this fixture.
	plan.Tasks[1].ActivityKind = "discovery"
	plan.Tasks[1].AcceptanceIDs = []string{"accept1"}
	plan.Tasks[1].AllowedTools = []string{"inspect_image"}
	candidate, err := s.ProposePlan(context.Background(), owner, run.RunID, run.Version, plan)
	require.NoError(t, err)
	commitTeamRoleCandidate(t, s, contexts, owner, candidate)
	var code, reviewer model.TeamTask
	require.NoError(t, s.DB.Where("run_id = ? AND task_key = ?", run.RunID, "code").First(&code).Error)
	require.NoError(t, s.DB.Where("run_id = ? AND task_key = ?", run.RunID, "test").First(&reviewer).Error)
	bundle := freezeTeamTestBundle(t, s, owner, code)
	grant, err := s.IssueGrant(context.Background(), owner, run.RunID, code.ID, "client1")
	require.NoError(t, err)
	return imageOperationEvidenceFixture{s, contexts, owner, grant, bundle, reviewer}
}

func imageOperationSyntheticEvidence(t *testing.T, tool string) ([]byte, map[string]any) {
	t.Helper()
	sourceSHA, outputSHA := TeamBytesDigest([]byte("fixture original")), TeamBytesDigest([]byte("fixture crop"))
	args := map[string]any{"path": "references/original.png", "expected_sha256": sourceSHA}
	source := teamImageOperationFile{Path: "references/original.png", SHA256: sourceSHA, MimeType: "image/png", SizeBytes: 100, Width: 20, Height: 10, HasTransparency: true, AlphaMin: 0, AlphaMax: 255, ColorSpace: "unknown"}
	facts := teamImageOperationFacts{Schema: "team-image-operation/v1", Operation: tool, Source: source, Preview: teamImageOperationPreview{SHA256: TeamBytesDigest([]byte("fixture preview")), SourceSHA256: sourceSHA, MimeType: "image/png", SizeBytes: 80, Width: 20, Height: 10, Transform: "nearest-neighbor-fit-256/v1"}}
	result := map[string]any{"success": true, "facts": facts, "artifacts": []any{}}
	if tool == "crop_image" {
		rect := teamImageOperationRect{X: 2, Y: 1, Width: 4, Height: 3}
		args = map[string]any{"path": source.Path, "source_sha256": sourceSHA, "output_path": "assets/crop.png", "rect": rect}
		facts.Output = &teamImageOperationFile{Path: "assets/crop.png", SHA256: outputSHA, MimeType: "image/png", SizeBytes: 90, Width: 4, Height: 3, HasTransparency: true, AlphaMin: 0, AlphaMax: 255, ColorSpace: "unknown", SourceSHA256: sourceSHA, Rect: &rect}
		facts.Preview.SourceSHA256, facts.Preview.Width, facts.Preview.Height = outputSHA, 4, 3
		result["facts"] = facts
		result["artifacts"] = []any{map[string]any{"path": "assets/crop.png", "digest": outputSHA, "state": "completed"}}
	}
	raw, err := common.Marshal(args)
	require.NoError(t, err)
	return raw, result
}

func (f imageOperationEvidenceFixture) admit(t *testing.T, tool, key string, request []byte) *model.TeamToolOperation {
	t.Helper()
	op, err := f.s.AdmitToolOperation(context.Background(), f.owner, f.grant.GrantID, f.grant.Token, "client1", key, tool, request)
	require.NoError(t, err)
	require.NotNil(t, op.RequestJSON)
	require.Equal(t, string(request), string(*op.RequestJSON))
	return op
}

func TestTeamImageOperationV1InspectCropAndStructuredHandoff(t *testing.T) {
	ctx := context.Background()
	f := newImageOperationEvidenceFixture(t)
	var crop *model.TeamToolOperation
	var cropFacts json.RawMessage
	for _, tool := range []string{"inspect_image", "crop_image"} {
		request, result := imageOperationSyntheticEvidence(t, tool)
		op := f.admit(t, tool, tool, request)
		raw, err := common.Marshal(result)
		require.NoError(t, err)
		require.NoError(t, f.s.RecordToolResult(ctx, f.owner, op.ID, "client1", raw, "completed"))
		require.NoError(t, f.s.RecordToolResult(ctx, f.owner, op.ID, "client1", raw, "completed"))
		require.NoError(t, f.s.DB.First(op, "id = ?", op.ID).Error)
		if tool == "crop_image" {
			crop, cropFacts = op, mustImageEvidenceJSON(t, result["facts"])
		}
	}
	result := dto.TeamRoleResult{SchemaVersion: 1, TaskID: f.grant.TaskID, RoleKey: f.grant.RoleKey, ContractVersion: f.bundle.Contract.ContractVersion, InputSnapshotID: f.bundle.InputSnapshotID, ActivityKind: f.bundle.ActivityKind, Outcome: "delivered", Summary: "Synthetic local crop, independent review is still required", NextRecipient: model.TeamRoleRegressionTesting,
		Deliverables: []dto.TeamRoleDeliverable{{ArtifactRef: "artifact:" + crop.ID + ":assets/crop.png", Digest: TeamBytesDigest([]byte("fixture crop")), Status: "draft", AcceptanceIDs: []string{"accept1"}}},
		Evidence:     []dto.TeamRoleEvidence{{Source: "tool_journal", Version: crop.ResultDigest, ActualResultRef: "operation:" + crop.ID}}}
	raw := mustImageEvidenceJSON(t, result)
	step := teamCompletedJSONStep(t, f.s, f.owner, f.grant, "image-report", raw)
	candidate, err := f.s.SubmitRoleResult(ctx, f.owner, f.grant.RunID, TeamRoleSubmitRequest{GrantID: f.grant.GrantID, GrantToken: f.grant.Token, ClientInstanceID: "client1", ModelStepID: step.ID, Result: raw})
	require.NoError(t, err)
	commitTeamRoleCandidate(t, f.s, f.contexts, f.owner, candidate)
	bundle, err := f.s.PrepareRoleBundleFromPlan(ctx, f.owner, f.grant.RunID, f.reviewer.ID, "fixture-quote", time.Now().Unix()+600)
	require.NoError(t, err)
	require.Len(t, bundle.ReviewTargets, 1)
	found := 0
	for _, fact := range bundle.ReviewTargets[0].Evidence {
		if fact.Ref == "operation:"+crop.ID || fact.Ref == "artifact:"+crop.ID+":assets/crop.png" {
			require.JSONEq(t, string(cropFacts), string(fact.ImageFacts))
			require.Empty(t, fact.TestOutcome)
			require.Empty(t, fact.AcceptanceIDs)
			found++
		}
	}
	require.Equal(t, 2, found)
	// A crop delivery is not an independently accepted source task.
	var source model.TeamTask
	require.NoError(t, f.s.DB.First(&source, "id = ?", f.grant.TaskID).Error)
	require.Equal(t, "handed_off", source.State)
	reviewer, err := f.s.IssueGrant(ctx, f.owner, f.grant.RunID, f.reviewer.ID, "client1")
	require.NoError(t, err)
	request, observed := imageOperationSyntheticEvidence(t, "inspect_image")
	inspection, err := f.s.AdmitToolOperation(ctx, f.owner, reviewer.GrantID, reviewer.Token, "client1", "review-inspection", "inspect_image", request)
	require.NoError(t, err)
	require.NoError(t, f.s.RecordToolResult(ctx, f.owner, inspection.ID, "client1", mustImageEvidenceJSON(t, observed), "completed"))
	var submitted model.TeamRoleSubmission
	require.NoError(t, f.s.DB.First(&submitted, "task_id = ?", source.ID).Error)
	decision := mustImageEvidenceJSON(t, TeamReviewDecision{SubmissionID: submitted.ID, ResultDigest: submitted.ResultDigest, Decision: "accept", EvidenceRefs: []string{"operation:" + inspection.ID}, Reason: "Successful decoding alone cannot prove these criteria"})
	reviewStep := teamCompletedJSONStep(t, f.s, f.owner, reviewer, "inspection-is-not-acceptance", decision)
	requireTeamContextError(t, f.s.AcceptRoleReview(ctx, f.owner, f.grant.RunID, f.reviewer.ID, reviewStep.ID, decision), "team_role_evidence_required")
}

func mustImageEvidenceJSON(t *testing.T, value any) []byte {
	t.Helper()
	raw, err := common.Marshal(value)
	require.NoError(t, err)
	return raw
}

func TestTeamImageOperationV1RejectsInvalidAdmission(t *testing.T) {
	for _, tc := range []struct{ name, tool, raw string }{
		{"escape", "inspect_image", `{"path":"../secret.png"}`},
		{"absolute", "inspect_image", `{"path":"/secret.png"}`},
		{"private", "inspect_image", `{"path":".git/file.png"}`},
		{"extra", "inspect_image", `{"path":"a.png","command":"shell"}`},
		{"null-sha", "inspect_image", `{"path":"a.png","expected_sha256":null}`},
		{"fractional", "crop_image", `{"path":"a.png","source_sha256":"` + TeamBytesDigest([]byte("a")) + `","output_path":"assets/a.png","rect":{"x":0.5,"y":0,"width":1,"height":1}}`},
		{"outside-write", "crop_image", `{"path":"a.png","source_sha256":"` + TeamBytesDigest([]byte("a")) + `","output_path":"assets-other/a.png","rect":{"x":0,"y":0,"width":1,"height":1}}`},
		{"missing-zero-coordinate", "crop_image", `{"path":"a.png","source_sha256":"` + TeamBytesDigest([]byte("a")) + `","output_path":"assets/a.png","rect":{"y":0,"width":1,"height":1}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newImageOperationEvidenceFixture(t)
			_, err := f.s.AdmitToolOperation(context.Background(), f.owner, f.grant.GrantID, f.grant.Token, "client1", "invalid", tc.tool, []byte(tc.raw))
			require.Error(t, err)
			var count int64
			require.NoError(t, f.s.DB.Model(&model.TeamToolOperation{}).Count(&count).Error)
			require.Zero(t, count)
		})
	}
}

func TestTeamImageOperationV1RejectsMismatchedFacts(t *testing.T) {
	for _, change := range []string{"source-path", "source-sha", "crop-path", "crop-sha", "crop-rect", "dimensions", "preview-source", "artifacts", "missing-alpha", "test-pass", "frozen-request"} {
		t.Run(change, func(t *testing.T) {
			f := newImageOperationEvidenceFixture(t)
			request, result := imageOperationSyntheticEvidence(t, "crop_image")
			op := f.admit(t, "crop_image", "crop", request)
			var fields map[string]any
			require.NoError(t, common.Unmarshal(mustImageEvidenceJSON(t, result), &fields))
			facts := fields["facts"].(map[string]any)
			source, output, preview := facts["source"].(map[string]any), facts["output"].(map[string]any), facts["preview"].(map[string]any)
			switch change {
			case "source-path":
				source["path"] = "other.png"
			case "source-sha":
				source["sha256"] = TeamBytesDigest([]byte("other"))
			case "crop-path":
				output["path"] = "assets/other.png"
			case "crop-sha":
				output["sha256"] = TeamBytesDigest([]byte("other"))
			case "crop-rect":
				output["rect"].(map[string]any)["x"] = 3
			case "dimensions":
				output["width"] = 5
			case "preview-source":
				preview["source_sha256"] = source["sha256"]
			case "artifacts":
				fields["artifacts"] = []any{map[string]any{"path": "outside.png", "digest": output["sha256"], "state": "completed"}}
			case "missing-alpha":
				delete(source, "alpha_min")
			case "test-pass":
				fields["test_outcome"], fields["acceptance_ids"] = "pass", []string{"accept1"}
			case "frozen-request":
				require.NoError(t, f.s.DB.Model(op).Update("request_json", `{"path":"changed.png"}`).Error)
			}
			err := f.s.RecordToolResult(context.Background(), f.owner, op.ID, "client1", mustImageEvidenceJSON(t, fields), "completed")
			requireTeamContextError(t, err, "team_image_operation_evidence_invalid")
			var stored model.TeamToolOperation
			require.NoError(t, f.s.DB.First(&stored, "id = ?", op.ID).Error)
			require.Equal(t, "admitted", stored.State)
			require.Empty(t, stored.ResultJSON)
		})
	}
}

func TestTeamImageOperationV1FailedUnknownAndOrdinaryCompatibility(t *testing.T) {
	f := newImageOperationEvidenceFixture(t)
	ctx := context.Background()
	request, result := imageOperationSyntheticEvidence(t, "crop_image")
	for _, state := range []string{"failed", "canceled", "unknown"} {
		op := f.admit(t, "crop_image", state, request)
		require.Error(t, f.s.RecordToolResult(ctx, f.owner, op.ID, "client1", mustImageEvidenceJSON(t, result), state))
		require.NoError(t, f.s.RecordToolResult(ctx, f.owner, op.ID, "client1", []byte(`{"error":"image_source_or_destination_conflict"}`), state))
	}
	op, err := f.s.AdmitToolOperation(ctx, f.owner, f.grant.GrantID, f.grant.Token, "client1", "ordinary", "exec", []byte(`{"cmd":"fixture"}`))
	require.NoError(t, err)
	require.Nil(t, op.RequestJSON)
	require.NoError(t, f.s.RecordToolResult(ctx, f.owner, op.ID, "client1", []byte(`{"exit_code":0,"test_outcome":"pass","acceptance_ids":["accept1"]}`), "completed"))
	legacyFact := TeamRoleEvidenceFact{TaskID: "task"}
	require.NotContains(t, string(mustImageEvidenceJSON(t, legacyFact)), "image_facts")
}

func TestTeamImageOperationV1ScopeRecoveryAndStoredEvidence(t *testing.T) {
	ctx := context.Background()
	f := newImageOperationEvidenceFixture(t)
	request, result := imageOperationSyntheticEvidence(t, "crop_image")
	op := f.admit(t, "crop_image", "recover-image", request)
	raw := mustImageEvidenceJSON(t, result)
	for _, owner := range []TeamOwner{{UserID: f.owner.UserID + 1, AnswerUserID: f.owner.AnswerUserID}, {UserID: f.owner.UserID, AnswerUserID: "other-answer"}} {
		require.Error(t, f.s.RecordToolResult(ctx, owner, op.ID, "client1", raw, "completed"))
	}
	require.Error(t, f.s.RecordToolResult(ctx, f.owner, op.ID, "other-client", raw, "completed"))
	require.NoError(t, f.s.RecordToolResult(ctx, f.owner, op.ID, "client1", []byte(`{"dispatch":"may_have_started"}`), "unknown"))
	var unknown model.TeamToolOperation
	require.NoError(t, f.s.DB.First(&unknown, "id = ?", op.ID).Error)
	require.Equal(t, "unknown", unknown.State)
	require.NoError(t, f.s.DB.Model(&model.TeamGrant{}).Where("id = ?", f.grant.GrantID).Update("state", "revoked").Error)
	// Explicit recovery supplies the actual terminal for the same admitted
	// operation; it neither grants a new operation nor re-executes the crop.
	require.NoError(t, f.s.RecordToolResult(ctx, f.owner, op.ID, "client1", raw, "completed"))
	require.NoError(t, f.s.RecordToolResult(ctx, f.owner, op.ID, "client1", raw, "completed"))
	_, err := f.s.AdmitToolOperation(ctx, f.owner, f.grant.GrantID, f.grant.Token, "client1", "new-crop", "crop_image", request)
	require.Error(t, err)
	var task model.TeamTask
	require.NoError(t, f.s.DB.First(&task, "id = ?", f.grant.TaskID).Error)
	_, err = teamRoleFacts(f.s.DB, task, *f.bundle)
	require.NoError(t, err)
	var changed map[string]any
	require.NoError(t, common.Unmarshal(raw, &changed))
	changed["facts"].(map[string]any)["output"].(map[string]any)["path"] = "assets/tampered.png"
	tampered := mustImageEvidenceJSON(t, changed)
	digest, err := TeamJSONDigest(tampered)
	require.NoError(t, err)
	require.NoError(t, f.s.DB.Model(op).Updates(map[string]any{"result_json": string(tampered), "result_digest": digest}).Error)
	_, err = teamRoleFacts(f.s.DB, task, *f.bundle)
	requireTeamContextError(t, err, "team_image_operation_evidence_invalid")
}
