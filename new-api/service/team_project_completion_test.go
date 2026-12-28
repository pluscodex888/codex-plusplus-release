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

func completeTeamRoleFixture(t *testing.T, s TeamRunService, owner TeamOwner, grant *dto.TeamExecutionGrant, operation *model.TeamToolOperation, key string) *model.TeamHandoffCandidate {
	t.Helper()
	prepared, err := s.ReadRoleBundle(context.Background(), owner, grant.RunID, grant.TaskID)
	require.NoError(t, err)
	result := dto.TeamRoleResult{SchemaVersion: 1, TaskID: grant.TaskID, RoleKey: grant.RoleKey, ContractVersion: model.TeamRoleContractVersion, InputSnapshotID: prepared.Bundle.InputSnapshotID, ActivityKind: prepared.Bundle.ActivityKind, Outcome: "delivered", Summary: "fixture actual result", NextRecipient: prepared.Bundle.Responsibility.AcceptanceOwner, Evidence: []dto.TeamRoleEvidence{{Source: "tool_journal", Version: operation.ResultDigest, ActualResultRef: "operation:" + operation.ID}}, TestResults: []dto.TeamRoleTestResult{{AcceptanceID: "accept1", Status: "pass", EvidenceRef: "operation:" + operation.ID}}}
	body, err := common.Marshal(result)
	require.NoError(t, err)
	step := teamCompletedJSONStep(t, s, owner, grant, key, body)
	candidate, err := s.SubmitRoleResult(context.Background(), owner, grant.RunID, TeamRoleSubmitRequest{GrantID: grant.GrantID, GrantToken: grant.Token, ClientInstanceID: grant.ClientInstanceID, ModelStepID: step.ID, Result: body})
	require.NoError(t, err)
	return candidate
}

func reviewTeamRoleFixture(t *testing.T, s TeamRunService, owner TeamOwner, grant *dto.TeamExecutionGrant, sourceTaskID, operationID, key string) *model.TeamModelStep {
	t.Helper()
	var source model.TeamRoleSubmission
	require.NoError(t, s.DB.Where("task_id = ?", sourceTaskID).First(&source).Error)
	body, err := common.Marshal(TeamReviewDecision{SubmissionID: source.ID, ResultDigest: source.ResultDigest, Decision: "accept", EvidenceRefs: []string{"operation:" + operationID}, Reason: "actual verification evidence covers the acceptance criteria"})
	require.NoError(t, err)
	step := teamCompletedJSONStep(t, s, owner, grant, key, body)
	require.NoError(t, s.AcceptRoleReview(context.Background(), owner, grant.RunID, grant.TaskID, step.ID, body))
	return step
}

