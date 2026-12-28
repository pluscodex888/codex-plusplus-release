package service

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type smallDesignFixture struct {
	s                TeamRunService
	contexts         TeamContextService
	owner            TeamOwner
	run              model.TeamRun
	source, receiver model.TeamTask
	grant            *dto.TeamExecutionGrant
	bundle           *TeamRoleBundle
	ops              []model.TeamToolOperation
	result           dto.TeamRoleResult
	candidate        *model.TeamHandoffCandidate
}

func smallDesignPlan(receipt string, other bool) dto.TeamPlan {
	plan := dto.TeamPlan{Version: 1, Action: "create", Summary: "Assistant maintains the design; the implementer receives it before independently tested work", ObjectivesUpdate: &dto.TeamObjectivesUpdate{Mode: "initialize", LongTerm: "Deliver the bounded requested change", MidTerm: "Implement the documented requirements", ShortTerm: "Maintain the actual design bodies"}}
	plan.Tasks = []dto.TeamPlannedTask{
		{TaskKey: "design", RoleKey: model.TeamRoleAssistant, Purpose: teamDesignDocumentPurpose, ActivityKind: "draft", Goal: "Write the two canonical design bodies", InputRefs: []string{"context:" + receipt}, InputBindings: []dto.TeamPlannedInputBinding{{Key: "requirements", Ref: "context:" + receipt}}, WritePaths: []string{"business-design.md", "technical-design.md"}, AllowedTools: []string{"write_file", "create_file", "read_file"}, AcceptanceIDs: []string{"design-body"}, AcceptanceCriteria: []string{"The bodies describe the actual bounded requirements and implementation"}, MaxModelSteps: 2},
		{TaskKey: "code", RoleKey: model.TeamRoleMainProgram, ActivityKind: "implementation", Goal: "Receive the design and implement", InputRefs: []string{"task:design", "file:README.md"}, InputBindings: []dto.TeamPlannedInputBinding{{Key: "accepted_design", Ref: "task:design"}, {Key: "source_code", Ref: "file:README.md"}}, Dependencies: []string{"design"}, WritePaths: []string{"result.md"}, AllowedTools: []string{"write_file", "read_file", "exec"}, AcceptanceIDs: []string{"accept1"}, AcceptanceCriteria: []string{"The implementation is independently verified"}, MaxModelSteps: 4},
		{TaskKey: "test", RoleKey: model.TeamRoleRegressionTesting, ActivityKind: "verification", Goal: "Independently verify actual implementation", InputRefs: []string{"task:code", "context:" + receipt, "file:README.md"}, InputBindings: []dto.TeamPlannedInputBinding{{Key: "candidate_artifacts", Ref: "task:code"}, {Key: "requirements", Ref: "context:" + receipt}, {Key: "self_test_results", Ref: "task:code"}, {Key: "verification_environment", Ref: "file:README.md"}}, Dependencies: []string{"code"}, AllowedTools: []string{"exec"}, AcceptanceIDs: []string{"accept1"}, AcceptanceCriteria: []string{"Record independent actual tests"}, MaxModelSteps: 3},
		{TaskKey: "final", RoleKey: model.TeamRoleAssistant, ActivityKind: "handoff", Goal: "Receive independent verification without replacing it", InputRefs: []string{"task:test"}, InputBindings: []dto.TeamPlannedInputBinding{{Key: "project_state", Ref: "task:test"}}, Dependencies: []string{"test"}, AcceptanceIDs: []string{"accept1"}, AcceptanceCriteria: []string{"All actual deliveries and obligations are closed"}, MaxModelSteps: 1},
	}
	if other {
		plan.Tasks = append(plan.Tasks, dto.TeamPlannedTask{TaskKey: "other", RoleKey: model.TeamRoleMainProgram, ActivityKind: "draft", Goal: "A separate consumer cannot take over document intake", InputRefs: []string{"task:design"}, InputBindings: []dto.TeamPlannedInputBinding{{Key: "requirements", Ref: "task:design"}}, Dependencies: []string{"design"}, AllowedTools: []string{"write_file"}, WritePaths: []string{"other.md"}, AcceptanceIDs: []string{"accept1"}, AcceptanceCriteria: []string{"Keep the separate bounded output"}, MaxModelSteps: 1})
		plan.Tasks[2].Dependencies = append(plan.Tasks[2].Dependencies, "other")
	}
	return plan
}

