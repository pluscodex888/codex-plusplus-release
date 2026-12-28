package service

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func teamCompletedJSONStep(t *testing.T, s TeamRunService, owner TeamOwner, grant *dto.TeamExecutionGrant, key string, result []byte) *model.TeamModelStep {
	t.Helper()
	request, err := common.Marshal(map[string]any{"model": grant.Model, "reasoning": map[string]any{"effort": grant.ReasoningEffort}, "input": "execute assigned role"})
	require.NoError(t, err)
	step, err := s.ReserveModelStep(context.Background(), owner, grant.GrantID, grant.Token, grant.ClientInstanceID, key, request, 100)
	require.NoError(t, err)
	require.NoError(t, s.BeginModelSend(context.Background(), owner, grant.GrantID, grant.Token, grant.ClientInstanceID, step.ID))
	response, err := common.Marshal(map[string]any{"status": "completed", "output": []any{map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": string(result)}}}}})
	require.NoError(t, err)
	require.NoError(t, s.FinishModelStep(context.Background(), owner, step.ID, response, true, "completed", 25))
	return step
}

func teamRecordedTestOperation(t *testing.T, s TeamRunService, owner TeamOwner, grant *dto.TeamExecutionGrant, key string) *model.TeamToolOperation {
	t.Helper()
	op, err := s.AdmitToolOperation(context.Background(), owner, grant.GrantID, grant.Token, grant.ClientInstanceID, key, "exec", []byte(`{"cmd":"fixture regression"}`))
	require.NoError(t, err)
	require.NoError(t, s.RecordToolResult(context.Background(), owner, op.ID, grant.ClientInstanceID, []byte(`{"stdout":"verified fixture","exit_code":0,"test_outcome":"pass","acceptance_ids":["accept1"]}`), "completed"))
	require.NoError(t, s.DB.Where("id = ?", op.ID).First(op).Error)
	return op
}

func commitTeamRoleCandidate(t *testing.T, s TeamRunService, contexts TeamContextService, owner TeamOwner, candidate *model.TeamHandoffCandidate, files ...dto.TeamContextFile) *dto.TeamContextReceipt {
	t.Helper()
	base, err := contexts.Read(context.Background(), owner, candidate.BaseReceiptID)
	require.NoError(t, err)
	var envelope dto.TeamContextEnvelope
	require.NoError(t, common.Unmarshal([]byte(base.EnvelopeJSON), &envelope))
	envelope.BaseContextReceiptID, envelope.BaseDigest = base.ID, base.Digest
	envelope.IdempotencyKey = "commit-" + candidate.ID
	envelope.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: base.ID}
	envelope.Handoff = dto.TeamContextHandoff{Epoch: envelope.Handoff.Epoch, Revision: envelope.Handoff.Revision + 1, Content: string(candidate.Content), PayloadDigest: candidate.PayloadDigest, FileDigest: candidate.FileDigest}
	envelope.FileContext = append(envelope.FileContext, files...)
	receipt, err := contexts.Submit(context.Background(), owner, encodeTeamContext(t, envelope))
	require.NoError(t, err)
	require.NoError(t, s.AcceptHandoff(context.Background(), owner, candidate.RunID, candidate.ID, candidate.CommitID, receipt.SnapshotID))
	require.NoError(t, s.AcceptHandoff(context.Background(), owner, candidate.RunID, candidate.ID, candidate.CommitID, receipt.SnapshotID))
	return receipt
}

func TestTeamHandoffActualTerminalLocalCommitAndIndependentAcceptance(t *testing.T) {
	s, contexts, owner, envelope, receipt := teamRunFixture(t)
	run, _ := startTeamRun(t, s, owner, receipt)
	acceptTeamPlan(t, s, contexts, owner, envelope, receipt, run)
	var task model.TeamTask
	require.NoError(t, s.DB.Where("run_id = ? AND task_key = ?", run.RunID, "code").First(&task).Error)
	grant, err := s.IssueGrant(context.Background(), owner, run.RunID, task.ID, "client1")
	require.NoError(t, err)
	op := teamRecordedTestOperation(t, s, owner, grant, "self-test")
	var bundleRow model.TeamRoleBundleRecord
	require.NoError(t, s.DB.Where("task_id = ?", task.ID).First(&bundleRow).Error)
	var bundle TeamRoleBundle
	require.NoError(t, common.Unmarshal([]byte(bundleRow.Content), &bundle))
	result := dto.TeamRoleResult{SchemaVersion: 1, TaskID: task.ID, RoleKey: task.RoleKey, ContractVersion: model.TeamRoleContractVersion, InputSnapshotID: bundle.InputSnapshotID, ActivityKind: bundle.ActivityKind, Outcome: "delivered", Summary: "actual fixture self-test completed", Evidence: []dto.TeamRoleEvidence{{Source: "tool_journal", Version: op.ResultDigest, ActualResultRef: "operation:" + op.ID}}, TestResults: []dto.TeamRoleTestResult{{AcceptanceID: "accept1", Status: "pass", EvidenceRef: "operation:" + op.ID}}, NextRecipient: model.TeamRoleRegressionTesting}
	body, err := common.Marshal(result)
	require.NoError(t, err)
	step := teamCompletedJSONStep(t, s, owner, grant, "code-result", body)
	require.NoError(t, s.DB.Model(&model.TeamGrant{}).Where("id = ?", grant.GrantID).Update("expires_at", time.Now().Unix()-1).Error)
	request := TeamRoleSubmitRequest{GrantID: grant.GrantID, GrantToken: grant.Token, ClientInstanceID: "client1", ModelStepID: step.ID, Result: body}
	tampered := request
	result.Summary = "invented different summary"
	tampered.Result, _ = common.Marshal(result)
	_, err = s.SubmitRoleResult(context.Background(), owner, run.RunID, tampered)
	requireTeamContextError(t, err, "team_role_terminal_required")
	_, err = s.SubmitRoleResult(context.Background(), TeamOwner{UserID: 2, AnswerUserID: "other"}, run.RunID, request)
	requireTeamContextError(t, err, "team_run_not_found")
	candidate, err := s.SubmitRoleResult(context.Background(), owner, run.RunID, request)
	require.NoError(t, err)
	replay, err := s.SubmitRoleResult(context.Background(), owner, run.RunID, request)
	require.NoError(t, err)
	assert.Equal(t, candidate.ID, replay.ID)
	require.NoError(t, s.DB.Where("id = ?", task.ID).First(&task).Error)
	assert.Equal(t, "awaiting_client_commit", task.State)
	commitTeamRoleCandidate(t, s, contexts, owner, candidate)
	require.NoError(t, s.DB.Where("id = ?", task.ID).First(&task).Error)
	assert.Equal(t, "handed_off", task.State, "local ACK cannot declare semantic acceptance")
	var review model.TeamTask
	require.NoError(t, s.DB.Where("run_id = ? AND task_key = ?", run.RunID, "test").First(&review).Error)
	assert.Equal(t, "ready", review.State)
	_, err = s.IssueGrant(context.Background(), owner, run.RunID, review.ID, "client1")
	requireTeamContextError(t, err, "team_role_inputs_missing")
	freezeTeamTestBundle(t, s, owner, review)
	reviewGrant, err := s.IssueGrant(context.Background(), owner, run.RunID, review.ID, "client1")
	require.NoError(t, err)
	reviewOp := teamRecordedTestOperation(t, s, owner, reviewGrant, "independent-test")
	var submission model.TeamRoleSubmission
	require.NoError(t, s.DB.Where("task_id = ?", task.ID).First(&submission).Error)
	decision := TeamReviewDecision{SubmissionID: submission.ID, ResultDigest: submission.ResultDigest, Decision: "accept", EvidenceRefs: []string{"operation:" + reviewOp.ID}, Reason: "independent actual regression passed"}
	reviewBody, err := common.Marshal(decision)
	require.NoError(t, err)
	reviewStep := teamCompletedJSONStep(t, s, owner, reviewGrant, "review-result", reviewBody)
	require.NoError(t, s.AcceptRoleReview(context.Background(), owner, run.RunID, review.ID, reviewStep.ID, reviewBody))
	require.NoError(t, s.AcceptRoleReview(context.Background(), owner, run.RunID, review.ID, reviewStep.ID, reviewBody))
	require.NoError(t, s.DB.Where("id = ?", task.ID).First(&task).Error)
	assert.Equal(t, "succeeded", task.State)
	actualRun, err := s.Read(context.Background(), owner, run.RunID)
	require.NoError(t, err)
	assert.Equal(t, "running", actualRun.State, "accepted source task is not a completed project")
}

func TestTeamHandoffUnknownToolCannotBeHiddenByRoleReport(t *testing.T) {
	s, contexts, owner, e, r := teamRunFixture(t)
	run, _ := startTeamRun(t, s, owner, r)
	acceptTeamPlan(t, s, contexts, owner, e, r, run)
	var task model.TeamTask
	require.NoError(t, s.DB.Where("run_id = ? AND task_key = ?", run.RunID, "code").First(&task).Error)
	grant, err := s.IssueGrant(context.Background(), owner, run.RunID, task.ID, "client1")
	require.NoError(t, err)
	op, err := s.AdmitToolOperation(context.Background(), owner, grant.GrantID, grant.Token, "client1", "unknown", "exec", []byte(`{"cmd":"unknown"}`))
	require.NoError(t, err)
	require.NoError(t, s.RecordToolResult(context.Background(), owner, op.ID, "client1", []byte(`{"state":"unknown"}`), "unknown"))
	current, err := s.Read(context.Background(), owner, run.RunID)
	require.NoError(t, err)
	result := dto.TeamRoleResult{SchemaVersion: 1, TaskID: task.ID, RoleKey: task.RoleKey, ContractVersion: model.TeamRoleContractVersion, InputSnapshotID: current.InputSnapshotID, ActivityKind: "implementation", Outcome: "failed", Summary: "blocked", Gaps: []dto.TeamRoleGapProposal{{GapKey: "unknown", Kind: "environment", MissingItem: "actual tool outcome", Impact: "cannot verify", NextAction: "reconcile actual process", ResumeCondition: "tool state known"}}}
	body, err := common.Marshal(result)
	require.NoError(t, err)
	step := teamCompletedJSONStep(t, s, owner, grant, "report", body)
	_, err = s.SubmitRoleResult(context.Background(), owner, run.RunID, TeamRoleSubmitRequest{GrantID: grant.GrantID, GrantToken: grant.Token, ClientInstanceID: "client1", ModelStepID: step.ID, Result: body})
	requireTeamContextError(t, err, "team_operations_pending")
	var count int64
	require.NoError(t, s.DB.Model(&model.TeamRoleSubmission{}).Count(&count).Error)
	assert.Zero(t, count)
	require.NoError(t, s.RecordToolResult(context.Background(), owner, op.ID, "client1", []byte(`{"exit_code":1,"stderr":"recorded failure"}`), "failed"))
	candidate, err := s.SubmitRoleResult(context.Background(), owner, run.RunID, TeamRoleSubmitRequest{GrantID: grant.GrantID, GrantToken: grant.Token, ClientInstanceID: "client1", ModelStepID: step.ID, Result: body})
	require.NoError(t, err)
	commitTeamRoleCandidate(t, s, contexts, owner, candidate)
	require.NoError(t, s.DB.Where("id = ?", task.ID).First(&task).Error)
	assert.Equal(t, "blocked", task.State)
	var gap model.TeamGap
	require.NoError(t, s.DB.Where("task_id = ?", task.ID).First(&gap).Error)
	assert.Equal(t, "open", gap.State)
	assert.Equal(t, model.TeamRoleAssistant, gap.CoordinatorRole)
	assert.NotEmpty(t, gap.ResolutionOwner)
	assert.NotEmpty(t, gap.NextAction)
	assert.NotEmpty(t, gap.ResumeCondition)
}

func TestTeamContextRejectsMismatchedToolOutputKind(t *testing.T) {
	err := validateTeamCommittedHistory([]json.RawMessage{json.RawMessage(`{"type":"function_call","call_id":"same","status":"completed"}`), json.RawMessage(`{"type":"custom_tool_call_output","call_id":"same","output":"wrong type"}`)})
	requireTeamContextError(t, err, "team_history_invalid")
}

func TestTeamHandoffInputFactoryCannotInventSourceCodeFromContext(t *testing.T) {
	s, contexts, owner, e, r := teamRunFixture(t)
	run, _ := startTeamRun(t, s, owner, r)
	plan := simpleTeamPlan(r.SnapshotID)
	plan.Tasks[0].InputBindings = []dto.TeamPlannedInputBinding{{Key: "source_code", Ref: "context:" + r.SnapshotID}, {Key: "accepted_design", Ref: "context:" + r.SnapshotID}}
	candidate, err := s.ProposePlan(context.Background(), owner, run.RunID, run.Version, plan)
	require.NoError(t, err)
	commitTeamRoleCandidate(t, s, contexts, owner, candidate)
	var task model.TeamTask
	require.NoError(t, s.DB.Where("run_id = ? AND task_key = ?", run.RunID, "code").First(&task).Error)
	bundle, err := s.PrepareRoleBundleFromPlan(context.Background(), owner, run.RunID, task.ID, "test-quote", time.Now().Unix()+600)
	require.NoError(t, err)
	assert.False(t, bundle.Ready)
	require.NoError(t, s.DB.Where("id = ?", task.ID).First(&task).Error)
	assert.Equal(t, "blocked", task.State)
	_, err = s.IssueGrant(context.Background(), owner, run.RunID, task.ID, e.ClientInstanceID)
	requireTeamContextError(t, err, "team_task_not_ready")
	var gaps []model.TeamGap
	require.NoError(t, s.DB.Where("task_id = ?", task.ID).Find(&gaps).Error)
	assert.Len(t, gaps, 2)
	for _, gap := range gaps {
		assert.NotEmpty(t, gap.NextAction)
		assert.Equal(t, model.TeamRoleAssistant, gap.CoordinatorRole)
	}
}

func TestTeamRunCanceledPreparedPlannerDoesNotBlockFutureWork(t *testing.T) {
	s, _, owner, _, r := teamRunFixture(t)
	run, _ := startTeamRun(t, s, owner, r)
	require.NoError(t, s.DB.Create(&model.TeamModelStep{ID: "prepared-planner", RunID: run.RunID, IdempotencyKey: "prepared", State: "prepared"}).Error)
	require.NoError(t, s.Cancel(context.Background(), owner, run.RunID))
	require.NoError(t, s.ReconcileQuiescence(context.Background(), owner, run.RunID, "client1"))
	var step model.TeamModelStep
	require.NoError(t, s.DB.Where("id = ?", "prepared-planner").First(&step).Error)
	assert.Equal(t, "canceled", step.State)
}