func TestTeamProjectCompletionRequiresIndependentReviewAndFullLocalHistory(t *testing.T) {
	ctx := context.Background()
	s, contexts, owner, _, receipt := teamRunFixture(t)
	run, _ := startTeamRun(t, s, owner, receipt)
	plan := simpleTeamPlan(receipt.SnapshotID)
	plan.Tasks = append(plan.Tasks, dto.TeamPlannedTask{TaskKey: "final", RoleKey: model.TeamRoleAssistant, Goal: "核对独立验收并完成项目交接", ActivityKind: "handoff", InputRefs: []string{"task:test"}, Dependencies: []string{"test"}, AcceptanceCriteria: []string{"所有实际验收和本地历史完整"}, MaxModelSteps: 1})
	require.NoError(t, ValidateTeamPlanClosure(plan))
	candidate, err := s.ProposePlan(ctx, owner, run.RunID, run.Version, plan)
	require.NoError(t, err)
	commitTeamRoleCandidate(t, s, contexts, owner, candidate)
	var code, test, final model.TeamTask
	require.NoError(t, s.DB.Where("run_id = ? AND task_key = ?", run.RunID, "code").First(&code).Error)
	require.NoError(t, s.DB.Where("run_id = ? AND task_key = ?", run.RunID, "test").First(&test).Error)
	require.NoError(t, s.DB.Where("run_id = ? AND task_key = ?", run.RunID, "final").First(&final).Error)
	freezeTeamTestBundle(t, s, owner, code)
	codeGrant, err := s.IssueGrant(ctx, owner, run.RunID, code.ID, "client1")
	require.NoError(t, err)
	codeOp := teamRecordedTestOperation(t, s, owner, codeGrant, "code-test")
	commitTeamRoleCandidate(t, s, contexts, owner, completeTeamRoleFixture(t, s, owner, codeGrant, codeOp, "code-report"))
	freezeTeamTestBundle(t, s, owner, test)
	testGrant, err := s.IssueGrant(ctx, owner, run.RunID, test.ID, "client1")
	require.NoError(t, err)
	testOp := teamRecordedTestOperation(t, s, owner, testGrant, "independent-regression")
	reviewTeamRoleFixture(t, s, owner, testGrant, code.ID, testOp.ID, "code-acceptance")
	commitTeamRoleCandidate(t, s, contexts, owner, completeTeamRoleFixture(t, s, owner, testGrant, testOp, "test-report"))
	current, err := s.Read(ctx, owner, run.RunID)
	require.NoError(t, err)
	base, err := contexts.Read(ctx, owner, current.InputSnapshotID)
	require.NoError(t, err)
	var envelope dto.TeamContextEnvelope
	require.NoError(t, common.Unmarshal([]byte(base.EnvelopeJSON), &envelope))
	inputs := []TeamRoleInput{{Key: "project_state", Source: "context:" + base.ID, Version: base.Digest, State: "loaded", Body: envelope.Handoff.Content, Digest: envelope.Handoff.FileDigest}, {Key: "in_flight_operations", Source: "journal", Version: "current", State: "loaded", Body: "[]", Digest: TeamBytesDigest([]byte("[]"))}}
	_, err = s.FreezeRoleBundle(ctx, owner, TeamRoleBundleInput{Run: *current, Task: final, ActivityKind: "handoff", AcceptanceIDs: []string{"accept1"}, Inputs: inputs, NextAction: "review_actual_tests", QuoteRef: "fixture-quote", Deadline: time.Now().Unix() + 600})
	require.NoError(t, err)
	finalGrant, err := s.IssueGrant(ctx, owner, run.RunID, final.ID, "client1")
	require.NoError(t, err)
	_, err = s.ProposeProjectCompletion(ctx, owner, run.RunID, final.ID, "not-reviewed")
	require.Error(t, err)
	finalStep := reviewTeamRoleFixture(t, s, owner, finalGrant, test.ID, testOp.ID, "final-acceptance")
	completion, err := s.ProposeProjectCompletion(ctx, owner, run.RunID, final.ID, finalStep.ID)
	require.NoError(t, err)
	require.Equal(t, "project_result", completion.Kind)
	current, err = s.Read(ctx, owner, run.RunID)
	require.NoError(t, err)
	require.Equal(t, "running", current.State, "semantic acceptance is not local history commit")
	requireTeamContextError(t, s.verifyProjectCommittedHistory(ctx, run.RunID, envelope.History.Items), "team_history_incomplete")
	var steps []model.TeamModelStep
	require.NoError(t, s.DB.Where("run_id = ? AND state = ?", run.RunID, "completed").Order("sequence").Find(&steps).Error)
	items := []json.RawMessage{}
	for _, step := range steps {
		var response struct {
			Output []json.RawMessage `json:"output"`
		}
		require.NoError(t, common.Unmarshal([]byte(step.ResponseJSON), &response))
		items = append(items, response.Output...)
	}
	envelope.BaseContextReceiptID, envelope.BaseDigest = base.ID, base.Digest
	envelope.IdempotencyKey = "final-local-commit"
	envelope.History = dto.TeamContextHistory{Mode: "delta", BaseSnapshotID: base.ID, Items: items}
	envelope.Handoff = dto.TeamContextHandoff{Epoch: envelope.Handoff.Epoch, Revision: envelope.Handoff.Revision + 1, Content: string(completion.Content), PayloadDigest: completion.PayloadDigest, FileDigest: completion.FileDigest}
	committed, err := contexts.Submit(ctx, owner, encodeTeamContext(t, envelope))
	require.NoError(t, err)
	require.NoError(t, s.AcceptHandoff(ctx, owner, run.RunID, completion.ID, completion.CommitID, committed.SnapshotID))
	require.NoError(t, s.AcceptHandoff(ctx, owner, run.RunID, completion.ID, completion.CommitID, committed.SnapshotID))
	current, err = s.Read(ctx, owner, run.RunID)
	require.NoError(t, err)
	require.Equal(t, "completed", current.State)
	var project model.TeamProject
	require.NoError(t, s.DB.Where("id = ?", current.ProjectID).First(&project).Error)
	require.Empty(t, project.ActiveRunID)
}

func TestTeamPlanClosureRejectsOrphanAndRecursiveAcceptance(t *testing.T) {
	plan := simpleTeamPlan("context1")
	requireTeamContextError(t, ValidateTeamPlanClosure(plan), "team_plan_incomplete")
	plan.Tasks = append(plan.Tasks, dto.TeamPlannedTask{TaskKey: "final", RoleKey: model.TeamRoleAssistant, ActivityKind: "handoff", Dependencies: []string{"test"}})
	require.NoError(t, ValidateTeamPlanClosure(plan))
	plan.Tasks = append(plan.Tasks, dto.TeamPlannedTask{TaskKey: "orphan", RoleKey: model.TeamRoleMainProgram})
	requireTeamContextError(t, ValidateTeamPlanClosure(plan), "team_plan_incomplete")
	plan.Tasks = plan.Tasks[:3]
	plan.Tasks = append(plan.Tasks, dto.TeamPlannedTask{TaskKey: "review-final", RoleKey: model.TeamRoleRegressionTesting, Dependencies: []string{"final"}})
	requireTeamContextError(t, ValidateTeamPlanClosure(plan), "team_plan_incomplete")
}

func TestTeamPlanIntentSeparatesSideTaskFromLegacyAmendment(t *testing.T) {
	plan := simpleTeamPlan("context1")
	plan.Tasks = append(plan.Tasks, dto.TeamPlannedTask{TaskKey: "final", RoleKey: model.TeamRoleAssistant, ActivityKind: "handoff", Dependencies: []string{"test"}})
	// An omitted intent is the compatibility form used by old clients.
	require.NoError(t, ValidateTeamPlanClosure(plan))
	plan.Intent = &dto.TeamPlanIntent{Kind: "side_task", Confidence: "high", Summary: "inspect an unrelated report", EvidenceRefs: []string{"turn:side"}}
	// Routing identity is assigned by the server after validated classification.
	require.NoError(t, ValidateTeamPlanClosure(plan))
	plan.Intent.WorkstreamID = "invalid/workstream"
	requireTeamContextError(t, ValidateTeamPlanClosure(plan), "team_plan_invalid")
	plan.Intent.WorkstreamID = "side-workstream-1"
	require.NoError(t, ValidateTeamPlanClosure(plan))
	plan.Intent.Kind = "unknown"
	requireTeamContextError(t, ValidateTeamPlanClosure(plan), "team_plan_invalid")
}
