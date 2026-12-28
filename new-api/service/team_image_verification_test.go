package service

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func verificationGolden(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile("../docs/team-image-verification-contract-20261001/" + name + ".json")
	require.NoError(t, err)
	return raw
}

func TestTeamImageVerificationSharedContract(t *testing.T) {
	binding := verificationGolden(t, "binding")
	result := verificationGolden(t, "result")
	_, err := validateTeamImageVerificationFacts(binding, result)
	require.NoError(t, err)
	_, err = parseTeamImageVerificationArgs(verificationGolden(t, "request"))
	require.NoError(t, err)
	for _, change := range []string{"expected", "actual", "coverage", "file-sha", "status", "missing-check", "blank-status", "extra-pass", "wrong-binding"} {
		t.Run(change, func(t *testing.T) {
			var root map[string]any
			require.NoError(t, common.Unmarshal(result, &root))
			facts := root["facts"].(map[string]any)
			checks := facts["checks"].([]any)
			files := facts["files"].([]any)
			switch change {
			case "expected":
				checks[0].(map[string]any)["expected"].(map[string]any)["width"] = 1
			case "actual":
				checks[0].(map[string]any)["actual"].(map[string]any)["width"] = 1
			case "coverage":
				facts["coverage_ids"] = []string{"visual-quality"}
			case "file-sha":
				files[0].(map[string]any)["observed"].(map[string]any)["sha256"] = strings.Repeat("a", 64)
			case "status":
				checks[0].(map[string]any)["status"] = "fail"
			case "missing-check":
				facts["checks"] = checks[:1]
			case "blank-status":
				f := files[0].(map[string]any)
				f["status"], f["reason_code"], f["observed"] = "", "", nil
				for _, c := range checks {
					v := c.(map[string]any)
					v["status"], v["reason_code"], v["actual"] = "", "", nil
				}
			case "extra-pass":
				root["test_outcome"] = "pass"
			case "wrong-binding":
				facts["binding_digest"] = strings.Repeat("b", 64)
			}
			_, err = validateTeamImageVerificationFacts(binding, mustImageEvidenceJSON(t, root))
			require.Error(t, err)
		})
	}
	for _, number := range []string{"1e999999999", "1e-999999999", "9007199254740992", "1.5"} {
		_, err := normalizeTeamVerificationJSON([]byte(`{"n":` + number + `}`))
		require.Error(t, err, number)
	}
	for _, number := range []string{"3.0", "3e0", "3"} {
		raw, err := normalizeTeamVerificationJSON([]byte(`{"n":` + number + `}`))
		require.NoError(t, err)
		require.JSONEq(t, `{"n":3}`, string(raw))
	}
	for _, p := range []string{"../x.png", "docs/CON.json", "docs/a. ", "docs/a\\b.png", ".aiopentool/spec.json"} {
		require.False(t, validTeamVerificationPath(p), p)
	}
}

type imageVerificationFixture struct {
	s              TeamRunService
	contexts       TeamContextService
	owner          TeamOwner
	source, review model.TeamTask
	grant          *dto.TeamExecutionGrant
	bundle         *TeamRoleBundle
	binding        TeamRoleInput
	request        []byte
	result         []byte
}

func newImageVerificationFixture(t *testing.T) imageVerificationFixture {
	return newImageVerificationFixtureWithSpec(t, true)
}

func newImageVerificationFixtureWithSpec(t *testing.T, includeSpec bool, duplicateSpec ...bool) imageVerificationFixture {
	duplicate := len(duplicateSpec) > 0 && duplicateSpec[0]
	return newImageVerificationFixtureConfigured(t, includeSpec, duplicate, false, false)
}

