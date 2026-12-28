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

// Reuse the shared measured PNG contract; authority is a distinct self policy,
// never a fabricated review target/submission.
func imageSelfMeasurementFixture(t *testing.T) (*teamImageSelfBinding, *teamImageSelfPolicy, *teamImageVerificationSpec, string, []byte) {
	t.Helper()
	old, spec, err := parseTeamImageVerificationBinding(verificationGolden(t, "binding"))
	require.NoError(t, err)
	policy := &teamImageSelfPolicy{Schema: "team-image-self-policy/v1", Authority: "delegated_plan", Mode: "self", RunID: old.RunID, TaskID: old.TaskID, PlanVersion: old.PlanVersion, WorkspaceEpoch: old.WorkspaceEpoch, InputSnapshotID: old.InputSnapshotID, SpecOrigin: old.SpecOrigin, Spec: old.Spec, CoverageIDs: old.CoverageIDs}
	for _, c := range spec.Coverage {
		policy.MachineRules = append(policy.MachineRules, dto.TeamImageAcceptanceRule{AcceptanceID: c.AcceptanceID, Kind: c.Kind, SpecRef: policy.SpecOrigin.InputRef, SpecSHA256: policy.Spec.SHA256, CheckIDs: c.CheckIDs})
	}
	policyRaw := mustImageEvidenceJSON(t, policy)
	_, _, err = parseTeamImageSelfPolicy(policyRaw)
	require.NoError(t, err)
	producer := teamImageSelfProducer{Kind: "crop_operation", TaskID: policy.TaskID, OperationID: strings.Repeat("9", 32), GrantID: strings.Repeat("7", 32), ResultDigest: strings.Repeat("c", 64)}
	binding := &teamImageSelfBinding{Schema: "team-image-self-binding/v1", Mode: "self", OperationID: strings.Repeat("8", 32), OperationKey: strings.Repeat("8", 64), ProjectID: strings.Repeat("a", 32), RunID: policy.RunID, TaskID: policy.TaskID, GrantID: producer.GrantID, ClientInstanceID: "client1", WorkspaceID: "workspace1", WorkspaceEpoch: policy.WorkspaceEpoch, PlanVersion: policy.PlanVersion, WorkerEpoch: 1, InputSnapshotID: policy.InputSnapshotID, BundleDigest: strings.Repeat("d", 64), PolicyDigest: TeamBytesDigest(policyRaw), SpecSHA256: policy.Spec.SHA256}
	for _, artifact := range old.Artifacts {
		binding.Artifacts = append(binding.Artifacts, teamImageSelfArtifact{AssetID: artifact.AssetID, Path: artifact.Path, SHA256: artifact.SHA256, EvidenceRef: "operation:" + producer.OperationID, Producer: producer})
	}
	bindingRaw := mustImageEvidenceJSON(t, binding)
	_, err = parseTeamImageSelfBinding(bindingRaw)
	require.NoError(t, err)
	var original struct {
		Facts teamImageVerificationFacts `json:"facts"`
	}
	require.NoError(t, common.Unmarshal(verificationGolden(t, "result"), &original))
	facts := teamImageSelfFacts{Schema: "team-image-self-verification/v1", OperationID: binding.OperationID, BindingDigest: TeamBytesDigest(bindingRaw), PolicyDigest: binding.PolicyDigest, SpecPath: policy.Spec.Path, SpecSHA256: policy.Spec.SHA256, CoverageIDs: policy.CoverageIDs, Files: original.Facts.Files, Checks: original.Facts.Checks, Status: original.Facts.Status}
	return binding, policy, spec, facts.BindingDigest, mustImageEvidenceJSON(t, map[string]any{"success": true, "facts": facts})
}

