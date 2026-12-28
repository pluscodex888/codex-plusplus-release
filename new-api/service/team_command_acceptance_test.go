package service

import (
	"context"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// All context/plan/handoff transitions use the public service path. Runtime
// registration and process observations are synthetic; no native or paid call.
func TestTeamCommandAcceptancePlanThroughAssistantReview(t *testing.T) {
	ctx := context.Background()
	s, contexts, owner, envelope, receipt := teamRunFixture(t)
	original, _ := commandTestContractFixture(t)
	sourceBody := `exports.run = input => typeof input === "object" ? {...input, ok: null} : input;`
	envelope.FileContext = append(envelope.FileContext,
		dto.TeamContextFile{Path: original.Spec.Path, State: "loaded", Body: original.Spec.Body, Digest: original.Spec.SHA256},
		dto.TeamContextFile{Path: original.Source.Path, State: "loaded", Body: sourceBody, Digest: TeamBytesDigest([]byte(sourceBody))})
	envelope.ToolsCapabilities = commandTestContractJSON(t, map[string]any{"tools": []string{"read_file", TeamCommandTestTool}, "cancel": true,
		"command_test": teamCommandTestCapability{Schema: "team-command-test-capability/v1", RunnerProfile: dto.TeamCommandTestProfile, Runtime: original.Runtime, Budget: TeamCommandTestBudgetV1()}})
	var err error
	envelope.CapabilitiesDigest, err = TeamJSONDigest(envelope.ToolsCapabilities)
	require.NoError(t, err)
	envelope.BaseContextReceiptID, envelope.BaseDigest, envelope.IdempotencyKey = receipt.SnapshotID, receipt.Digest, "command-acceptance-context"
	envelope.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: receipt.SnapshotID}
	receipt, err = contexts.Submit(ctx, owner, encodeTeamContext(t, envelope))
	require.NoError(t, err)
	started, _ := startTeamRun(t, s, owner, receipt)
	plan := simpleTeamPlan(receipt.SnapshotID)
	source := &plan.Tasks[0]
	source.ActivityKind, source.AllowedTools, source.WritePaths, source.MaxModelSteps = "discovery", []string{"read_file"}, nil, 2
	source.AcceptanceIDs, source.AcceptanceCriteria = []string{"function"}, []string{"The acknowledged source passes the entire frozen command specification"}
	source.InputRefs = append(source.InputRefs, "file:"+original.Source.Path)
	review := &plan.Tasks[1]
	review.ActivityKind, review.AllowedTools, review.MaxModelSteps = "verification", []string{TeamCommandTestTool}, 3
	review.AcceptanceIDs, review.AcceptanceCriteria = []string{"review-complete"}, []string{"All independent frozen command cases passed"}
	review.InputRefs = append(review.InputRefs, original.Spec.InputRef, "file:"+original.Source.Path)
	review.InputBindings = []dto.TeamPlannedInputBinding{{Key: "source_code", Ref: "task:code"}, {Key: "command_test_spec", Ref: original.Spec.InputRef}, {Key: "command_test_entry", Ref: "file:" + original.Source.Path}}
	for _, key := range []string{"requirements", "candidate_artifacts", "verification_environment", "self_test_results"} {
		review.InputBindings = append(review.InputBindings, dto.TeamPlannedInputBinding{Key: key, Ref: original.Spec.InputRef})
	}
	review.CommandAcceptanceRules = []dto.TeamCommandAcceptanceRule{{AcceptanceID: "review-complete", Kind: TeamCommandTestTool, SpecRef: original.Spec.InputRef,
		SpecSHA256: original.Spec.SHA256, SourceAcceptanceID: "function", CaseIDs: []string{"normal", "unicode"}}}
	plan.Tasks = append(plan.Tasks, dto.TeamPlannedTask{TaskKey: "final", RoleKey: model.TeamRoleAssistant, Goal: "Review independent command evidence without re-executing it", ActivityKind: "discovery",
		InputRefs: []string{"task:test"}, InputBindings: []dto.TeamPlannedInputBinding{{Key: "project_state", Ref: "task:test"}}, Dependencies: []string{"test"},
		AcceptanceIDs: []string{"final-audit"}, AcceptanceCriteria: []string{"Preserve the independent review and original observation"}, MaxModelSteps: 2})
	candidate, err := s.ProposePlan(ctx, owner, started.RunID, started.Version, plan)
	require.NoError(t, err)
	commitTeamRoleCandidate(t, s, contexts, owner, candidate)
	var run model.TeamRun
	var sourceTask, reviewTask, finalTask model.TeamTask
	require.NoError(t, s.DB.First(&run, "id = ?", started.RunID).Error)
	for key, target := range map[string]*model.TeamTask{"code": &sourceTask, "test": &reviewTask, "final": &finalTask} {
		require.NoError(t, s.DB.Where("run_id = ? AND task_key = ?", run.ID, key).First(target).Error)
	}
	bundle, err := s.PrepareRoleBundleFromPlan(ctx, owner, run.ID, sourceTask.ID, "command-source", time.Now().Unix()+600)
	require.NoError(t, err)
	grant, err := s.IssueGrant(ctx, owner, run.ID, sourceTask.ID, run.ClientInstanceID)
	require.NoError(t, err)
	sourceOp, err := s.AdmitToolOperation(ctx, owner, grant.GrantID, grant.Token, grant.ClientInstanceID, "source-read", "read_file", commandTestContractJSON(t, map[string]string{"path": original.Source.Path}))
	require.NoError(t, err)
	raw := commandTestContractJSON(t, map[string]any{"success": true, "artifacts": []map[string]string{{"path": original.Source.Path, "digest": TeamBytesDigest([]byte(sourceBody)), "state": "completed"}}})
	require.NoError(t, s.RecordToolResult(ctx, owner, sourceOp.ID, grant.ClientInstanceID, raw, "completed"))
	require.NoError(t, s.DB.First(sourceOp, "id = ?", sourceOp.ID).Error)
	report := dto.TeamRoleResult{SchemaVersion: 1, TaskID: sourceTask.ID, RoleKey: sourceTask.RoleKey, ContractVersion: bundle.Contract.ContractVersion, InputSnapshotID: bundle.InputSnapshotID,
		ActivityKind: bundle.ActivityKind, Outcome: "delivered", Summary: "Original source read; independent command verification remains pending", NextRecipient: model.TeamRoleRegressionTesting,
		Deliverables: []dto.TeamRoleDeliverable{{ArtifactRef: "artifact:" + sourceOp.ID + ":" + original.Source.Path, Digest: TeamBytesDigest([]byte(sourceBody)), Status: "draft", AcceptanceIDs: []string{"function"}}},
		Evidence:     []dto.TeamRoleEvidence{{Source: "tool_journal", Version: sourceOp.ResultDigest, ActualResultRef: "operation:" + sourceOp.ID}}}
	raw = commandTestContractJSON(t, report)
	step := teamCompletedJSONStep(t, s, owner, grant, "source-report", raw)
	candidate, err = s.SubmitRoleResult(ctx, owner, run.ID, TeamRoleSubmitRequest{GrantID: grant.GrantID, GrantToken: grant.Token, ClientInstanceID: grant.ClientInstanceID, ModelStepID: step.ID, Result: raw})
	require.NoError(t, err)
	commitTeamRoleCandidate(t, s, contexts, owner, candidate)
	runtimeValidUntil := time.Now().Add(10 * time.Minute).UnixMilli()
	s.commandTestRuntime = func(_ context.Context, scope teamCommandTestRuntimeScope) (*teamCommandTestRuntimeRegistration, error) {
		return &teamCommandTestRuntimeRegistration{Scope: scope, Runtime: original.Runtime, ValidUntilMS: runtimeValidUntil}, nil
	}
	bundle, err = s.PrepareRoleBundleFromPlan(ctx, owner, run.ID, reviewTask.ID, "command-review", time.Now().Unix()+600)
	require.NoError(t, err)
	require.Equal(t, plan.Tasks[1].CommandAcceptanceRules, bundle.CommandAcceptanceRules)
	grant, err = s.IssueGrant(ctx, owner, run.ID, reviewTask.ID, run.ClientInstanceID)
	require.NoError(t, err)
	var submission model.TeamRoleSubmission
	require.NoError(t, s.DB.First(&submission, "task_id = ?", sourceTask.ID).Error)
	args := dto.TeamCommandTestArgs{SpecPath: original.Spec.Path, SpecSHA256: original.Spec.SHA256, SubmissionID: submission.ID}
	for _, input := range bundle.Inputs {
		if input.Key == "command_test_policy_"+input.Digest {
			args.PolicyDigest = input.Digest
		}
	}
	require.NotEmpty(t, args.PolicyDigest)
	op, err := s.AdmitToolOperation(ctx, owner, grant.GrantID, grant.Token, grant.ClientInstanceID, TeamBytesDigest([]byte("command-review")), TeamCommandTestTool, commandTestContractJSON(t, args))
	require.NoError(t, err)
	start, err := s.BeginToolOperation(ctx, owner, run.ID, dto.TeamToolOperationBeginRequest{OperationID: op.ID, GrantID: grant.GrantID, GrantToken: grant.Token,
		ClientInstanceID: grant.ClientInstanceID, RequestDigest: op.RequestDigest, BindingDigest: op.VerificationBindingDigest})
	require.NoError(t, err)
	observations := commandAdmissionObservedFacts(t, *op, "pass", start.StartedAtMs)
	require.NoError(t, s.RecordToolResult(ctx, owner, op.ID, grant.ClientInstanceID, commandTestContractJSON(t, map[string]any{"success": true, "facts": observations}), "completed"))
	require.NoError(t, s.DB.First(op, "id = ?", op.ID).Error)
	reviewTeamRoleFixture(t, s, owner, grant, sourceTask.ID, op.ID, "source-accept")
	report = dto.TeamRoleResult{SchemaVersion: 1, TaskID: reviewTask.ID, RoleKey: reviewTask.RoleKey, ContractVersion: bundle.Contract.ContractVersion, InputSnapshotID: bundle.InputSnapshotID,
		ActivityKind: bundle.ActivityKind, Outcome: "delivered", Summary: "All fixed-profile cases observed passing", NextRecipient: model.TeamRoleAssistant,
		Evidence:    []dto.TeamRoleEvidence{{Source: "tool_journal", Version: op.ResultDigest, ActualResultRef: "operation:" + op.ID}},
		TestResults: []dto.TeamRoleTestResult{{AcceptanceID: "review-complete", Status: "pass", EvidenceRef: "operation:" + op.ID}}}
	raw = commandTestContractJSON(t, report)
	step = teamCompletedJSONStep(t, s, owner, grant, "review-report", raw)
	candidate, err = s.SubmitRoleResult(ctx, owner, run.ID, TeamRoleSubmitRequest{GrantID: grant.GrantID, GrantToken: grant.Token, ClientInstanceID: grant.ClientInstanceID, ModelStepID: step.ID, Result: raw})
	require.NoError(t, err)
	commitTeamRoleCandidate(t, s, contexts, owner, candidate)
	for _, field := range []string{"task_id", "run_id", "result_digest"} {
		t.Run("reject_dependency_"+field, func(t *testing.T) {
			before := map[string]string{"task_id": op.TaskID, "run_id": op.RunID, "result_digest": op.ResultDigest}[field]
			require.NoError(t, s.DB.Model(&model.TeamToolOperation{}).Where("id = ?", op.ID).Update(field, TeamBytesDigest([]byte("foreign"))).Error)
			_, dependencyErr := s.PrepareRoleBundleFromPlan(ctx, owner, run.ID, finalTask.ID, "invalid-assistant-audit", time.Now().Unix()+600)
			require.NoError(t, s.DB.Model(&model.TeamToolOperation{}).Where("id = ?", op.ID).Update(field, before).Error)
			require.Error(t, dependencyErr)
		})
	}
	_, err = s.PrepareRoleBundleFromPlan(ctx, owner, run.ID, finalTask.ID, "assistant-audit", time.Now().Unix()+600)
	require.NoError(t, err)
	finalGrant, err := s.IssueGrant(ctx, owner, run.ID, finalTask.ID, run.ClientInstanceID)
	require.NoError(t, err)
	reviewTeamRoleFixture(t, s, owner, finalGrant, reviewTask.ID, op.ID, "assistant-accept")
	require.NoError(t, s.DB.First(&sourceTask, "id = ?", sourceTask.ID).Error)
	require.NoError(t, s.DB.First(&reviewTask, "id = ?", reviewTask.ID).Error)
	assert.Equal(t, "succeeded", sourceTask.State)
	assert.Equal(t, "succeeded", reviewTask.State)
	var retained model.TeamToolOperation
	require.NoError(t, s.DB.First(&retained, "id = ?", op.ID).Error)
	assert.Equal(t, op.ResultJSON, retained.ResultJSON)
	assert.Equal(t, op.ResultDigest, retained.ResultDigest)
	assert.Equal(t, op.VerificationBindingJSON, retained.VerificationBindingJSON)
	var commands, assistantCommands int64
	require.NoError(t, s.DB.Model(&model.TeamToolOperation{}).Where("run_id = ? AND tool_name = ?", run.ID, TeamCommandTestTool).Count(&commands).Error)
	require.NoError(t, s.DB.Model(&model.TeamToolOperation{}).Where("task_id = ?", finalTask.ID).Count(&assistantCommands).Error)
	assert.EqualValues(t, 1, commands)
	assert.Zero(t, assistantCommands, "the assistant audits the same receipt without repeating the command")
	current, err := s.Read(ctx, owner, run.ID)
	require.NoError(t, err)
	assert.Equal(t, "running", current.State, "assistant review is not the final project handoff ACK")
}