func newImageVerificationFixtureConfigured(t *testing.T, includeSpec, duplicate, typed, visual bool) imageVerificationFixture {
	t.Helper()
	ctx := context.Background()
	s, contexts, owner, e, receipt := teamRunFixture(t)
	var spec teamImageVerificationSpec
	require.NoError(t, common.Unmarshal(verificationGolden(t, "spec"), &spec))
	spec.AssetList[0].Path = "assets/crop.png"
	spec.Coverage[0].AcceptanceID = "accept1"
	spec.Checks[0].Expected = json.RawMessage(`{"width":4,"height":3}`)
	spec.Checks[2].Expected = json.RawMessage(`{"max_bytes":90}`)
	specRaw := mustImageEvidenceJSON(t, spec)
	e.FileContext = append(e.FileContext, dto.TeamContextFile{Path: "docs/image-checks.json", State: "loaded", Body: string(specRaw), Digest: TeamBytesDigest(specRaw)})
	if duplicate {
		e.FileContext = append(e.FileContext, dto.TeamContextFile{Path: "docs/identical-checks.json", State: "loaded", Body: string(specRaw), Digest: TeamBytesDigest(specRaw)})
	}
	e.ToolsCapabilities = json.RawMessage(`{"tools":["exec","apply_patch","crop_image","verify_image_assets"],"cancel":true}`)
	e.CapabilitiesDigest, _ = TeamJSONDigest(e.ToolsCapabilities)
	e.BaseContextReceiptID, e.BaseDigest, e.IdempotencyKey = receipt.SnapshotID, receipt.Digest, "verification-context"
	e.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: receipt.SnapshotID}
	receipt, err := contexts.Submit(ctx, owner, encodeTeamContext(t, e))
	require.NoError(t, err)
	run, _ := startTeamRun(t, s, owner, receipt)
	plan := simpleTeamPlan(receipt.SnapshotID)
	plan.Tasks[0].ActivityKind = "discovery"
	plan.Tasks[0].AllowedTools = []string{"crop_image"}
	plan.Tasks[0].WritePaths = []string{"assets"}
	plan.Tasks[0].AcceptanceIDs = []string{"accept1"}
	plan.Tasks[0].InputRefs = append(plan.Tasks[0].InputRefs, "file:docs/image-checks.json")
	plan.Tasks[0].InputBindings = []dto.TeamPlannedInputBinding{{Key: "asset_specification", Ref: "file:docs/image-checks.json"}}
	if duplicate {
		plan.Tasks[0].InputRefs = append(plan.Tasks[0].InputRefs, "file:docs/identical-checks.json")
		plan.Tasks[0].InputBindings = append(plan.Tasks[0].InputBindings, dto.TeamPlannedInputBinding{Key: "visual_specification", Ref: "file:docs/identical-checks.json"})
	}
	if !includeSpec {
		plan.Tasks[0].InputBindings = nil
	}
	if typed {
		plan.Tasks[0].AcceptanceCriteria = []string{"Declared dimensions, MIME, bytes and alpha checks all pass"}
		plan.Tasks[0].ImageAcceptanceRules = []dto.TeamImageAcceptanceRule{{AcceptanceID: "accept1", Kind: "machine_image_v1", SpecRef: "file:docs/image-checks.json", SpecSHA256: TeamBytesDigest(specRaw), CheckIDs: append([]string(nil), spec.Coverage[0].CheckIDs...)}}
	}
	if visual {
		plan.Tasks[0].AcceptanceIDs = append(plan.Tasks[0].AcceptanceIDs, "visual-quality")
		plan.Tasks[0].AcceptanceCriteria = append(plan.Tasks[0].AcceptanceCriteria, "An independent visual review confirms the intended composition")
	}
	plan.Tasks[1].ActivityKind = "discovery"
	plan.Tasks[1].AcceptanceIDs = []string{"review-own"}
	plan.Tasks[1].AllowedTools = []string{teamImageVerificationTool}
	plan.Tasks[1].InputBindings = []dto.TeamPlannedInputBinding{{Key: "candidate_assets", Ref: "task:code"}}
	plan.Tasks = append(plan.Tasks, dto.TeamPlannedTask{TaskKey: "report", RoleKey: model.TeamRoleAssistant, ActivityKind: "discovery", Goal: "Read the independent test observations without inventing acceptance", InputRefs: []string{"task:test"}, InputBindings: []dto.TeamPlannedInputBinding{{Key: "project_state", Ref: "task:test"}}, Dependencies: []string{"test"}, AcceptanceCriteria: []string{"Preserve observed and remaining checks"}, MaxModelSteps: 1})
	candidate, err := s.ProposePlan(ctx, owner, run.RunID, run.Version, plan)
	require.NoError(t, err)
	commitTeamRoleCandidate(t, s, contexts, owner, candidate)
	var source, review model.TeamTask
	require.NoError(t, s.DB.Where("run_id = ? AND task_key = ?", run.RunID, "code").First(&source).Error)
	require.NoError(t, s.DB.Where("run_id = ? AND task_key = ?", run.RunID, "test").First(&review).Error)
	bundle, err := s.PrepareRoleBundleFromPlan(ctx, owner, run.RunID, source.ID, "verify-fixture-source", time.Now().Unix()+600)
	require.NoError(t, err)
	grant, err := s.IssueGrant(ctx, owner, run.RunID, source.ID, "client1")
	require.NoError(t, err)
	request, crop := imageOperationSyntheticEvidence(t, "crop_image")
	operation, err := s.AdmitToolOperation(ctx, owner, grant.GrantID, grant.Token, "client1", "verification-source-crop", "crop_image", request)
	require.NoError(t, err)
	require.NoError(t, s.RecordToolResult(ctx, owner, operation.ID, "client1", mustImageEvidenceJSON(t, crop), "completed"))
	require.NoError(t, s.DB.First(operation, "id = ?", operation.ID).Error)
	roleResult := dto.TeamRoleResult{SchemaVersion: 1, TaskID: source.ID, RoleKey: source.RoleKey, ContractVersion: bundle.Contract.ContractVersion, InputSnapshotID: bundle.InputSnapshotID, ActivityKind: bundle.ActivityKind, Outcome: "delivered", Summary: "Synthetic crop for machine verification; visual acceptance is separate", NextRecipient: model.TeamRoleRegressionTesting, Deliverables: []dto.TeamRoleDeliverable{{ArtifactRef: "artifact:" + operation.ID + ":assets/crop.png", Digest: TeamBytesDigest([]byte("fixture crop")), Status: "draft", AcceptanceIDs: []string{"accept1"}}}, Evidence: []dto.TeamRoleEvidence{{Source: "tool_journal", Version: operation.ResultDigest, ActualResultRef: "operation:" + operation.ID}}}
	raw := mustImageEvidenceJSON(t, roleResult)
	step := teamCompletedJSONStep(t, s, owner, grant, "verification-source-report", raw)
	candidate, err = s.SubmitRoleResult(ctx, owner, run.RunID, TeamRoleSubmitRequest{GrantID: grant.GrantID, GrantToken: grant.Token, ClientInstanceID: "client1", ModelStepID: step.ID, Result: raw})
	require.NoError(t, err)
	commitTeamRoleCandidate(t, s, contexts, owner, candidate)
	bundle, err = s.PrepareRoleBundleFromPlan(ctx, owner, run.RunID, review.ID, "verify-fixture-review", time.Now().Unix()+600)
	if !includeSpec {
		requireTeamContextError(t, err, "team_image_verification_not_ready")
		return imageVerificationFixture{s: s, contexts: contexts, owner: owner, source: source, review: review}
	}
	require.NoError(t, err)
	var bound TeamRoleInput
	for _, input := range bundle.Inputs {
		if strings.HasPrefix(input.Key, "image_verification_") {
			bound = input
		}
	}
	require.NotEmpty(t, bound.Body)
	b, _, err := parseTeamImageVerificationBinding([]byte(bound.Body))
	require.NoError(t, err)
	args := mustImageEvidenceJSON(t, teamImageVerificationArgs{SpecPath: b.Spec.Path, SpecSHA256: b.Spec.SHA256, SubmissionID: b.Target.SubmissionID})
	var result map[string]any
	require.NoError(t, common.Unmarshal(verificationGolden(t, "result"), &result))
	facts := result["facts"].(map[string]any)
	facts["binding_digest"], facts["spec_sha256"], facts["submission_id"], facts["coverage_ids"] = bound.Digest, b.Spec.SHA256, b.Target.SubmissionID, b.CoverageIDs
	facts["spec_path"] = b.Spec.Path
	file := facts["files"].([]any)[0].(map[string]any)
	file["path"] = "assets/crop.png"
	observed := file["observed"].(map[string]any)
	observed["path"], observed["sha256"], observed["width"], observed["height"], observed["size_bytes"], observed["alpha_min"] = "assets/crop.png", b.Artifacts[0].SHA256, 4, 3, 90, 0
	for i, check := range facts["checks"].([]any) {
		m := check.(map[string]any)
		m["expected"] = json.RawMessage(spec.Checks[i].Expected)
		m["actual"] = json.RawMessage(spec.Checks[i].Expected)
	}
	grant, err = s.IssueGrant(ctx, owner, run.RunID, review.ID, "client1")
	require.NoError(t, err)
	return imageVerificationFixture{s, contexts, owner, source, review, grant, bundle, bound, args, mustImageEvidenceJSON(t, result)}
}

