package service

import (
	"context"
	"encoding/base64"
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

const teamTaskFileTestCapability = `{"tools":["read_file","verify_task_files"],"cancel":true,"task_file_verification":{"schema":"team-task-file-verification/v1","policy":"team-task-file-policy/v1","read_only":true,"kinds":["sha256","utf8_exact","utf8_contains"],"max_spec_bytes":32768,"max_files":8,"max_checks":32,"max_file_bytes":65536,"max_total_file_bytes":131072,"max_result_bytes":262144}}`

func taskFileTestSpec(t *testing.T, content []byte) []byte {
	t.Helper()
	sha, text, contains := TeamBytesDigest(content), string(content), "README"
	return mustImageEvidenceJSON(t, teamTaskFileSpec{Schema: "team-task-file-spec/v1", Files: []teamTaskFile{{FileID: "readme", Path: "README.md"}}, Checks: []teamTaskFileCheck{{CheckID: "bytes", FileID: "readme", Kind: "sha256", ExpectedSHA256: &sha}, {CheckID: "text", FileID: "readme", Kind: "utf8_exact", ExpectedText: &text}, {CheckID: "contains", FileID: "readme", Kind: "utf8_contains", ExpectedText: &contains}}, Coverage: []teamTaskFileCoverage{{CoverageID: "frozen-readme", CheckIDs: []string{"bytes", "text", "contains"}}}})
}

type taskFileFixture struct {
	s                        TeamRunService
	contexts                 TeamContextService
	owner                    TeamOwner
	run                      model.TeamRun
	source, review, final    model.TeamTask
	grant                    *dto.TeamExecutionGrant
	bundle                   *TeamRoleBundle
	op                       *model.TeamToolOperation
	policy                   *teamTaskFilePolicy
	binding                  *teamTaskFileBinding
	request, result, content []byte
}

// The SQL/plan/role/operation transitions are real; model responses are local
// fixtures, and file bytes are read from an actual isolated test file. This is
// not evidence of a Windows Worker or Linux native process.
func newTaskFileFixture(t *testing.T, ownCoverage bool, capability ...bool) taskFileFixture {
	t.Helper()
	f := prepareTaskFileFixture(t, ownCoverage, capability...)
	if f.grant == nil {
		return f
	}
	var err error
	f.op, err = f.s.AdmitToolOperation(context.Background(), f.owner, f.grant.GrantID, f.grant.Token, "client1", TeamBytesDigest([]byte("fixed-readme-check")), teamTaskFileTool, f.request)
	require.NoError(t, err)
	f.binding = &teamTaskFileBinding{}
	require.NoError(t, common.Unmarshal([]byte(*f.op.VerificationBindingJSON), f.binding))
	f.result = taskFileResultBytes(t, f, f.content)
	return f
}

// Prepare all real plan/source handoff authority, without pre-admitting a claim.
func prepareTaskFileFixture(t *testing.T, ownCoverage bool, capability ...bool) taskFileFixture {
	t.Helper()
	return prepareTaskFileFixtureSourceCoverage(t, ownCoverage, true, capability...)
}

func prepareTaskFileFixtureSourceCoverage(t *testing.T, ownCoverage, sourceCoverage bool, capability ...bool) taskFileFixture {
	t.Helper()
	ctx := context.Background()
	s, contexts, owner, e, receipt := teamRunFixture(t)
	path := filepath.Join(t.TempDir(), "README.md")
	require.NoError(t, os.WriteFile(path, []byte("README\r\n中文固定输入\n"), 0600))
	content, err := os.ReadFile(path)
	require.NoError(t, err)
	specRaw := taskFileTestSpec(t, content)
	ref := "file:verification/readme.json"
	e.FileContext = append(e.FileContext, dto.TeamContextFile{Path: "verification/readme.json", State: "loaded", Body: string(specRaw), Digest: TeamBytesDigest(specRaw)})
	e.ToolsCapabilities = json.RawMessage(teamTaskFileTestCapability)
	if len(capability) > 0 && !capability[0] {
		e.ToolsCapabilities = json.RawMessage(`{"tools":["read_file","verify_task_files"],"cancel":true}`)
	}
	e.CapabilitiesDigest, _ = TeamJSONDigest(e.ToolsCapabilities)
	e.BaseContextReceiptID, e.BaseDigest, e.IdempotencyKey = receipt.SnapshotID, receipt.Digest, "task-files-context"
	e.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: receipt.SnapshotID}
	receipt, err = contexts.Submit(ctx, owner, encodeTeamContext(t, e))
	require.NoError(t, err)
	accepted, _ := startTeamRun(t, s, owner, receipt)
	plan := simpleTeamPlan(receipt.SnapshotID)
	rule := dto.TeamFileAcceptanceRule{AcceptanceID: "read-project-readme", Kind: "fixed_file_v1", SpecRef: ref, SpecSHA256: TeamBytesDigest(specRaw), CoverageID: "frozen-readme", CheckIDs: []string{"bytes", "text", "contains"}}
	plan.Tasks[0].ActivityKind = "discovery"
	plan.Tasks[0].AllowedTools = []string{"read_file"}
	plan.Tasks[0].WritePaths = nil
	plan.Tasks[0].MaxModelSteps = 2
	plan.Tasks[0].AcceptanceIDs = []string{rule.AcceptanceID}
	plan.Tasks[0].AcceptanceCriteria = []string{"Read the exact frozen README bytes, preserving their identity"}
	plan.Tasks[0].InputRefs = append(plan.Tasks[0].InputRefs, ref)
	plan.Tasks[0].InputBindings = []dto.TeamPlannedInputBinding{{Key: "source_code", Ref: ref}}
	if sourceCoverage {
		plan.Tasks[0].FileAcceptanceRules = []dto.TeamFileAcceptanceRule{rule}
		plan.Tasks[0].InputBindings[0].Key = "file_verification_spec"
	}
	plan.Tasks[1].ActivityKind = "discovery"
	plan.Tasks[1].AllowedTools = []string{teamTaskFileTool}
	plan.Tasks[1].MaxModelSteps = 3
	plan.Tasks[1].AcceptanceIDs = []string{"review-project-readme"}
	plan.Tasks[1].AcceptanceCriteria = []string{"Independently measure the delivered README against the frozen bytes and text"}
	plan.Tasks[1].InputRefs = append(plan.Tasks[1].InputRefs, ref)
	plan.Tasks[1].InputBindings = []dto.TeamPlannedInputBinding{{Key: "source_code", Ref: "task:code"}, {Key: "file_verification_spec", Ref: ref}}
	if ownCoverage {
		own := rule
		own.AcceptanceID = "review-project-readme"
		plan.Tasks[1].FileAcceptanceRules = []dto.TeamFileAcceptanceRule{own}
	}
	plan.Tasks = append(plan.Tasks, dto.TeamPlannedTask{TaskKey: "final", RoleKey: model.TeamRoleAssistant, Goal: "Review independent fixed-byte evidence and preserve remaining obligations", ActivityKind: "discovery", InputRefs: []string{"task:test"}, InputBindings: []dto.TeamPlannedInputBinding{{Key: "project_state", Ref: "task:test"}}, Dependencies: []string{"test"}, AcceptanceIDs: []string{"final-audit"}, AcceptanceCriteria: []string{"Keep the two task-specific decisions and full local history"}, MaxModelSteps: 2})
	candidate, err := s.ProposePlan(ctx, owner, accepted.RunID, accepted.Version, plan)
	require.NoError(t, err)
	commitTeamRoleCandidate(t, s, contexts, owner, candidate)
	f := taskFileFixture{s: s, contexts: contexts, owner: owner, content: content}
	require.NoError(t, s.DB.First(&f.run, "id = ?", accepted.RunID).Error)
	require.NoError(t, s.DB.Where("run_id = ? AND task_key = ?", f.run.ID, "code").First(&f.source).Error)
	require.NoError(t, s.DB.Where("run_id = ? AND task_key = ?", f.run.ID, "test").First(&f.review).Error)
	require.NoError(t, s.DB.Where("run_id = ? AND task_key = ?", f.run.ID, "final").First(&f.final).Error)
	bundle, err := s.PrepareRoleBundleFromPlan(ctx, owner, f.run.ID, f.source.ID, "file-source", time.Now().Unix()+600)
	require.NoError(t, err)
	grant, err := s.IssueGrant(ctx, owner, f.run.ID, f.source.ID, "client1")
	require.NoError(t, err)
	op, err := s.AdmitToolOperation(ctx, owner, grant.GrantID, grant.Token, "client1", "source-read", "read_file", []byte(`{"path":"README.md"}`))
	require.NoError(t, err)
	readResult := mustImageEvidenceJSON(t, map[string]any{"success": true, "artifacts": []map[string]string{{"path": "README.md", "digest": TeamBytesDigest(content), "state": "completed"}}})
	require.NoError(t, s.RecordToolResult(ctx, owner, op.ID, "client1", readResult, "completed"))
	require.NoError(t, s.DB.First(op, "id = ?", op.ID).Error)
	role := dto.TeamRoleResult{SchemaVersion: 1, TaskID: f.source.ID, RoleKey: f.source.RoleKey, ContractVersion: bundle.Contract.ContractVersion, InputSnapshotID: bundle.InputSnapshotID, ActivityKind: bundle.ActivityKind, Outcome: "delivered", Summary: "Actual file bytes read; verification remains independent", NextRecipient: model.TeamRoleRegressionTesting, Deliverables: []dto.TeamRoleDeliverable{{ArtifactRef: "artifact:" + op.ID + ":README.md", Digest: TeamBytesDigest(content), Status: "draft", AcceptanceIDs: []string{"read-project-readme"}}}, Evidence: []dto.TeamRoleEvidence{{Source: "tool_journal", Version: op.ResultDigest, ActualResultRef: "operation:" + op.ID}}}
	if !sourceCoverage {
		role.TestResults = []dto.TeamRoleTestResult{{AcceptanceID: "read-project-readme", Status: "not_run", Reason: "Actual read evidence is not an independent verification result"}}
	}
	raw := mustImageEvidenceJSON(t, role)
	step := teamCompletedJSONStep(t, s, owner, grant, "source-report", raw)
	candidate, err = s.SubmitRoleResult(ctx, owner, f.run.ID, TeamRoleSubmitRequest{GrantID: grant.GrantID, GrantToken: grant.Token, ClientInstanceID: "client1", ModelStepID: step.ID, Result: raw})
	require.NoError(t, err)
	commitTeamRoleCandidate(t, s, contexts, owner, candidate)
	f.bundle, err = s.PrepareRoleBundleFromPlan(ctx, owner, f.run.ID, f.review.ID, "file-review", time.Now().Unix()+600)
	if len(capability) > 0 && !capability[0] {
		requireTeamContextError(t, err, "team_task_file_not_ready")
		return f
	}
	require.NoError(t, err)
	var input TeamRoleInput
	for _, v := range f.bundle.Inputs {
		if strings.HasPrefix(v.Key, "task_file_policy_") {
			input = v
		}
	}
	f.policy, _, err = parseTeamTaskFilePolicy([]byte(input.Body))
	require.NoError(t, err)
	f.request = mustImageEvidenceJSON(t, teamTaskFileArgs{PolicyDigest: input.Digest, SpecPath: f.policy.Spec.Path, SpecSHA256: f.policy.Spec.SHA256, SubmissionID: f.policy.Target.SubmissionID})
	f.grant, err = s.IssueGrant(ctx, owner, f.run.ID, f.review.ID, "client1")
	require.NoError(t, err)
	return f
}