func commandReviewerRule(f commandAdmissionFixture) dto.TeamCommandAcceptanceRule {
	return dto.TeamCommandAcceptanceRule{AcceptanceID: "review-complete", Kind: TeamCommandTestTool, SpecRef: f.binding.Spec.InputRef,
		SpecSHA256: f.binding.Spec.SHA256, SourceAcceptanceID: "function", CaseIDs: []string{"normal", "unicode"}}
}

// Existing synthetic native observations exercise the real admission/start/
// result/receipt and handoff services. This is not a paid model or native run.
func completedCommandReview(t *testing.T, explicit bool, outcome string) (commandAdmissionFixture, *TeamRoleBundle, model.TeamToolOperation) {
	t.Helper()
	f := newCommandAdmissionFixture(t)
	if explicit {
		f.plan.CommandAcceptanceRules = []dto.TeamCommandAcceptanceRule{commandReviewerRule(f)}
		require.NoError(t, f.s.DB.Model(&model.TeamTask{}).Where("id = ?", f.op.TaskID).Update("specification", model.TeamDocument(commandTestContractJSON(t, f.plan))).Error)
	}
	bundle, args := f.freeze(t)
	op, err := f.admit("review-projection", args)
	require.NoError(t, err)
	start, err := f.begin(*op)
	require.NoError(t, err)
	facts := commandAdmissionObservedFacts(t, *op, outcome, start.StartedAtMs)
	state := "completed"
	if outcome == "unknown" {
		state = "unknown"
	}
	raw := commandTestContractJSON(t, map[string]any{"success": outcome != "unknown", "facts": facts})
	require.NoError(t, f.s.RecordToolResult(context.Background(), f.owner, op.ID, f.run.ClientInstanceID, raw, state))
	require.NoError(t, f.s.DB.First(op, "id = ?", op.ID).Error)
	return f, bundle, *op
}