func newSmallDesignFixture(t *testing.T, other bool, configure ...func(*dto.TeamPlan)) *smallDesignFixture {
	t.Helper()
	ctx := context.Background()
	s, contexts, owner, e, initial := teamRunFixture(t)
	e.ToolsCapabilities = mustImageEvidenceJSON(t, map[string]any{"tools": []string{"write_file", "create_file", "read_file", "exec"}})
	e.CapabilitiesDigest, _ = TeamJSONDigest(e.ToolsCapabilities)
	e.FileContext = []dto.TeamContextFile{{Path: "README.md", Scope: "project", State: "loaded", Body: "Bounded project", Digest: TeamBytesDigest([]byte("Bounded project"))}}
	e.BaseContextReceiptID, e.BaseDigest, e.IdempotencyKey = initial.SnapshotID, initial.Digest, "small-design-input"
	e.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: initial.SnapshotID}
	receipt, err := contexts.Submit(ctx, owner, encodeTeamContext(t, e))
	require.NoError(t, err)
	accepted, err := s.Start(ctx, owner, dto.TeamStartRequest{Model: "team:11", ContextReceiptID: receipt.SnapshotID, ClientTurnID: "turn1", IdempotencyKey: "design-start", Input: json.RawMessage(`"Document then implement and independently test"`), MaxModelSteps: 12, MaxCostQuota: 10000})
	require.NoError(t, err)
	plan := smallDesignPlan(receipt.SnapshotID, other)
	for _, apply := range configure {
		apply(&plan)
	}
	require.Error(t, ValidateTeamPlanClosure(plan), "the old pure API has no trusted scope and stays strict")
	require.NoError(t, s.ValidatePlanClosure(ctx, owner, accepted.RunID, plan))
	candidate, err := s.ProposePlan(ctx, owner, accepted.RunID, accepted.Version, plan)
	require.NoError(t, err)
	local := objectiveCandidateEnvelope(t, contexts, owner, candidate)
	committed, err := contexts.Submit(ctx, owner, encodeTeamContext(t, local))
	require.NoError(t, err)
	require.NoError(t, s.AcceptPlan(ctx, owner, accepted.RunID, candidate.ID, candidate.CommitID, committed.SnapshotID))
	f := &smallDesignFixture{s: s, contexts: contexts, owner: owner}
	require.NoError(t, s.DB.First(&f.run, "id = ?", accepted.RunID).Error)
	require.NoError(t, s.DB.First(&f.source, "run_id = ? AND task_key = ?", f.run.ID, "design").Error)
	require.NoError(t, s.DB.First(&f.receiver, "run_id = ? AND task_key = ?", f.run.ID, "code").Error)
	assert.Equal(t, model.TeamRoleMainProgram, f.source.AcceptanceOwner)
	var gaps []model.TeamGap
	require.NoError(t, s.DB.Where("run_id = ? AND state = ?", f.run.ID, "open").Find(&gaps).Error)
	require.Len(t, gaps, 2)
	for _, gap := range gaps {
		require.Equal(t, f.source.ID, gap.ResolutionTaskID)
	}
	coordinated, err := s.ReplanForOpenGaps(ctx, owner, f.run.ID)
	require.NoError(t, err)
	require.Equal(t, "resolution_in_progress", coordinated.Reason)
	f.bundle, err = s.PrepareRoleBundleFromPlan(ctx, owner, f.run.ID, f.source.ID, "design-quote", time.Now().Unix()+600)
	require.NoError(t, err)
	f.grant, err = s.IssueGrant(ctx, owner, f.run.ID, f.source.ID, "client1")
	require.NoError(t, err)
	return f
}

func (f *smallDesignFixture) writeDocuments(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	f.result = dto.TeamRoleResult{SchemaVersion: 1, TaskID: f.source.ID, RoleKey: f.source.RoleKey, ContractVersion: model.TeamRoleContractVersion, InputSnapshotID: f.bundle.InputSnapshotID, ActivityKind: "draft", Outcome: "delivered", Summary: "Actual design bodies written; not yet semantically received", NextRecipient: model.TeamRoleMainProgram}
	for i, path := range []string{"business-design.md", "technical-design.md"} {
		body := "# " + path + "\nActual bounded design: preserve requirements and independently test the implementation.\n"
		tool := "write_file"
		if i == 1 {
			tool = "create_file"
		}
		op, err := f.s.AdmitToolOperation(ctx, f.owner, f.grant.GrantID, f.grant.Token, "client1", "write-"+path, tool, mustImageEvidenceJSON(t, map[string]any{"path": path, "content": body}))
		require.NoError(t, err)
		require.NotNil(t, op.RequestJSON)
		var result []byte
		if tool == "write_file" {
			result = mustImageEvidenceJSON(t, map[string]any{"success": true, "exit_code": 0, "contentItems": []any{}, "artifacts": []any{map[string]any{"path": path, "digest": TeamBytesDigest([]byte(body)), "state": "completed"}}})
		} else {
			result = mustImageEvidenceJSON(t, map[string]any{"creation": map[string]any{"path": path, "kind": "file", "created": true, "sha256": TeamBytesDigest([]byte(body)), "bytes": len(body)}})
		}
		require.NoError(t, f.s.RecordToolResult(ctx, f.owner, op.ID, "client1", result, "completed"))
		require.NoError(t, f.s.DB.First(op, "id = ?", op.ID).Error)
		f.ops = append(f.ops, *op)
		f.result.Deliverables = append(f.result.Deliverables, dto.TeamRoleDeliverable{ArtifactRef: "artifact:" + op.ID + ":" + path, Digest: TeamBytesDigest([]byte(body)), Status: "draft", AcceptanceIDs: f.bundle.AcceptanceIDs})
		f.result.Evidence = append(f.result.Evidence, dto.TeamRoleEvidence{Source: "tool_journal", Version: op.ResultDigest, ActualResultRef: "operation:" + op.ID})
	}
}