func taskFileResultBytes(t *testing.T, f taskFileFixture, content []byte) []byte {
	t.Helper()
	encoded, sha, count := base64.StdEncoding.EncodeToString(content), TeamBytesDigest(content), int64(len(content))
	files := []teamTaskFileObservation{{FileID: "readme", Path: "README.md", State: "loaded", RawBase64: &encoded, ByteCount: &count, SHA256: &sha}}
	spec, err := parseTeamTaskFileSpec([]byte(f.policy.Spec.Body))
	require.NoError(t, err)
	checks, status, err := evaluateTeamTaskFileVerification(*spec, f.binding.Files, files)
	require.NoError(t, err)
	return mustImageEvidenceJSON(t, map[string]any{"success": true, "facts": teamTaskFileFacts{Schema: "team-task-file-verification/v1", OperationID: f.op.ID, BindingDigest: f.op.VerificationBindingDigest, PolicyDigest: f.binding.PolicyDigest, SpecSHA256: f.binding.SpecSHA256, Files: files, Checks: checks, Status: status}})
}

func TestTeamTaskFileRealLedgerTwoTaskCoverageAndIndependentReview(t *testing.T) {
	exerciseTaskFileTwoTaskAcceptance(t)
}

func exerciseTaskFileTwoTaskAcceptance(t *testing.T) taskFileFixture {
	t.Helper()
	f := newTaskFileFixture(t, true)
	ctx := context.Background()
	require.Nil(t, TeamImageSelfAdmissionFor(*f.op))
	require.NotNil(t, TeamTaskFileAdmissionFor(*f.op))
	require.NoError(t, f.s.RecordToolResult(ctx, f.owner, f.op.ID, "client1", f.result, "completed"))
	require.NoError(t, f.s.DB.First(f.op, "id = ?", f.op.ID).Error)
	facts, err := teamRoleFacts(f.s.DB, f.review, *f.bundle)
	require.NoError(t, err)
	require.Len(t, facts, 1)
	assert.Equal(t, []string{"review-project-readme"}, facts[0].AcceptanceIDs)
	outcome, ids, err := deriveTeamTaskFileAcceptance(f.s.DB, *f.op, f.source.ID)
	require.NoError(t, err)
	assert.Equal(t, "pass", outcome)
	assert.Equal(t, []string{"read-project-readme"}, ids)
	_, ids, err = deriveTeamTaskFileAcceptance(f.s.DB, *f.op, f.final.ID)
	require.NoError(t, err)
	assert.Empty(t, ids)
	decision := TeamReviewDecision{SubmissionID: f.policy.Target.SubmissionID, ResultDigest: f.policy.Target.ResultDigest, Decision: "accept", EvidenceRefs: []string{"operation:" + f.op.ID}, Reason: "Only frozen byte checks passed; semantic ownership is explicit"}
	raw := mustImageEvidenceJSON(t, decision)
	step := teamCompletedJSONStep(t, f.s, f.owner, f.grant, "source-accept", raw)
	require.NoError(t, f.s.AcceptRoleReview(ctx, f.owner, f.run.ID, f.review.ID, step.ID, raw))
	role := dto.TeamRoleResult{SchemaVersion: 1, TaskID: f.review.ID, RoleKey: f.review.RoleKey, ContractVersion: f.bundle.Contract.ContractVersion, InputSnapshotID: f.bundle.InputSnapshotID, ActivityKind: f.bundle.ActivityKind, Outcome: "delivered", Summary: "Independent byte measurement; no code tests or quality claim", NextRecipient: model.TeamRoleAssistant, Evidence: []dto.TeamRoleEvidence{{Source: "tool_journal", Version: f.op.ResultDigest, ActualResultRef: "operation:" + f.op.ID}}, TestResults: []dto.TeamRoleTestResult{{AcceptanceID: "review-project-readme", Status: "pass", EvidenceRef: "operation:" + f.op.ID}}}
	raw = mustImageEvidenceJSON(t, role)
	step = teamCompletedJSONStep(t, f.s, f.owner, f.grant, "review-report", raw)
	candidate, err := f.s.SubmitRoleResult(ctx, f.owner, f.run.ID, TeamRoleSubmitRequest{GrantID: f.grant.GrantID, GrantToken: f.grant.Token, ClientInstanceID: "client1", ModelStepID: step.ID, Result: raw})
	require.NoError(t, err)
	commitTeamRoleCandidate(t, f.s, f.contexts, f.owner, candidate)
	_, err = f.s.PrepareRoleBundleFromPlan(ctx, f.owner, f.run.ID, f.final.ID, "final-byte-audit", time.Now().Unix()+600)
	require.NoError(t, err)
	finalGrant, err := f.s.IssueGrant(ctx, f.owner, f.run.ID, f.final.ID, "client1")
	require.NoError(t, err)
	reviewTeamRoleFixture(t, f.s, f.owner, finalGrant, f.review.ID, f.op.ID, "review-accept")
	require.NoError(t, f.s.DB.First(&f.source, "id = ?", f.source.ID).Error)
	require.NoError(t, f.s.DB.First(&f.review, "id = ?", f.review.ID).Error)
	assert.Equal(t, "succeeded", f.source.State)
	assert.Equal(t, "succeeded", f.review.State)
	current, err := f.s.Read(ctx, f.owner, f.run.ID)
	require.NoError(t, err)
	assert.Equal(t, "running", current.State, "two accepted tasks are not final local project commit")
	receipt, err := f.s.TaskFileToolReceipt(ctx, f.owner, f.op.ID, "client1")
	require.NoError(t, err)
	assert.Equal(t, f.op.ResultDigest, receipt.ResultDigest)
	return f
}