func TestTeamImageVerificationIdenticalSpecBytesKeepDistinctStableKeys(t *testing.T) {
	f := newImageVerificationFixtureWithSpec(t, true, true)
	inputs := map[string]TeamRoleInput{}
	for _, input := range f.bundle.Inputs {
		if strings.HasPrefix(input.Key, "image_verification_") {
			require.NotContains(t, inputs, input.Key)
			inputs[input.Key] = input
		}
	}
	require.Len(t, inputs, 2)
	paths := map[string]bool{}
	shas := map[string]bool{}
	for _, input := range inputs {
		b, _, err := parseTeamImageVerificationBinding([]byte(input.Body))
		require.NoError(t, err)
		paths[b.Spec.Path] = true
		shas[b.Spec.SHA256] = true
		req := mustImageEvidenceJSON(t, teamImageVerificationArgs{SpecPath: b.Spec.Path, SpecSHA256: b.Spec.SHA256, SubmissionID: b.Target.SubmissionID})
		selected, err := selectTeamImageVerificationBinding(*f.bundle, req)
		require.NoError(t, err)
		require.Equal(t, input.Key, selected.Key)
	}
	require.Len(t, paths, 2)
	require.Len(t, shas, 1)
	var run model.TeamRun
	require.NoError(t, f.s.DB.First(&run, "id = ?", f.review.RunID).Error)
	var plan dto.TeamPlannedTask
	require.NoError(t, common.Unmarshal([]byte(f.review.Specification), &plan))
	repeat, err := f.s.prepareImageVerificationInputs(context.Background(), f.owner, run, f.review, plan, f.bundle.ReviewTargets)
	require.NoError(t, err)
	require.Len(t, repeat, 2)
	for _, input := range repeat {
		require.Equal(t, inputs[input.Key], input)
	}
}