func (f *smallDesignFixture) deliver(t *testing.T) {
	t.Helper()
	f.writeDocuments(t)
	ctx := context.Background()
	raw := mustImageEvidenceJSON(t, f.result)
	step := teamCompletedJSONStep(t, f.s, f.owner, f.grant, "design-result", raw)
	var err error
	f.candidate, err = f.s.SubmitRoleResult(ctx, f.owner, f.run.ID, TeamRoleSubmitRequest{GrantID: f.grant.GrantID, GrantToken: f.grant.Token, ClientInstanceID: "client1", ModelStepID: step.ID, Result: raw})
	require.NoError(t, err)
}

func (f *smallDesignFixture) ackEnvelope(t *testing.T) dto.TeamContextEnvelope {
	t.Helper()
	e := objectiveCandidateEnvelope(t, f.contexts, f.owner, f.candidate)
	for _, op := range f.ops {
		var request teamContextOutputWrite
		require.NoError(t, common.Unmarshal([]byte(*op.RequestJSON), &request))
		for i := range e.FileContext {
			if e.FileContext[i].Path == request.Path {
				e.FileContext[i].State = "loaded"
				e.FileContext[i].Body = *request.Content
				e.FileContext[i].Digest = TeamBytesDigest([]byte(*request.Content))
			}
		}
	}
	return e
}

func (f *smallDesignFixture) ack(t *testing.T) (*dto.TeamExecutionGrant, *TeamRoleBundle) {
	t.Helper()
	ctx := context.Background()
	r, err := f.contexts.Submit(ctx, f.owner, encodeTeamContext(t, f.ackEnvelope(t)))
	require.NoError(t, err)
	require.NoError(t, f.s.AcceptHandoff(ctx, f.owner, f.run.ID, f.candidate.ID, f.candidate.CommitID, r.SnapshotID))
	require.NoError(t, f.s.DB.First(&f.source, "id = ?", f.source.ID).Error)
	require.Equal(t, "handed_off", f.source.State)
	require.NoError(t, f.s.DB.First(&f.receiver, "id = ?", f.receiver.ID).Error)
	require.Equal(t, "ready", f.receiver.State)
	bundle, err := f.s.PrepareRoleBundleFromPlan(ctx, f.owner, f.run.ID, f.receiver.ID, "receive-design-quote", time.Now().Unix()+600)
	require.NoError(t, err)
	require.True(t, bundle.Ready)
	var docs int
	for _, input := range bundle.Inputs {
		if strings.HasPrefix(input.Key, "design_document_") {
			docs++
			require.Contains(t, input.Body, "Actual bounded design")
			require.Equal(t, TeamBytesDigest([]byte(input.Body)), input.Digest)
		}
	}
	require.Equal(t, 2, docs)
	require.Len(t, bundle.ReviewTargets, 1)
	grant, err := f.s.IssueGrant(ctx, f.owner, f.run.ID, f.receiver.ID, "client1")
	require.NoError(t, err)
	return grant, bundle
}

func (f *smallDesignFixture) decision(t *testing.T, grant *dto.TeamExecutionGrant, decision string) ([]byte, *model.TeamModelStep) {
	t.Helper()
	var submission model.TeamRoleSubmission
	require.NoError(t, f.s.DB.First(&submission, "task_id = ?", f.source.ID).Error)
	refs := []string{}
	for _, op := range f.ops {
		refs = append(refs, "operation:"+op.ID)
	}
	raw := mustImageEvidenceJSON(t, TeamReviewDecision{SubmissionID: submission.ID, ResultDigest: submission.ResultDigest, Decision: decision, EvidenceRefs: refs, Reason: "Receive the actual design bodies against the original requirements; no machine test claim"})
	return raw, teamCompletedJSONStep(t, f.s, f.owner, grant, "design-intake", raw)
}