func TestTeamTaskFileRejectsForgedIncompleteAndForeignFacts(t *testing.T) {
	f := newTaskFileFixture(t, true)
	ctx := context.Background()
	for _, change := range []string{"status", "bytes", "missing-check", "extra-pass", "upper-facts", "foreign-binding", "foreign-operation", "missing-file"} {
		t.Run(change, func(t *testing.T) {
			var v map[string]any
			require.NoError(t, common.Unmarshal(f.result, &v))
			facts := v["facts"].(map[string]any)
			switch change {
			case "status":
				facts["status"] = "fail"
			case "bytes":
				facts["files"].([]any)[0].(map[string]any)["raw_base64"] = "eA=="
			case "missing-check":
				facts["checks"] = facts["checks"].([]any)[:1]
			case "extra-pass":
				v["test_outcome"] = "pass"
			case "upper-facts":
				v["FACTS"] = v["facts"]
				delete(v, "facts")
			case "foreign-binding":
				facts["binding_digest"] = strings.Repeat("a", 64)
			case "foreign-operation":
				facts["operation_id"] = strings.Repeat("b", 32)
			case "missing-file":
				facts["files"] = []any{}
			}
			require.Error(t, f.s.RecordToolResult(ctx, f.owner, f.op.ID, "client1", mustImageEvidenceJSON(t, v), "completed"))
		})
	}
	for _, state := range []string{"failed", "unknown", "canceled"} {
		require.Error(t, f.s.RecordToolResult(ctx, f.owner, f.op.ID, "client1", f.result, state))
		require.Error(t, f.s.RecordToolResult(ctx, f.owner, f.op.ID, "client1", []byte(`{"success":false,"error_code":"read_failed","ARTIFACTS":[]}`), state))
	}
	foreign := f.owner
	foreign.AnswerUserID = "foreign"
	require.Error(t, f.s.RecordToolResult(ctx, foreign, f.op.ID, "client1", f.result, "completed"))
	require.Error(t, f.s.RecordToolResult(ctx, f.owner, f.op.ID, "other-client", f.result, "completed"))
	failed := taskFileResultBytes(t, f, []byte("README changed\n"))
	require.NoError(t, f.s.RecordToolResult(ctx, f.owner, f.op.ID, "client1", failed, "completed"))
	require.NoError(t, f.s.DB.First(f.op, "id = ?", f.op.ID).Error)
	outcome, _, err := deriveTeamTaskFileAcceptance(f.s.DB, *f.op, f.source.ID)
	require.NoError(t, err)
	assert.Equal(t, "fail", outcome)
	decision := TeamReviewDecision{SubmissionID: f.policy.Target.SubmissionID, ResultDigest: f.policy.Target.ResultDigest, Decision: "accept", EvidenceRefs: []string{"operation:" + f.op.ID}, Reason: "This attempt must fail"}
	raw := mustImageEvidenceJSON(t, decision)
	step := teamCompletedJSONStep(t, f.s, f.owner, f.grant, "false-accept", raw)
	requireTeamContextError(t, f.s.AcceptRoleReview(ctx, f.owner, f.run.ID, f.review.ID, step.ID, raw), "team_role_evidence_required")
}