func TestTeamImageSelfMeasurementsPreserveCompleteGoldenContract(t *testing.T) {
	binding, policy, spec, digest, raw := imageSelfMeasurementFixture(t)
	factsRaw, err := validateTeamImageSelfFacts(binding, policy, spec, digest, raw)
	require.NoError(t, err)
	var facts teamImageSelfFacts
	require.NoError(t, common.Unmarshal(factsRaw, &facts))
	require.Equal(t, "pass", facts.Status)
	require.Equal(t, policy.CoverageIDs, facts.CoverageIDs)
	require.Len(t, facts.Files, len(spec.AssetList))
	require.Len(t, facts.Checks, len(spec.Checks))
	require.NotContains(t, string(factsRaw), "submission_id")
	for _, change := range []string{"operation", "binding", "policy", "schema", "spec", "coverage", "missing-file", "missing-check", "expected", "actual", "file-sha", "aggregate", "extra-pass", "extra-artifact", "submission", "duplicate-key", "invalid-utf8", "over-budget"} {
		t.Run(change, func(t *testing.T) {
			var result map[string]any
			require.NoError(t, common.Unmarshal(raw, &result))
			f := result["facts"].(map[string]any)
			switch change {
			case "operation":
				f["operation_id"] = strings.Repeat("a", 32)
			case "binding", "policy":
				f[change+"_digest"] = strings.Repeat("b", 64)
			case "schema":
				f["schema"] = "team-image-verification/v1"
			case "spec":
				f["spec_sha256"] = strings.Repeat("b", 64)
			case "coverage":
				f["coverage_ids"] = []string{"visual-quality"}
			case "missing-file":
				f["files"] = []any{}
			case "missing-check":
				f["checks"] = f["checks"].([]any)[:1]
			case "expected", "actual":
				f["checks"].([]any)[0].(map[string]any)[change] = map[string]any{"width": 1, "height": 2}
			case "file-sha":
				f["files"].([]any)[0].(map[string]any)["observed"].(map[string]any)["sha256"] = strings.Repeat("e", 64)
			case "aggregate":
				f["status"] = "fail"
			case "extra-pass":
				result["test_outcome"] = "pass"
			case "extra-artifact":
				result["artifacts"] = []any{}
			case "submission":
				f["submission_id"] = strings.Repeat("f", 32)
			}
			changed := mustImageEvidenceJSON(t, result)
			switch change {
			case "duplicate-key":
				changed = []byte(strings.Replace(string(changed), `"success":true`, `"success":false,"success":true`, 1))
			case "invalid-utf8":
				changed = []byte(strings.Replace(string(changed), "pass", string([]byte{0xff}), 1))
			case "over-budget":
				changed = append(changed, []byte(strings.Repeat(" ", teamImageVerificationResultLimit))...)
			}
			_, err := validateTeamImageSelfFacts(binding, policy, spec, digest, changed)
			require.Error(t, err)
		})
	}
}

func TestTeamImageSelfMeasurementsDistinguishFailedBlockedAndInconclusive(t *testing.T) {
	for _, reason := range []string{"rule_mismatch", "asset_missing", "asset_changed", "spec_changed", "decode_failed", "budget_exceeded"} {
		t.Run(reason, func(t *testing.T) {
			binding, policy, spec, digest, raw := imageSelfMeasurementFixture(t)
			var result map[string]any
			require.NoError(t, common.Unmarshal(raw, &result))
			facts := result["facts"].(map[string]any)
			file := facts["files"].([]any)[0].(map[string]any)
			checks := facts["checks"].([]any)
			status := teamVerificationReasonStatus(reason)
			facts["status"] = status
			if reason == "rule_mismatch" {
				file["observed"].(map[string]any)["width"] = 4
				check := checks[0].(map[string]any)
				check["actual"].(map[string]any)["width"] = 4
				check["status"], check["reason_code"] = status, reason
			} else {
				file["status"], file["reason_code"] = status, reason
				if reason == "asset_changed" {
					file["observed"].(map[string]any)["sha256"] = strings.Repeat("f", 64)
				} else {
					file["observed"] = nil
				}
				for _, item := range checks {
					check := item.(map[string]any)
					check["actual"], check["status"], check["reason_code"] = nil, status, reason
				}
			}
			validated, err := validateTeamImageSelfFacts(binding, policy, spec, digest, mustImageEvidenceJSON(t, result))
			require.NoError(t, err)
			var f teamImageSelfFacts
			require.NoError(t, common.Unmarshal(validated, &f))
			require.Equal(t, status, f.Status)
		})
	}
}