func TestTeamSmallDesignActualWriteACKIntakeAndProductReview(t *testing.T) {
	f := newSmallDesignFixture(t, false)
	f.deliver(t)
	grant, bundle := f.ack(t)
	ctx := context.Background()
	for _, tool := range []string{"write_file", "exec"} {
		_, err := f.s.AdmitToolOperation(ctx, f.owner, grant.GrantID, grant.Token, "client1", "premature-"+tool, tool, []byte(`{"path":"result.md","content":"not yet"}`))
		requireTeamContextError(t, err, "team_design_acceptance_required")
	}
	var before model.TeamRun
	require.NoError(t, f.s.DB.First(&before, "id = ?", f.run.ID).Error)
	raw, step := f.decision(t, grant, "accept")
	require.NoError(t, f.s.AcceptRoleReview(ctx, f.owner, f.run.ID, f.receiver.ID, step.ID, raw))
	require.NoError(t, f.s.AcceptRoleReview(ctx, f.owner, f.run.ID, f.receiver.ID, step.ID, raw))
	require.NoError(t, f.s.DB.First(&f.receiver, "id = ?", f.receiver.ID).Error)
	require.Equal(t, "running", f.receiver.State)
	var after model.TeamRun
	require.NoError(t, f.s.DB.First(&after, "id = ?", f.run.ID).Error)
	assert.Equal(t, before.Version, after.Version)
	assert.Equal(t, before.WorkerEpoch, after.WorkerEpoch)
	assert.Equal(t, before.InputSnapshotID, after.InputSnapshotID)
	var row model.TeamRoleBundleRecord
	require.NoError(t, f.s.DB.First(&row, "task_id = ?", f.receiver.ID).Error)
	assert.Equal(t, bundle.Digest, row.Digest)
	var open int64
	require.NoError(t, f.s.DB.Model(&model.TeamGap{}).Where("run_id = ? AND state = ?", f.run.ID, "open").Count(&open).Error)
	require.Zero(t, open)
	op, err := f.s.AdmitToolOperation(ctx, f.owner, grant.GrantID, grant.Token, "client1", "implementation-write", "write_file", []byte(`{"path":"result.md","content":"actual implementation"}`))
	require.NoError(t, err)
	require.NoError(t, f.s.RecordToolResult(ctx, f.owner, op.ID, "client1", mustImageEvidenceJSON(t, map[string]any{"success": true, "exit_code": 0, "contentItems": []any{}, "artifacts": []any{map[string]any{"path": "result.md", "digest": TeamBytesDigest([]byte("actual implementation")), "state": "completed"}}}), "completed"))
	self := teamRecordedTestOperation(t, f.s, f.owner, grant, "implementation-self-test")
	result := dto.TeamRoleResult{SchemaVersion: 1, TaskID: f.receiver.ID, RoleKey: model.TeamRoleMainProgram, ContractVersion: model.TeamRoleContractVersion, InputSnapshotID: bundle.InputSnapshotID, ActivityKind: bundle.ActivityKind, Outcome: "delivered", Summary: "Actual implementation and self-test, awaiting independent verification", Evidence: []dto.TeamRoleEvidence{{Source: "tool_journal", Version: self.ResultDigest, ActualResultRef: "operation:" + self.ID}}, TestResults: []dto.TeamRoleTestResult{{AcceptanceID: "accept1", Status: "pass", EvidenceRef: "operation:" + self.ID}}, NextRecipient: model.TeamRoleRegressionTesting}
	resultRaw := mustImageEvidenceJSON(t, result)
	report := teamCompletedJSONStep(t, f.s, f.owner, grant, "implementation-report", resultRaw)
	candidate, err := f.s.SubmitRoleResult(ctx, f.owner, f.run.ID, TeamRoleSubmitRequest{GrantID: grant.GrantID, GrantToken: grant.Token, ClientInstanceID: "client1", ModelStepID: report.ID, Result: resultRaw})
	require.NoError(t, err)
	commitTeamRoleCandidate(t, f.s, f.contexts, f.owner, candidate)
	var tester model.TeamTask
	require.NoError(t, f.s.DB.First(&tester, "run_id = ? AND task_key = ?", f.run.ID, "test").Error)
	require.Equal(t, "ready", tester.State)
	_, err = f.s.PrepareRoleBundleFromPlan(ctx, f.owner, f.run.ID, tester.ID, "independent-test-quote", time.Now().Unix()+600)
	require.NoError(t, err)
	testGrant, err := f.s.IssueGrant(ctx, f.owner, f.run.ID, tester.ID, "client1")
	require.NoError(t, err)
	var submission model.TeamRoleSubmission
	require.NoError(t, f.s.DB.First(&submission, "task_id = ?", f.receiver.ID).Error)
	testOp := teamRecordedTestOperation(t, f.s, f.owner, testGrant, "actual-independent-test")
	decision := mustImageEvidenceJSON(t, TeamReviewDecision{SubmissionID: submission.ID, ResultDigest: submission.ResultDigest, Decision: "accept", EvidenceRefs: []string{"operation:" + testOp.ID}, Reason: "Independent actual verification"})
	tested := teamCompletedJSONStep(t, f.s, f.owner, testGrant, "product-review", decision)
	require.NoError(t, f.s.AcceptRoleReview(ctx, f.owner, f.run.ID, tester.ID, tested.ID, decision))
	require.NoError(t, f.s.DB.First(&f.receiver, "id = ?", f.receiver.ID).Error)
	require.Equal(t, "succeeded", f.receiver.State)
	current, err := f.s.Read(ctx, f.owner, f.run.ID)
	require.NoError(t, err)
	require.Equal(t, "running", current.State, "document intake and product acceptance do not invent a final report")
	commitTeamRoleCandidate(t, f.s, f.contexts, f.owner, completeTeamRoleFixture(t, f.s, f.owner, testGrant, testOp, "independent-test-report"))
	var final model.TeamTask
	require.NoError(t, f.s.DB.First(&final, "run_id = ? AND task_key = ?", f.run.ID, "final").Error)
	_, err = f.s.PrepareRoleBundleFromPlan(ctx, f.owner, f.run.ID, final.ID, "final-design-project-quote", time.Now().Unix()+600)
	require.NoError(t, err)
	finalGrant, err := f.s.IssueGrant(ctx, f.owner, f.run.ID, final.ID, "client1")
	require.NoError(t, err)
	_, err = f.s.ProposeProjectCompletion(ctx, f.owner, f.run.ID, final.ID, tested.ID)
	require.Error(t, err, "product review alone cannot replace final assistant acceptance")
	finalStep := reviewTeamRoleFixture(t, f.s, f.owner, finalGrant, tester.ID, testOp.ID, "final-project-acceptance")
	completion, err := f.s.ProposeProjectCompletion(ctx, f.owner, f.run.ID, final.ID, finalStep.ID)
	require.NoError(t, err)
	current, err = f.s.Read(ctx, f.owner, f.run.ID)
	require.NoError(t, err)
	require.Equal(t, "running", current.State)
	e := objectiveCandidateEnvelope(t, f.contexts, f.owner, completion)
	requireTeamContextError(t, f.s.verifyProjectCommittedHistory(ctx, f.run.ID, e.History.Items), "team_history_incomplete")
	var steps []model.TeamModelStep
	require.NoError(t, f.s.DB.Where("run_id = ? AND state = ?", f.run.ID, "completed").Order("sequence").Find(&steps).Error)
	items := []json.RawMessage{}
	for _, completed := range steps {
		var response struct {
			Output []json.RawMessage `json:"output"`
		}
		require.NoError(t, common.Unmarshal([]byte(completed.ResponseJSON), &response))
		items = append(items, response.Output...)
	}
	e.History = dto.TeamContextHistory{Mode: "delta", BaseSnapshotID: completion.BaseReceiptID, Items: items}
	committed, err := f.contexts.Submit(ctx, f.owner, encodeTeamContext(t, e))
	require.NoError(t, err)
	require.NoError(t, f.s.AcceptHandoff(ctx, f.owner, f.run.ID, completion.ID, completion.CommitID, committed.SnapshotID))
	current, err = f.s.Read(ctx, f.owner, f.run.ID)
	require.NoError(t, err)
	require.Equal(t, "completed", current.State)
}