func TestTeamCommandAcceptanceTwoTaskHandoff(t *testing.T) {
	f, bundle, op := completedCommandReview(t, true, "pass")
	ctx := context.Background()
	var task model.TeamTask
	require.NoError(t, f.s.DB.First(&task, "id = ?", op.TaskID).Error)
	facts, err := teamRoleFacts(f.s.DB, task, *bundle)
	require.NoError(t, err)
	require.Len(t, facts, 1)
	assert.Equal(t, "pass", facts[0].TestOutcome)
	assert.Equal(t, []string{"review-complete"}, facts[0].AcceptanceIDs)
	sourceFact, err := teamCommandTestFactForTarget(f.s.DB, facts[0], f.source.ID)
	require.NoError(t, err)
	assert.Equal(t, []string{"function"}, sourceFact.AcceptanceIDs)
	finalReviewFact, err := teamCommandTestFactForTarget(f.s.DB, sourceFact, task.ID)
	require.NoError(t, err)
	assert.Equal(t, []string{"review-complete"}, finalReviewFact.AcceptanceIDs)
	unrelated, err := teamCommandTestFactForTarget(f.s.DB, facts[0], common.GetUUID())
	require.NoError(t, err)
	assert.Empty(t, unrelated.AcceptanceIDs)
	assert.Empty(t, unrelated.TestOutcome)
	grant := &dto.TeamExecutionGrant{GrantID: op.GrantID, Token: "review-fixture", ClientInstanceID: f.run.ClientInstanceID, Model: task.Model, ReasoningEffort: task.ReasoningEffort}
	decision := TeamReviewDecision{SubmissionID: f.submission.ID, ResultDigest: f.submission.ResultDigest, Decision: "accept", EvidenceRefs: []string{facts[0].Ref}, Reason: "All original source cases were verified"}
	raw := commandTestContractJSON(t, decision)
	step := teamCompletedJSONStep(t, f.s, f.owner, grant, "command-source-review", raw)
	require.NoError(t, f.s.AcceptRoleReview(ctx, f.owner, f.run.ID, task.ID, step.ID, raw))
	report := dto.TeamRoleResult{SchemaVersion: 1, TaskID: task.ID, RoleKey: task.RoleKey, ContractVersion: bundle.Contract.ContractVersion, InputSnapshotID: bundle.InputSnapshotID,
		ActivityKind: bundle.ActivityKind, Outcome: "delivered", Summary: "Recorded independent fixed-profile results", NextRecipient: model.TeamRoleAssistant,
		Evidence:    []dto.TeamRoleEvidence{{Source: facts[0].Source, Version: op.ResultDigest, ActualResultRef: facts[0].Ref}},
		TestResults: []dto.TeamRoleTestResult{{AcceptanceID: "review-complete", Status: "pass", EvidenceRef: facts[0].Ref}}}
	bad := report
	bad.TestResults = []dto.TeamRoleTestResult{{AcceptanceID: "function", Status: "pass", EvidenceRef: facts[0].Ref}}
	_, err = ValidateTeamRoleResult(*bundle, bad, facts)
	require.Error(t, err, "source criteria cannot stand in for the reviewer's own criteria")
	raw = commandTestContractJSON(t, report)
	step = teamCompletedJSONStep(t, f.s, f.owner, grant, "command-review-report", raw)
	candidate, err := f.s.SubmitRoleResult(ctx, f.owner, f.run.ID, TeamRoleSubmitRequest{GrantID: grant.GrantID, GrantToken: grant.Token, ClientInstanceID: grant.ClientInstanceID, ModelStepID: step.ID, Result: raw})
	require.NoError(t, err)
	assert.NotEmpty(t, candidate.ID)
	var retained model.TeamToolOperation
	require.NoError(t, f.s.DB.First(&retained, "id = ?", op.ID).Error)
	assert.Equal(t, op.ResultJSON, retained.ResultJSON)
	assert.Equal(t, op.VerificationBindingJSON, retained.VerificationBindingJSON)
	assert.Equal(t, op.ResultDigest, retained.ResultDigest)
	var run model.TeamRun
	require.NoError(t, f.s.DB.First(&run, "id = ?", f.run.ID).Error)
	assert.NotEqual(t, "completed", run.State)
}