func TestTeamImageSelfMeasurementsRequireOriginalPolicyAndAssetOrder(t *testing.T) {
	for _, change := range []string{"task", "epoch", "snapshot", "version", "asset", "path"} {
		t.Run(change, func(t *testing.T) {
			binding, policy, spec, digest, raw := imageSelfMeasurementFixture(t)
			switch change {
			case "task":
				binding.TaskID = strings.Repeat("f", 32)
			case "epoch":
				binding.WorkspaceEpoch = "other-epoch"
			case "snapshot":
				binding.InputSnapshotID = strings.Repeat("f", 32)
			case "version":
				binding.PlanVersion++
			case "asset":
				binding.Artifacts[0].AssetID = "other-asset"
			case "path":
				binding.Artifacts[0].Path = "assets/other.png"
			}
			_, err := validateTeamImageSelfFacts(binding, policy, spec, digest, raw)
			require.Error(t, err)
		})
	}
}

type teamImageSelfResultFixture struct {
	s               TeamRunService
	contexts        TeamContextService
	owner           TeamOwner
	run             model.TeamRun
	task            model.TeamTask
	bundle          *TeamRoleBundle
	grant           *dto.TeamExecutionGrant
	op, sourceCrop  *model.TeamToolOperation
	policy          *teamImageSelfPolicy
	binding         *teamImageSelfBinding
	request, result []byte
}