func TestTeamSmallDesignOnlyBoundReceiverCanIntake(t *testing.T) {
	f := newSmallDesignFixture(t, true)
	f.deliver(t)
	grant, _ := f.ack(t)
	ctx := context.Background()
	var other model.TeamTask
	require.NoError(t, f.s.DB.First(&other, "run_id = ? AND task_key = ?", f.run.ID, "other").Error)
	require.Equal(t, "pending", other.State)
	require.False(t, teamTaskCanReview(f.source, other))
	targets, err := f.s.prepareReviewTargets(ctx, f.run, other)
	require.NoError(t, err)
	require.Empty(t, targets)
	_, err = f.s.IssueGrant(ctx, f.owner, f.run.ID, other.ID, "client1")
	requireTeamContextError(t, err, "team_task_not_ready")
	raw, step := f.decision(t, grant, "accept")
	require.NoError(t, f.s.AcceptRoleReview(ctx, f.owner, f.run.ID, f.receiver.ID, step.ID, raw))
	require.NoError(t, f.s.DB.First(&other, "id = ?", other.ID).Error)
	require.Equal(t, "ready", other.State, "ordinary same-role consumers can progress after the actual receiver accepts")
}

func TestTeamSmallDesignAcceptedSourceSurvivesReplan(t *testing.T) {
	f := newSmallDesignFixture(t, false)
	f.deliver(t)
	grant, _ := f.ack(t)
	ctx := context.Background()
	raw, step := f.decision(t, grant, "accept")
	require.NoError(t, f.s.AcceptRoleReview(ctx, f.owner, f.run.ID, f.receiver.ID, step.ID, raw))
	require.NoError(t, f.s.DB.First(&f.source, "id = ?", f.source.ID).Error)
	beforeBundle := model.TeamRoleBundleRecord{}
	require.NoError(t, f.s.DB.First(&beforeBundle, "task_id = ?", f.source.ID).Error)
	run, err := f.s.Read(ctx, f.owner, f.run.ID)
	require.NoError(t, err)
	base, err := f.contexts.Read(ctx, f.owner, run.InputSnapshotID)
	require.NoError(t, err)
	var e dto.TeamContextEnvelope
	require.NoError(t, common.Unmarshal([]byte(base.EnvelopeJSON), &e))
	e.BaseContextReceiptID, e.BaseDigest = base.ID, base.Digest
	e.IdempotencyKey, e.ClientTurnID = "design-reuse-context", "design-reuse-turn"
	e.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: base.ID}
	r, err := f.contexts.Submit(ctx, f.owner, encodeTeamContext(t, e))
	require.NoError(t, err)
	advanced, err := f.s.Start(ctx, f.owner, dto.TeamStartRequest{Model: "team:11", ContextReceiptID: r.SnapshotID, ClientTurnID: e.ClientTurnID, IdempotencyKey: "design-reuse-start", Input: []byte(`"Reuse the actual accepted design for the next bounded change"`), MaxModelSteps: 12, MaxCostQuota: 10000})
	require.NoError(t, err)
	require.True(t, advanced.Amendment)
	require.NoError(t, f.s.ReconcileQuiescence(ctx, f.owner, f.run.ID, "client1"))
	require.NoError(t, f.s.DB.First(&f.run, "id = ?", f.run.ID).Error)
	require.Greater(t, f.run.Version, f.source.PlanVersion)
	ref := "accepted:" + f.source.ID
	plan := dto.TeamPlan{Version: 1, Action: "continue", Summary: "Reuse accepted design without another draft or review", Tasks: []dto.TeamPlannedTask{{TaskKey: "reuse", RoleKey: model.TeamRoleMainProgram, ActivityKind: "draft", Goal: "Read original accepted bodies", InputRefs: []string{ref}, InputBindings: []dto.TeamPlannedInputBinding{{Key: "accepted_design", Ref: ref}}, AcceptanceCriteria: []string{"Keep original evidence"}, AllowedTools: []string{"read_file"}, MaxModelSteps: 1}}}
	c, err := f.s.ProposePlan(ctx, f.owner, f.run.ID, f.run.Version, plan)
	require.NoError(t, err)
	local := objectiveCandidateEnvelope(t, f.contexts, f.owner, c)
	receipt, err := f.contexts.Submit(ctx, f.owner, encodeTeamContext(t, local))
	require.NoError(t, err)
	require.NoError(t, f.s.AcceptPlan(ctx, f.owner, f.run.ID, c.ID, c.CommitID, receipt.SnapshotID))
	var consumer model.TeamTask
	require.NoError(t, f.s.DB.First(&consumer, "run_id = ? AND plan_version = ? AND task_key = ?", f.run.ID, f.run.Version, "reuse").Error)
	bundle, err := f.s.PrepareRoleBundleFromPlan(ctx, f.owner, f.run.ID, consumer.ID, "reuse-design-quote", time.Now().Unix()+600)
	require.NoError(t, err)
	documents := 0
	for _, input := range bundle.Inputs {
		if strings.HasPrefix(input.Key, "design_document_") {
			documents++
		}
	}
	require.Equal(t, 2, documents)
	require.Empty(t, bundle.ReviewTargets)
	var after model.TeamRoleBundleRecord
	require.NoError(t, f.s.DB.First(&after, "task_id = ?", f.source.ID).Error)
	require.Equal(t, beforeBundle, after)
	_, err = f.s.IssueGrant(ctx, f.owner, f.run.ID, f.source.ID, "client1")
	require.Error(t, err, "accepted historical reads never renew execution authority")
}