func TestTeamCommandAcceptanceLegacyAndFailedResults(t *testing.T) {
	for _, tc := range []struct {
		name, outcome string
		explicit      bool
	}{{"legacy", "pass", false}, {"failed", "fail", true}, {"unknown", "unknown", true}} {
		t.Run(tc.name, func(t *testing.T) {
			f, bundle, op := completedCommandReview(t, tc.explicit, tc.outcome)
			status, ids, err := deriveTeamCommandTestAcceptance(f.s.DB, op, op.TaskID)
			require.NoError(t, err)
			if !tc.explicit || tc.outcome == "unknown" {
				assert.Empty(t, status)
				assert.Empty(t, ids)
			} else {
				assert.Equal(t, "fail", status)
				assert.Equal(t, []string{"review-complete"}, ids)
			}
			if !tc.explicit {
				assert.NotContains(t, string(commandTestContractJSON(t, bundle)), "command_acceptance_rules")
				status, ids, err = deriveTeamCommandTestAcceptance(f.s.DB, op, f.source.ID)
				require.NoError(t, err)
				assert.Equal(t, "pass", status)
				assert.Equal(t, []string{"function"}, ids)
			}
		})
	}
}

func TestTeamCommandAcceptanceRejectsRuleDriftAndForeignJournal(t *testing.T) {
	for _, change := range []string{"post-freeze-rule", "post-freeze-bundle", "owner", "session", "workspace", "worker", "top-level-claim", "missing-case"} {
		t.Run(change, func(t *testing.T) {
			f, bundle, op := completedCommandReview(t, true, "pass")
			switch change {
			case "post-freeze-rule":
				f.plan.CommandAcceptanceRules[0].CaseIDs = []string{"normal"}
				require.NoError(t, f.s.DB.Model(&model.TeamTask{}).Where("id = ?", op.TaskID).Update("specification", model.TeamDocument(commandTestContractJSON(t, f.plan))).Error)
			case "post-freeze-bundle":
				bundle.CommandAcceptanceRules[0].CaseIDs = []string{"normal"}
				bundle.Digest = ""
				bundle.Digest, _ = TeamJSONDigest(commandTestContractJSON(t, bundle))
				require.NoError(t, f.s.DB.Model(&model.TeamRoleBundleRecord{}).Where("task_id = ?", op.TaskID).Updates(map[string]any{"content": model.TeamDocument(commandTestContractJSON(t, bundle)), "digest": bundle.Digest}).Error)
			case "owner", "session", "workspace":
				field := map[string]string{"owner": "owner_key", "session": "session_id", "workspace": "workspace_id"}[change]
				require.NoError(t, f.s.DB.Model(&f.run).Update(field, "foreign").Error)
			case "worker":
				require.NoError(t, f.s.DB.Model(&model.TeamTask{}).Where("id = ?", op.TaskID).Update("worker_epoch", f.run.WorkerEpoch+1).Error)
			case "top-level-claim", "missing-case":
				var result map[string]any
				require.NoError(t, common.Unmarshal([]byte(op.ResultJSON), &result))
				if change == "top-level-claim" {
					result["test_outcome"], result["acceptance_ids"] = "pass", []string{"review-complete"}
				} else {
					result["facts"].(map[string]any)["cases"] = []any{}
				}
				op.ResultJSON = model.TeamDocument(commandTestContractJSON(t, result))
				op.ResultDigest, _ = TeamJSONDigest([]byte(op.ResultJSON))
			}
			_, _, err := deriveTeamCommandTestAcceptance(f.s.DB, op, op.TaskID)
			require.Error(t, err)
		})
	}
}