func TestTeamTaskFileHistoricalClaimAndAcceptanceScope(t *testing.T) {
	f := newTaskFileFixture(t, false)
	ctx := context.Background()
	require.NoError(t, f.s.DB.Model(&model.TeamGrant{}).Where("id = ?", f.grant.GrantID).Updates(map[string]any{"state": "revoked", "expires_at": time.Now().Unix() - 1}).Error)
	require.NoError(t, f.s.DB.Model(&model.TeamRun{}).Where("id = ?", f.run.ID).Updates(map[string]any{"state": "canceled", "version": f.run.Version + 1, "worker_epoch": f.run.WorkerEpoch + 1}).Error)
	op, err := f.s.AdmitToolOperation(ctx, f.owner, f.grant.GrantID, f.grant.Token, "client1", f.op.OperationKey, teamTaskFileTool, f.request)
	require.NoError(t, err)
	assert.Equal(t, f.op.VerificationBindingDigest, op.VerificationBindingDigest)
	_, err = f.s.AdmitToolOperation(ctx, f.owner, f.grant.GrantID, f.grant.Token, "client1", TeamBytesDigest([]byte("new-after-expiry")), teamTaskFileTool, f.request)
	require.Error(t, err)
	_, err = f.s.AdmitToolOperation(ctx, f.owner, f.grant.GrantID, "wrong-token", "client1", f.op.OperationKey, teamTaskFileTool, f.request)
	require.Error(t, err)
	require.NoError(t, f.s.RecordToolResult(ctx, f.owner, f.op.ID, "client1", f.result, "completed"))
	require.NoError(t, f.s.DB.First(f.op, "id = ?", f.op.ID).Error)
	status, ids, err := deriveTeamTaskFileAcceptance(f.s.DB, *f.op, f.review.ID)
	require.NoError(t, err)
	assert.Empty(t, status)
	assert.Empty(t, ids, "source coverage cannot stand in for the reviewer criterion")
	status, ids, err = deriveTeamTaskFileAcceptance(f.s.DB, *f.op, f.source.ID)
	require.NoError(t, err)
	assert.Equal(t, "pass", status)
	assert.Equal(t, []string{"read-project-readme"}, ids)
	foreign := f.owner
	foreign.AnswerUserID = "other"
	_, err = f.s.TaskFileToolReceipt(ctx, foreign, f.op.ID, "client1")
	require.Error(t, err)
}