func TestTeamSmallDesignTrustedClassification(t *testing.T) {
	f := newSmallDesignFixture(t, false)
	var receipt model.TeamContextReceipt
	require.NoError(t, f.s.DB.First(&receipt, "id = ?", f.bundle.InputSnapshotID).Error)
	var e dto.TeamContextEnvelope
	require.NoError(t, common.Unmarshal([]byte(receipt.EnvelopeJSON), &e))
	var snapshot model.TeamExecutionSnapshot
	require.NoError(t, f.s.DB.First(&snapshot, f.run.ConfigSnapshotID).Error)
	var config model.TeamExecutionConfig
	require.NoError(t, common.Unmarshal([]byte(snapshot.ConfigJSON), &config))
	var original dto.TeamPlannedTask
	require.NoError(t, common.Unmarshal([]byte(f.source.Specification), &original))
	for _, tc := range []struct {
		name   string
		mutate func(*model.TeamExecutionConfig, *dto.TeamContextEnvelope, *dto.TeamPlannedTask)
	}{
		{"not-small", func(c *model.TeamExecutionConfig, _ *dto.TeamContextEnvelope, _ *dto.TeamPlannedTask) {
			c.TemplateKey = "heavy"
		}},
		{"assistant-code", func(_ *model.TeamExecutionConfig, _ *dto.TeamContextEnvelope, s *dto.TeamPlannedTask) {
			s.ActivityKind = "implementation"
		}},
		{"other-role", func(_ *model.TeamExecutionConfig, _ *dto.TeamContextEnvelope, s *dto.TeamPlannedTask) {
			s.RoleKey = model.TeamRoleMainProgram
		}},
		{"broad-path", func(_ *model.TeamExecutionConfig, _ *dto.TeamContextEnvelope, s *dto.TeamPlannedTask) {
			s.WritePaths = []string{"."}
		}},
		{"model-renamed-path", func(_ *model.TeamExecutionConfig, _ *dto.TeamContextEnvelope, s *dto.TeamPlannedTask) {
			s.WritePaths = []string{"docs/business-design.md"}
		}},
		{"exec", func(_ *model.TeamExecutionConfig, _ *dto.TeamContextEnvelope, s *dto.TeamPlannedTask) {
			s.AllowedTools = append(s.AllowedTools, "exec")
		}},
		{"capability-missing", func(_ *model.TeamExecutionConfig, e *dto.TeamContextEnvelope, _ *dto.TeamPlannedTask) {
			e.ToolsCapabilities = json.RawMessage(`{"tools":["read_file"]}`)
		}},
		{"constraint", func(_ *model.TeamExecutionConfig, e *dto.TeamContextEnvelope, _ *dto.TeamPlannedTask) {
			e.Constraints = append(e.Constraints, dto.TeamContextFile{Path: "business-design.md"})
		}},
		{"registry-output", func(_ *model.TeamExecutionConfig, _ *dto.TeamContextEnvelope, s *dto.TeamPlannedTask) {
			s.ContextOutputs = []dto.TeamContextOutput{{Path: "business-design.md", Kind: "image_verification_spec"}}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, env, s := config, e, original
			tc.mutate(&c, &env, &s)
			_, err := teamDesignDocumentTask(c, env, s)
			requireTeamContextError(t, err, "team_design_document_invalid")
		})
	}
	legacy := original
	legacy.Purpose = "ordinary-draft"
	special, err := teamDesignDocumentTask(config, e, legacy)
	require.NoError(t, err)
	require.False(t, special)
}