func TestTeamCommandAcceptancePlanRejectsPartialOrUnboundCoverage(t *testing.T) {
	binding, _ := commandTestContractFixture(t)
	rule := dto.TeamCommandAcceptanceRule{AcceptanceID: "review", Kind: TeamCommandTestTool, SpecRef: binding.Spec.InputRef, SpecSHA256: binding.Spec.SHA256, SourceAcceptanceID: "function", CaseIDs: []string{"normal", "unicode"}}
	plan := dto.TeamPlannedTask{AllowedTools: []string{TeamCommandTestTool}, AcceptanceIDs: []string{"review"}, InputRefs: []string{binding.Spec.InputRef}, InputBindings: []dto.TeamPlannedInputBinding{{Key: "command_test_spec", Ref: binding.Spec.InputRef}}, CommandAcceptanceRules: []dto.TeamCommandAcceptanceRule{rule}}
	envelope := dto.TeamContextEnvelope{FileContext: []dto.TeamContextFile{{Path: binding.Spec.Path, State: "loaded", Body: binding.Spec.Body, Digest: binding.Spec.SHA256}}}
	require.NoError(t, validateTeamCommandAcceptancePlan(plan, envelope))
	require.NoError(t, validateTeamCommandAcceptancePlan(dto.TeamPlannedTask{}, dto.TeamContextEnvelope{}))
	for _, change := range []string{"subset", "duplicate-case", "unknown-coverage", "sha", "ref", "duplicate-rule", "foreign-id", "no-tool", "missing-binding", "duplicate-file", "unloaded", "bytes", "cross-verifier"} {
		t.Run(change, func(t *testing.T) {
			var p dto.TeamPlannedTask
			var e dto.TeamContextEnvelope
			require.NoError(t, common.Unmarshal(commandTestContractJSON(t, plan), &p))
			require.NoError(t, common.Unmarshal(commandTestContractJSON(t, envelope), &e))
			switch change {
			case "subset":
				p.CommandAcceptanceRules[0].CaseIDs = []string{"normal"}
			case "duplicate-case":
				p.CommandAcceptanceRules[0].CaseIDs = []string{"normal", "normal", "unicode"}
			case "unknown-coverage":
				p.CommandAcceptanceRules[0].SourceAcceptanceID = "other"
			case "sha":
				p.CommandAcceptanceRules[0].SpecSHA256 = TeamBytesDigest([]byte("other"))
			case "ref":
				p.CommandAcceptanceRules[0].SpecRef = "file:other.json"
			case "duplicate-rule":
				p.CommandAcceptanceRules = append(p.CommandAcceptanceRules, rule)
			case "foreign-id":
				p.CommandAcceptanceRules[0].AcceptanceID = "function"
			case "no-tool":
				p.AllowedTools = nil
			case "missing-binding":
				p.InputBindings = nil
			case "duplicate-file":
				e.FileContext = append(e.FileContext, e.FileContext[0])
			case "unloaded":
				e.FileContext[0].State = "missing"
			case "bytes":
				e.FileContext[0].Body += " "
			case "cross-verifier":
				p.FileAcceptanceRules = []dto.TeamFileAcceptanceRule{{AcceptanceID: "review"}}
			}
			require.Error(t, validateTeamCommandAcceptancePlan(p, e))
		})
	}
}