func TestTeamImageVerificationMissingSpecStaysAssistantOwned(t *testing.T) {
	f := newImageVerificationFixtureWithSpec(t, false)
	var gap model.TeamGap
	require.NoError(t, f.s.DB.Where("task_id = ? AND gap_key = ?", f.review.ID, "image_verification_spec").First(&gap).Error)
	require.Equal(t, model.TeamRoleAssistant, gap.CoordinatorRole)
	require.Equal(t, model.TeamRoleAssistant, gap.ResolutionOwner)
	require.NotEmpty(t, gap.NextAction)
	require.NotEmpty(t, gap.ResumeCondition)
	_, err := f.s.IssueGrant(context.Background(), f.owner, f.review.RunID, f.review.ID, "client1")
	requireTeamContextError(t, err, "team_role_inputs_missing")
}

func TestTeamImageVerificationRealBundleAdmissionAndFacts(t *testing.T) {
	f := newImageVerificationFixture(t)
	ctx := context.Background()
	operation, err := f.s.AdmitToolOperation(ctx, f.owner, f.grant.GrantID, f.grant.Token, "client1", "verify-assets", teamImageVerificationTool, f.request)
	require.NoError(t, err)
	require.NotNil(t, operation.RequestJSON)
	for _, change := range []string{"submission", "spec-sha", "extra-expectation"} {
		var req map[string]any
		require.NoError(t, common.Unmarshal(f.request, &req))
		switch change {
		case "submission":
			req["submission_id"] = "foreign"
		case "spec-sha":
			req["spec_sha256"] = strings.Repeat("a", 64)
		case "extra-expectation":
			req["expected"] = "pass"
		}
		_, err = f.s.AdmitToolOperation(ctx, f.owner, f.grant.GrantID, f.grant.Token, "client1", "bad-"+change, teamImageVerificationTool, mustImageEvidenceJSON(t, req))
		require.Error(t, err)
	}
	foreign := f.owner
	foreign.AnswerUserID = "foreign"
	require.Error(t, f.s.RecordToolResult(ctx, foreign, operation.ID, "client1", f.result, "completed"))
	require.Error(t, f.s.RecordToolResult(ctx, f.owner, operation.ID, "other-client", f.result, "completed"))
	require.NoError(t, f.s.RecordToolResult(ctx, f.owner, operation.ID, "client1", f.result, "completed"))
	require.NoError(t, f.s.RecordToolResult(ctx, f.owner, operation.ID, "client1", f.result, "completed"))
	facts, err := teamRoleFacts(f.s.DB, f.review, *f.bundle)
	require.NoError(t, err)
	require.Len(t, facts, 1)
	require.NotEmpty(t, facts[0].ImageVerification)
	require.Empty(t, facts[0].TestOutcome)
	require.Empty(t, facts[0].AcceptanceIDs)
	var submission model.TeamRoleSubmission
	require.NoError(t, f.s.DB.Where("task_id = ?", f.source.ID).First(&submission).Error)
	decision := mustImageEvidenceJSON(t, TeamReviewDecision{SubmissionID: submission.ID, Decision: "accept", EvidenceRefs: []string{"operation:" + operation.ID}, Reason: "All four machine checks passed; this is not typed semantic authority"})
	step := teamCompletedJSONStep(t, f.s, f.owner, f.grant, "untyped-review", decision)
	err = f.s.AcceptRoleReview(ctx, f.owner, f.review.RunID, f.review.ID, step.ID, decision)
	requireTeamContextError(t, err, "team_role_evidence_required")
	require.NoError(t, f.s.DB.First(operation, "id = ?", operation.ID).Error)
	report := dto.TeamRoleResult{SchemaVersion: 1, TaskID: f.review.ID, RoleKey: f.review.RoleKey, ContractVersion: f.bundle.Contract.ContractVersion, InputSnapshotID: f.bundle.InputSnapshotID, ActivityKind: f.bundle.ActivityKind, Outcome: "delivered", Summary: "Machine observations only; generic semantic acceptance remains pending", NextRecipient: model.TeamRoleAssistant, Evidence: []dto.TeamRoleEvidence{{Source: "tool_journal", Version: operation.ResultDigest, ActualResultRef: "operation:" + operation.ID}}}
	reportRaw := mustImageEvidenceJSON(t, report)
	reportStep := teamCompletedJSONStep(t, f.s, f.owner, f.grant, "verification-observation-report", reportRaw)
	candidate, err := f.s.SubmitRoleResult(ctx, f.owner, f.review.RunID, TeamRoleSubmitRequest{GrantID: f.grant.GrantID, GrantToken: f.grant.Token, ClientInstanceID: "client1", ModelStepID: reportStep.ID, Result: reportRaw})
	require.NoError(t, err)
	commitTeamRoleCandidate(t, f.s, f.contexts, f.owner, candidate)
	var downstream model.TeamTask
	require.NoError(t, f.s.DB.Where("run_id = ? AND task_key = ?", f.review.RunID, "report").First(&downstream).Error)
	next, err := f.s.PrepareRoleBundleFromPlan(ctx, f.owner, f.review.RunID, downstream.ID, "verification-report-review", time.Now().Unix()+600)
	require.NoError(t, err)
	original, observations := 0, 0
	for _, input := range next.Inputs {
		if input.Key == "project_state" {
			require.Equal(t, string(reportRaw), input.Body)
			original++
		}
		if input.Key == "image_verification_evidence_test" {
			require.Contains(t, input.Body, `"schema":"team-image-verification-evidence/v1"`)
			require.Contains(t, input.Body, operation.ResultDigest)
			require.NotContains(t, input.Body, "test_outcome")
			observations++
		}
	}
	require.Equal(t, 1, original)
	require.Equal(t, 1, observations)
	require.NoError(t, validateTeamRoleTools(json.RawMessage(`[{"type":"function","name":"team_verify_image_assets"}]`), []string{teamImageVerificationTool}, ""))
	require.Error(t, validateTeamRoleTools(json.RawMessage(`[{"type":"function","name":"team_verify_image_assets"}]`), []string{"read_file"}, ""))
}