func TestTeamSmallDesignACKAndReviewRejectUnprovenFacts(t *testing.T) {
	for _, kind := range []string{"ack-body-changed", "missing-write-request", "failed-operation", "unknown-operation", "foreign-owner", "current-body-changed", "worker-epoch", "needs-revision"} {
		t.Run(kind, func(t *testing.T) {
			f := newSmallDesignFixture(t, false)
			f.deliver(t)
			ctx := context.Background()
			if kind == "ack-body-changed" || kind == "missing-write-request" || kind == "failed-operation" || kind == "unknown-operation" {
				e := f.ackEnvelope(t)
				switch kind {
				case "ack-body-changed":
					for i := range e.FileContext {
						if e.FileContext[i].Path == "business-design.md" {
							e.FileContext[i].Body = "changed"
							e.FileContext[i].Digest = TeamBytesDigest([]byte("changed"))
						}
					}
				case "missing-write-request":
					require.NoError(t, f.s.DB.Model(&model.TeamToolOperation{}).Where("id = ?", f.ops[0].ID).Update("request_json", nil).Error)
				default:
					state := "failed"
					if kind == "unknown-operation" {
						state = "unknown"
					}
					require.NoError(t, f.s.DB.Model(&model.TeamToolOperation{}).Where("id = ?", f.ops[0].ID).Update("state", state).Error)
				}
				r, err := f.contexts.Submit(ctx, f.owner, encodeTeamContext(t, e))
				require.NoError(t, err)
				require.Error(t, f.s.AcceptHandoff(ctx, f.owner, f.run.ID, f.candidate.ID, f.candidate.CommitID, r.SnapshotID))
				return
			}
			grant, _ := f.ack(t)
			decision := "accept"
			if kind == "needs-revision" {
				decision = "needs_revision"
			}
			raw, step := f.decision(t, grant, decision)
			owner := f.owner
			switch kind {
			case "foreign-owner":
				owner = TeamOwner{UserID: 2, AnswerUserID: "foreign"}
			case "worker-epoch":
				require.NoError(t, f.s.DB.Model(&model.TeamRun{}).Where("id = ?", f.run.ID).Update("worker_epoch", f.run.WorkerEpoch+1).Error)
			case "current-body-changed":
				run, err := f.s.Read(ctx, f.owner, f.run.ID)
				require.NoError(t, err)
				r, err := f.contexts.Read(ctx, f.owner, run.InputSnapshotID)
				require.NoError(t, err)
				var e dto.TeamContextEnvelope
				require.NoError(t, common.Unmarshal([]byte(r.EnvelopeJSON), &e))
				e.BaseContextReceiptID, e.BaseDigest, e.IdempotencyKey = r.ID, r.Digest, "changed-design-context"
				e.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: r.ID}
				for i := range e.FileContext {
					if e.FileContext[i].Path == "business-design.md" {
						e.FileContext[i].Body = "changed"
						e.FileContext[i].Digest = TeamBytesDigest([]byte("changed"))
					}
				}
				changed, err := f.contexts.Submit(ctx, f.owner, encodeTeamContext(t, e))
				require.NoError(t, err)
				require.NoError(t, f.s.DB.Model(&model.TeamRun{}).Where("id = ?", f.run.ID).Update("input_snapshot_id", changed.SnapshotID).Error)
			}
			err := f.s.AcceptRoleReview(ctx, owner, f.run.ID, f.receiver.ID, step.ID, raw)
			if kind == "needs-revision" {
				require.NoError(t, err)
				_, err = f.s.AdmitToolOperation(ctx, f.owner, grant.GrantID, grant.Token, "client1", "after-rejection", "exec", []byte(`{"cmd":"must not run"}`))
				requireTeamContextError(t, err, "team_design_acceptance_required")
			} else {
				require.Error(t, err)
			}
		})
	}
}