func TestTeamTaskFileSpecAndCapabilityStrictness(t *testing.T) {
	raw := taskFileTestSpec(t, []byte("README\r\n中文\n"))
	_, err := parseTeamTaskFileSpec(raw)
	require.NoError(t, err)
	assert.True(t, hasTeamTaskFileCapability([]byte(teamTaskFileTestCapability)))
	assert.False(t, hasTeamTaskFileCapability([]byte(`{"tools":["verify_task_files"]}`)))
	for _, bad := range []string{strings.Replace(string(raw), `"schema"`, `"SCHEMA"`, 1), strings.Replace(string(raw), `"schema":`, `"schema":"duplicate","schema":`, 1), strings.Replace(string(raw), `"README.md"`, `"../README.md"`, 1), strings.Replace(string(raw), `"utf8_contains"`, `"regex"`, 1), strings.Replace(string(raw), `"expected_text":"README"`, `"expected_text":""`, 1), strings.Replace(string(raw), `"expected_text":"README"`, `"expected_text":"\ud800"`, 1)} {
		_, err = parseTeamTaskFileSpec([]byte(bad))
		require.Error(t, err, bad)
	}
	var spec teamTaskFileSpec
	require.NoError(t, common.Unmarshal(raw, &spec))
	spec.Files = append(spec.Files, teamTaskFile{FileID: "unmeasured", Path: "other.txt"})
	_, err = parseTeamTaskFileSpec(mustImageEvidenceJSON(t, spec))
	require.Error(t, err)
	assert.NoError(t, validateTeamTaskFilePlan(dto.TeamPlannedTask{}, dto.TeamContextEnvelope{}), "old plans remain unchanged")
}