// The fixture uses accepted-plan/context ACK and real tool admission/result
// service calls. Crop bytes are synthetic contract facts, not a native decoder.
func prepareTeamImageSelfResultFixture(t *testing.T, configure ...func(*dto.TeamPlan)) teamImageSelfResultFixture {
	t.Helper()
	ctx := context.Background()
	s, contexts, owner, envelope, receipt := teamRunFixture(t)
	var spec teamImageVerificationSpec
	require.NoError(t, common.Unmarshal(verificationGolden(t, "spec"), &spec))
	spec.AssetList[0].Path = "assets/crop.png"
	spec.Coverage[0].AcceptanceID = "accept1"
	spec.Checks[0].Expected = json.RawMessage(`{"width":4,"height":3}`)
	spec.Checks[2].Expected = json.RawMessage(`{"max_bytes":90}`)
	specRaw := mustImageEvidenceJSON(t, spec)
	envelope.FileContext = append(envelope.FileContext, dto.TeamContextFile{Path: "docs/image-checks.json", State: "loaded", Body: string(specRaw), Digest: TeamBytesDigest(specRaw)})
	envelope.ToolsCapabilities = json.RawMessage(`{"tools":["exec","apply_patch","crop_image","verify_image_assets"],"cancel":true,"image_self_verification":{"schema":"team-image-self-verification/v1","admission":"team-image-self-admission/v1","read_only":true,"max_spec_bytes":65536,"max_result_bytes":262144}}`)
	envelope.CapabilitiesDigest, _ = TeamJSONDigest(envelope.ToolsCapabilities)
	envelope.BaseContextReceiptID, envelope.BaseDigest, envelope.IdempotencyKey = receipt.SnapshotID, receipt.Digest, "self-verification-context"
	envelope.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: receipt.SnapshotID}
	receipt, err := contexts.Submit(ctx, owner, encodeTeamContext(t, envelope))
	require.NoError(t, err)
	accepted, _ := startTeamRun(t, s, owner, receipt)
	plan := simpleTeamPlan(receipt.SnapshotID)
	plan.Tasks[0].ActivityKind = "discovery"
	plan.Tasks[0].AllowedTools = []string{"crop_image", teamImageVerificationTool}
	plan.Tasks[0].WritePaths = []string{"assets"}
	plan.Tasks[0].AcceptanceIDs = []string{"accept1", "visual-quality"}
	plan.Tasks[0].AcceptanceCriteria = []string{"Declared image dimensions, MIME, bytes and alpha are self checked", "Independent visual review remains required"}
	plan.Tasks[0].InputRefs = append(plan.Tasks[0].InputRefs, "file:docs/image-checks.json")
	plan.Tasks[0].InputBindings = []dto.TeamPlannedInputBinding{{Key: "asset_specification", Ref: "file:docs/image-checks.json"}}
	plan.Tasks[0].ImageAcceptanceRules = []dto.TeamImageAcceptanceRule{{AcceptanceID: "accept1", Kind: "machine_image_v1", SpecRef: "file:docs/image-checks.json", SpecSHA256: TeamBytesDigest(specRaw), CheckIDs: append([]string(nil), spec.Coverage[0].CheckIDs...)}}
	for _, configurePlan := range configure {
		configurePlan(&plan)
	}
	candidate, err := s.ProposePlan(ctx, owner, accepted.RunID, accepted.Version, plan)
	require.NoError(t, err)
	commitTeamRoleCandidate(t, s, contexts, owner, candidate)
	f := teamImageSelfResultFixture{s: s, contexts: contexts, owner: owner}
	require.NoError(t, s.DB.Where("run_id = ? AND task_key = ?", accepted.RunID, "code").First(&f.task).Error)
	f.bundle, err = s.PrepareRoleBundleFromPlan(ctx, owner, accepted.RunID, f.task.ID, "self-fixture-source", time.Now().Unix()+600)
	require.NoError(t, err)
	var input TeamRoleInput
	for _, value := range f.bundle.Inputs {
		if strings.HasPrefix(value.Key, "image_self_policy_") {
			require.Empty(t, input.Key)
			input = value
		}
	}
	require.NotEmpty(t, input.Body, "policy is frozen before any image operation exists")
	f.policy, _, err = parseTeamImageSelfPolicy([]byte(input.Body))
	require.NoError(t, err)
	f.request = mustImageEvidenceJSON(t, teamImageSelfArgs{Mode: "self", SpecPath: f.policy.Spec.Path, SpecSHA256: f.policy.Spec.SHA256, PolicyDigest: input.Digest})
	f.grant, err = s.IssueGrant(ctx, owner, accepted.RunID, f.task.ID, "client1")
	require.NoError(t, err)
	cropRequest, cropResult := imageOperationSyntheticEvidence(t, "crop_image")
	f.sourceCrop, err = s.AdmitToolOperation(ctx, owner, f.grant.GrantID, f.grant.Token, "client1", "self-source-crop", "crop_image", cropRequest)
	require.NoError(t, err)
	require.NoError(t, s.RecordToolResult(ctx, owner, f.sourceCrop.ID, "client1", mustImageEvidenceJSON(t, cropResult), "completed"))
	require.NoError(t, s.DB.First(f.sourceCrop, "id = ?", f.sourceCrop.ID).Error)
	require.NoError(t, s.DB.First(&f.run, "id = ?", accepted.RunID).Error)
	require.NoError(t, s.DB.First(&f.task, "id = ?", f.task.ID).Error)
	return f
}