func TestTeamImageVerificationFailedBlockedAndInconclusive(t *testing.T) {
	binding := verificationGolden(t, "binding")
	original := verificationGolden(t, "result")
	for _, reason := range []string{"spec_missing", "spec_changed", "asset_missing", "asset_changed", "access_denied", "budget_exceeded", "unsupported_format", "decode_failed", "source_changed", "not_checked"} {
		t.Run(reason, func(t *testing.T) {
			var result map[string]any
			require.NoError(t, common.Unmarshal(original, &result))
			facts := result["facts"].(map[string]any)
			status := teamVerificationReasonStatus(reason)
			facts["status"] = status
			file := facts["files"].([]any)[0].(map[string]any)
			file["status"], file["reason_code"], file["observed"] = status, reason, nil
			for _, raw := range facts["checks"].([]any) {
				check := raw.(map[string]any)
				check["status"], check["reason_code"], check["actual"] = status, reason, nil
			}
			_, err := validateTeamImageVerificationFacts(binding, mustImageEvidenceJSON(t, result))
			require.NoError(t, err)
			facts["status"] = "pass"
			_, err = validateTeamImageVerificationFacts(binding, mustImageEvidenceJSON(t, result))
			require.Error(t, err)
		})
	}
	var result map[string]any
	require.NoError(t, common.Unmarshal(original, &result))
	facts := result["facts"].(map[string]any)
	file := facts["files"].([]any)[0].(map[string]any)
	file["observed"].(map[string]any)["width"] = 4
	check := facts["checks"].([]any)[0].(map[string]any)
	check["actual"].(map[string]any)["width"] = 4
	check["status"], check["reason_code"], facts["status"] = "fail", "rule_mismatch", "fail"
	_, err := validateTeamImageVerificationFacts(binding, mustImageEvidenceJSON(t, result))
	require.NoError(t, err)
}