func TestTeamSmallDesignStorageFailurePreservesErrorAndAuthority(t *testing.T) {
	for _, table := range []string{"team_tasks", "team_runs", "team_grants", "team_tool_operations", "team_role_submissions", "team_handoff_candidates", "team_context_receipts"} {
		t.Run(table, func(t *testing.T) {
			f := newSmallDesignFixture(t, false)
			f.deliver(t)
			grant, _ := f.ack(t)
			ctx := context.Background()
			raw, step := f.decision(t, grant, "accept")
			var run model.TeamRun
			require.NoError(t, f.s.DB.First(&run, "id = ?", f.run.ID).Error)
			injected := errors.New("design evidence storage unavailable")
			active := true
			require.NoError(t, f.s.DB.Callback().Query().Before("gorm:query").Register("design_storage_fault", func(tx *gorm.DB) {
				if active && tx.Statement.Table == table {
					tx.AddError(injected)
				}
			}))
			// Exercise the new proof readers directly as well as the public
			// transaction; neither may reclassify storage failure as bad model JSON.
			var err error
			if table == "team_tasks" || table == "team_runs" || table == "team_grants" {
				_, err = validateTeamDesignWriteOperation(f.s.DB, f.ops[0], []byte(f.ops[0].ResultJSON), "completed")
			} else {
				_, _, err = teamDesignCommittedInputs(f.s.DB, run, f.source)
			}
			require.ErrorIs(t, err, injected)
			err = f.s.AcceptRoleReview(ctx, f.owner, f.run.ID, f.receiver.ID, step.ID, raw)
			require.ErrorIs(t, err, injected)
			active = false
			var acceptances int64
			require.NoError(t, f.s.DB.Model(&model.TeamSemanticAcceptance{}).Where("run_id = ?", f.run.ID).Count(&acceptances).Error)
			require.Zero(t, acceptances)
			require.NoError(t, f.s.DB.First(&f.source, "id = ?", f.source.ID).Error)
			require.Equal(t, "handed_off", f.source.State)
			_, err = f.s.AdmitToolOperation(ctx, f.owner, grant.GrantID, grant.Token, "client1", "after-storage-failure", "write_file", []byte(`{"path":"result.md","content":"must stay denied"}`))
			requireTeamContextError(t, err, "team_design_acceptance_required")
		})
	}
	t.Run("missing-evidence-remains-invalid", func(t *testing.T) {
		f := newSmallDesignFixture(t, false)
		f.deliver(t)
		_, _ = f.ack(t)
		require.NoError(t, f.s.DB.Callback().Query().Before("gorm:query").Register("design_missing_evidence", func(tx *gorm.DB) {
			if tx.Statement.Table == "team_context_receipts" {
				tx.AddError(gorm.ErrRecordNotFound)
			}
		}))
		_, _, err := teamDesignCommittedInputs(f.s.DB, f.run, f.source)
		requireTeamContextError(t, err, "team_design_document_invalid")
	})
}