func newTeamImageSelfResultFixture(t *testing.T, configure ...func(*dto.TeamPlan)) teamImageSelfResultFixture {
	t.Helper()
	f := prepareTeamImageSelfResultFixture(t, configure...)
	var err error
	f.op, err = f.s.AdmitToolOperation(context.Background(), f.owner, f.grant.GrantID, f.grant.Token, "client1", TeamBytesDigest([]byte("self-measurement")), teamImageVerificationTool, f.request)
	require.NoError(t, err)
	require.NotNil(t, f.op.VerificationBindingJSON)
	f.binding, err = parseTeamImageSelfBinding([]byte(*f.op.VerificationBindingJSON))
	require.NoError(t, err)
	var original struct {
		Facts teamImageVerificationFacts `json:"facts"`
	}
	require.NoError(t, common.Unmarshal(verificationGolden(t, "result"), &original))
	original.Facts.Files[0].Path = "assets/crop.png"
	var observed teamImageOperationFile
	require.NoError(t, common.Unmarshal(original.Facts.Files[0].Observed, &observed))
	observed.Path, observed.SHA256, observed.Width, observed.Height, observed.SizeBytes, observed.AlphaMin = "assets/crop.png", f.binding.Artifacts[0].SHA256, 4, 3, 90, 0
	original.Facts.Files[0].Observed = mustImageEvidenceJSON(t, observed)
	spec, err := parseTeamImageVerificationSpec([]byte(f.policy.Spec.Body))
	require.NoError(t, err)
	for i := range original.Facts.Checks {
		original.Facts.Checks[i].Expected = spec.Checks[i].Expected
		original.Facts.Checks[i].Actual = spec.Checks[i].Expected
	}
	facts := teamImageSelfFacts{Schema: "team-image-self-verification/v1", OperationID: f.op.ID, BindingDigest: f.op.VerificationBindingDigest, PolicyDigest: f.binding.PolicyDigest, SpecPath: f.policy.Spec.Path, SpecSHA256: f.policy.Spec.SHA256, CoverageIDs: f.policy.CoverageIDs, Files: original.Facts.Files, Checks: original.Facts.Checks, Status: "pass"}
	f.result = mustImageEvidenceJSON(t, map[string]any{"success": true, "facts": facts})
	return f
}

func TestTeamImageSelfCompletedEvidenceIsOwnAndNotIndependentReview(t *testing.T) {
	f := newTeamImageSelfResultFixture(t)
	ctx := context.Background()
	var submissions int64
	require.NoError(t, f.s.DB.Model(&model.TeamRoleSubmission{}).Where("task_id = ?", f.task.ID).Count(&submissions).Error)
	require.Zero(t, submissions, "self does not require handing off its own unfinished task")
	require.NoError(t, f.s.RecordToolResult(ctx, f.owner, f.op.ID, "client1", f.result, "completed"))
	require.NoError(t, f.s.RecordToolResult(ctx, f.owner, f.op.ID, "client1", f.result, "completed"))
	require.NoError(t, f.s.DB.First(f.op, "id = ?", f.op.ID).Error)
	facts, err := validateTeamImageSelfOperation(f.s.DB, *f.op, f.result, "completed")
	require.NoError(t, err)
	outcome, ids, err := deriveTeamImageSelfTestEvidence(f.s.DB, f.task, *f.bundle, *f.op, facts)
	require.NoError(t, err)
	require.Equal(t, "pass", outcome)
	require.Equal(t, []string{"accept1"}, ids)
	require.NotContains(t, ids, "visual-quality")
	otherBundle := *f.bundle
	otherBundle.Digest = strings.Repeat("f", 64)
	_, _, err = deriveTeamImageSelfTestEvidence(f.s.DB, f.task, otherBundle, *f.op, facts)
	require.Error(t, err, "self facts retain their original bundle identity")
	_, _, err = deriveTeamImageVerificationAcceptance(f.s.DB, f.task, *f.bundle, *f.op, facts)
	require.Error(t, err, "the old review derivation rejects the independent self schema")
	journal, err := teamRoleFacts(f.s.DB, f.task, *f.bundle)
	require.NoError(t, err)
	var selfEvidence *TeamRoleEvidenceFact
	for i := range journal {
		if journal[i].Ref == "operation:"+f.op.ID {
			selfEvidence = &journal[i]
		}
	}
	require.NotNil(t, selfEvidence)
	require.Equal(t, "pass", selfEvidence.TestOutcome)
	require.Equal(t, []string{"accept1"}, selfEvidence.AcceptanceIDs)
	var task model.TeamTask
	var run model.TeamRun
	require.NoError(t, f.s.DB.First(&task, "id = ?", f.task.ID).Error)
	require.NoError(t, f.s.DB.First(&run, "id = ?", f.run.ID).Error)
	require.NotEqual(t, "succeeded", task.State)
	require.NotEqual(t, "completed", run.State)
}