func TestTeamTaskFileSourceAndBindingCannotBeRewritten(t *testing.T) {
	for _, change := range []string{"binding", "source-operation", "source-grant", "submission", "foreign-project"} {
		t.Run(change, func(t *testing.T) {
			f := newTaskFileFixture(t, true)
			switch change {
			case "binding":
				binding := *f.binding
				binding.Target.TaskID = f.review.ID
				raw := mustImageEvidenceJSON(t, binding)
				require.NoError(t, f.s.DB.Model(&model.TeamToolOperation{}).Where("id = ?", f.op.ID).Updates(map[string]any{"verification_binding_json": model.TeamDocument(raw), "verification_binding_digest": TeamBytesDigest(raw)}).Error)
			case "source-operation":
				require.NoError(t, f.s.DB.Model(&model.TeamToolOperation{}).Where("id = ?", f.binding.Files[0].SourceOperationID).Update("result_json", model.TeamDocument(`{"success":true}`)).Error)
			case "source-grant":
				var op model.TeamToolOperation
				require.NoError(t, f.s.DB.First(&op, "id = ?", f.binding.Files[0].SourceOperationID).Error)
				require.NoError(t, f.s.DB.Model(&model.TeamGrant{}).Where("id = ?", op.GrantID).Update("worker_epoch", f.run.WorkerEpoch+1).Error)
			case "submission":
				require.NoError(t, f.s.DB.Model(&model.TeamRoleSubmission{}).Where("id = ?", f.binding.Target.SubmissionID).Update("task_id", f.review.ID).Error)
			case "foreign-project":
				require.NoError(t, f.s.DB.Model(&model.TeamRun{}).Where("id = ?", f.run.ID).Update("project_id", strings.Repeat("a", 32)).Error)
			}
			require.Error(t, f.s.RecordToolResult(context.Background(), f.owner, f.op.ID, "client1", f.result, "completed"))
		})
	}
}