func TestTeamImageVerificationRejectsPersistentProvenanceDamage(t *testing.T) {
	for _, change := range []string{"request", "grant-epoch", "source-spec", "submission"} {
		t.Run(change, func(t *testing.T) {
			f := newImageVerificationFixture(t)
			ctx := context.Background()
			op, err := f.s.AdmitToolOperation(ctx, f.owner, f.grant.GrantID, f.grant.Token, "client1", "verify-damaged", teamImageVerificationTool, f.request)
			require.NoError(t, err)
			switch change {
			case "request":
				require.NoError(t, f.s.DB.Model(op).Update("request_json", `{"spec_path":"different.json"}`).Error)
			case "grant-epoch":
				require.NoError(t, f.s.DB.Model(&model.TeamGrant{}).Where("id = ?", op.GrantID).Update("worker_epoch", 99).Error)
			case "source-spec":
				require.NoError(t, f.s.DB.Model(&model.TeamRoleBundleRecord{}).Where("task_id = ?", f.source.ID).Update("content", `{}`).Error)
			case "submission":
				require.NoError(t, f.s.DB.Model(&model.TeamRoleSubmission{}).Where("task_id = ?", f.source.ID).Update("result_json", `{}`).Error)
			}
			require.Error(t, f.s.RecordToolResult(ctx, f.owner, op.ID, "client1", f.result, "completed"))
			var saved model.TeamToolOperation
			require.NoError(t, f.s.DB.First(&saved, "id = ?", op.ID).Error)
			require.Equal(t, "admitted", saved.State)
			require.Empty(t, saved.ResultJSON)
		})
	}
}

func TestTeamImageVerificationUnknownAndWindowsPreReadyFailure(t *testing.T) {
	f := newImageVerificationFixture(t)
	ctx := context.Background()
	op, err := f.s.AdmitToolOperation(ctx, f.owner, f.grant.GrantID, f.grant.Token, "client1", "verify-unknown", teamImageVerificationTool, f.request)
	require.NoError(t, err)
	require.NoError(t, f.s.RecordToolResult(ctx, f.owner, op.ID, "client1", []byte(`{"dispatch":"may_have_started"}`), "unknown"))
	_, err = teamRoleFacts(f.s.DB, f.review, *f.bundle)
	requireTeamContextError(t, err, "team_operations_pending")
	require.Error(t, f.s.RecordToolResult(ctx, f.owner, op.ID, "client1", f.result, "unknown"))
	require.NoError(t, f.s.DB.Model(&model.TeamGrant{}).Where("id = ?", f.grant.GrantID).Update("state", "revoked").Error)
	require.NoError(t, f.s.RecordToolResult(ctx, f.owner, op.ID, "client1", f.result, "completed"))
	_, err = f.s.AdmitToolOperation(ctx, f.owner, f.grant.GrantID, f.grant.Token, "client1", "new-after-revocation", teamImageVerificationTool, f.request)
	requireTeamContextError(t, err, "team_grant_denied")
	request, _ := imageOperationSyntheticEvidence(t, "inspect_image")
	frozen := model.TeamDocument(request)
	digest, err := TeamJSONDigest(request)
	require.NoError(t, err)
	_, err = validateTeamImageOperationResult(model.TeamToolOperation{ToolName: "inspect_image", RequestJSON: &frozen, RequestDigest: digest}, []byte(`{"success":false,"contentItems":[{"type":"inputText","text":"{\"error_code\":\"team_image_source_changed\",\"state\":\"failed\",\"may_have_written\":false}"}]}`), "failed")
	require.NoError(t, err)
}