func TestTeamImageSelfResultRecoversOriginalFactsAfterGrantRetirement(t *testing.T) {
	f := newTeamImageSelfResultFixture(t)
	ctx := context.Background()
	require.NoError(t, f.s.DB.Model(&model.TeamGrant{}).Where("id = ?", f.grant.GrantID).Updates(map[string]any{"state": "revoked", "expires_at": time.Now().Unix() - 60}).Error)
	require.NoError(t, f.s.DB.Model(&model.TeamRun{}).Where("id = ?", f.run.ID).Updates(map[string]any{"state": "canceled", "version": f.run.Version + 1, "worker_epoch": f.run.WorkerEpoch + 1}).Error)
	// A historical fact is accepted without authorizing any renewed execution.
	require.NoError(t, f.s.RecordToolResult(ctx, f.owner, f.op.ID, "client1", f.result, "completed"))
	require.NoError(t, f.s.RecordToolResult(ctx, f.owner, f.op.ID, "client1", f.result, "completed"))
	_, err := f.s.AdmitToolOperation(ctx, f.owner, f.grant.GrantID, f.grant.Token, "client1", TeamBytesDigest([]byte("not-admitted-before-retirement")), teamImageVerificationTool, f.request)
	require.Error(t, err)
	require.NoError(t, f.s.DB.First(f.op, "id = ?", f.op.ID).Error)
	facts, err := validateTeamImageSelfOperation(f.s.DB, *f.op, f.result, "completed")
	require.NoError(t, err)
	outcome, ids, err := deriveTeamImageSelfTestEvidence(f.s.DB, f.task, *f.bundle, *f.op, facts)
	require.NoError(t, err)
	require.Equal(t, "pass", outcome)
	require.Equal(t, []string{"accept1"}, ids)
	var result map[string]any
	require.NoError(t, common.Unmarshal(f.result, &result))
	result["facts"].(map[string]any)["status"] = "fail"
	require.Error(t, f.s.RecordToolResult(ctx, f.owner, f.op.ID, "client1", mustImageEvidenceJSON(t, result), "completed"))
	var stored model.TeamToolOperation
	require.NoError(t, f.s.DB.First(&stored, "id = ?", f.op.ID).Error)
	require.Equal(t, f.op.ResultDigest, stored.ResultDigest)
	require.Equal(t, string(f.result), string(stored.ResultJSON))
}

func TestTeamImageSelfIncompleteResultsCannotInjectEvidence(t *testing.T) {
	f := newTeamImageSelfResultFixture(t)
	for _, raw := range []string{
		`{"success":true}`, `{"SUCCESS":true}`, `{"success":false,"Success":true}`,
		`{"facts":{}}`, `{"FACTS":{}}`, `{"artifacts":[]}`, `{"ARTIFACTS":[{"path":"assets/fake.png","digest":"fake","state":"completed"}]}`,
		`{"test_outcome":"pass"}`, `{"TEST_OUTCOME":"pass"}`, `{"ACCEPTANCE_IDS":["accept1"]}`, `{"Self_Receipt":{}}`,
	} {
		t.Run(raw, func(t *testing.T) {
			for _, state := range []string{"failed", "unknown", "canceled"} {
				_, err := validateTeamImageSelfOperation(f.s.DB, *f.op, []byte(raw), state)
				require.Error(t, err, state)
			}
		})
	}
	ctx := context.Background()
	require.Error(t, f.s.RecordToolResult(ctx, f.owner, f.op.ID, "client1", f.result, "failed"))
	require.Error(t, f.s.RecordToolResult(ctx, f.owner, f.op.ID, "client1", []byte(`{"ARTIFACTS":[]}`), "failed"))
	var stored model.TeamToolOperation
	require.NoError(t, f.s.DB.First(&stored, "id = ?", f.op.ID).Error)
	require.Equal(t, "admitted", stored.State)
	require.Empty(t, stored.ResultJSON)
	// Original interrupted measurements remain unresolved and never pass.
	require.NoError(t, f.s.RecordToolResult(ctx, f.owner, f.op.ID, "client1", []byte(`{"dispatch":"may_have_started"}`), "unknown"))
	require.NoError(t, f.s.DB.First(&stored, "id = ?", f.op.ID).Error)
	facts, err := validateTeamImageSelfOperation(f.s.DB, stored, []byte(stored.ResultJSON), "unknown")
	require.NoError(t, err)
	require.Empty(t, facts)
	outcome, ids, err := deriveTeamImageSelfTestEvidence(f.s.DB, f.task, *f.bundle, stored, facts)
	require.NoError(t, err)
	require.Empty(t, outcome)
	require.Empty(t, ids)
}