func TestTeamTaskFilePlanRequiresActualFrozenSpecification(t *testing.T) {
	content := []byte("README\n")
	raw := taskFileTestSpec(t, content)
	sha := TeamBytesDigest(raw)
	plan := dto.TeamPlannedTask{AcceptanceIDs: []string{"criterion"}, InputRefs: []string{"file:spec.json"}, InputBindings: []dto.TeamPlannedInputBinding{{Key: "file_verification_spec", Ref: "file:spec.json"}}, FileAcceptanceRules: []dto.TeamFileAcceptanceRule{{AcceptanceID: "criterion", Kind: "fixed_file_v1", SpecRef: "file:spec.json", SpecSHA256: sha, CoverageID: "frozen-readme", CheckIDs: []string{"bytes", "text", "contains"}}}}
	envelope := dto.TeamContextEnvelope{FileContext: []dto.TeamContextFile{{Path: "spec.json", State: "loaded", Body: string(raw), Digest: sha}}}
	require.NoError(t, validateTeamTaskFilePlan(plan, envelope))
	for _, change := range []string{"unloaded", "unbound", "missing-check", "extra-acceptance", "changed-bytes", "unknown-kind"} {
		t.Run(change, func(t *testing.T) {
			var p dto.TeamPlannedTask
			var e dto.TeamContextEnvelope
			require.NoError(t, common.Unmarshal(mustImageEvidenceJSON(t, plan), &p))
			require.NoError(t, common.Unmarshal(mustImageEvidenceJSON(t, envelope), &e))
			switch change {
			case "unloaded":
				e.FileContext[0].State = "not_loaded"
			case "unbound":
				p.InputBindings = nil
			case "missing-check":
				p.FileAcceptanceRules[0].CheckIDs = []string{"bytes"}
			case "extra-acceptance":
				p.FileAcceptanceRules[0].AcceptanceID = "other"
			case "changed-bytes":
				e.FileContext[0].Body += " "
			case "unknown-kind":
				p.FileAcceptanceRules[0].Kind = "command_test_v1"
			}
			require.Error(t, validateTeamTaskFilePlan(p, e))
		})
	}
}

func TestTeamTaskFileMissingCapabilityHasOwnedGap(t *testing.T) {
	f := newTaskFileFixture(t, true, false)
	var gap model.TeamGap
	require.NoError(t, f.s.DB.Where("run_id = ? AND task_id = ? AND gap_key = ?", f.run.ID, f.review.ID, "task_file_verification").First(&gap).Error)
	assert.Equal(t, "open", gap.State)
	assert.Equal(t, model.TeamRoleAssistant, gap.ResolutionOwner)
	assert.NotEmpty(t, gap.NextAction)
	assert.NotEmpty(t, gap.ResumeCondition)
	var count int64
	require.NoError(t, f.s.DB.Model(&model.TeamToolOperation{}).Where("task_id = ?", f.review.ID).Count(&count).Error)
	assert.Zero(t, count)
}