func TestTeamImageSelfResultRejectsAlteredAuthorityOrSource(t *testing.T) {
	for _, change := range []string{"binding-raw", "request-raw", "producer-result", "producer-state", "policy-authority", "client", "project"} {
		t.Run(change, func(t *testing.T) {
			f := newTeamImageSelfResultFixture(t)
			op := *f.op
			switch change {
			case "binding-raw":
				altered := model.TeamDocument(string(*op.VerificationBindingJSON) + " ")
				op.VerificationBindingJSON = &altered
			case "request-raw":
				altered := model.TeamDocument(strings.Replace(string(*op.RequestJSON), f.policy.Spec.Path, "docs/other.json", 1))
				op.RequestJSON = &altered
			case "producer-result":
				require.NoError(t, f.s.DB.Model(&model.TeamToolOperation{}).Where("id = ?", f.sourceCrop.ID).Update("result_json", model.TeamDocument(`{}`)).Error)
			case "producer-state":
				require.NoError(t, f.s.DB.Model(&model.TeamToolOperation{}).Where("id = ?", f.sourceCrop.ID).Update("state", "unknown").Error)
			case "policy-authority":
				var plan dto.TeamPlannedTask
				require.NoError(t, common.Unmarshal([]byte(f.task.Specification), &plan))
				plan.ImageAcceptanceRules = nil
				require.NoError(t, f.s.DB.Model(&model.TeamTask{}).Where("id = ?", f.task.ID).Update("specification", model.TeamDocument(mustImageEvidenceJSON(t, plan))).Error)
			case "client", "project":
				binding := *f.binding
				if change == "client" {
					binding.ClientInstanceID = "another-client"
				} else {
					binding.ProjectID = strings.Repeat("f", 32)
				}
				altered := model.TeamDocument(mustImageEvidenceJSON(t, binding))
				op.VerificationBindingJSON, op.VerificationBindingDigest = &altered, TeamBytesDigest([]byte(altered))
			}
			_, err := validateTeamImageSelfOperation(f.s.DB, op, f.result, "completed")
			require.Error(t, err)
		})
	}
}

func TestTeamImageSelfResultOwnerAndClientIsolation(t *testing.T) {
	f := newTeamImageSelfResultFixture(t)
	foreign := f.owner
	foreign.AnswerUserID = "other-answer-user"
	require.Error(t, f.s.RecordToolResult(context.Background(), foreign, f.op.ID, "client1", f.result, "completed"))
	require.Error(t, f.s.RecordToolResult(context.Background(), f.owner, f.op.ID, "another-client", f.result, "completed"))
	var stored model.TeamToolOperation
	require.NoError(t, f.s.DB.First(&stored, "id = ?", f.op.ID).Error)
	require.Equal(t, "admitted", stored.State)
	require.Empty(t, stored.ResultJSON)
}
