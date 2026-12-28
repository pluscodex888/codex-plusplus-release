package service

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type expertRuntimeFixture struct {
	s     TeamRunService
	owner TeamOwner
	run   model.TeamRun
	task  model.TeamTask
	grant *dto.TeamExecutionGrant
	issue *model.TeamIssue
	quote model.TeamRoleQuote
}

func newExpertRuntimeFixture(t *testing.T, text string) expertRuntimeFixture {
	t.Helper()
	s, contexts, owner, envelope, receipt := teamRunFixture(t)
	require.NoError(t, s.DB.AutoMigrate(&model.TeamIssue{}, &model.TeamIssueAttempt{}, &model.TeamExpertEscalation{}, &model.TeamRoleQuote{}, &model.Channel{}, &model.Ability{}))
	body, err := common.Marshal(text)
	require.NoError(t, err)
	accepted, err := s.Start(context.Background(), owner, dto.TeamStartRequest{Model: "team:11", ContextReceiptID: receipt.SnapshotID, ClientTurnID: "turn1", IdempotencyKey: "start1", Input: body, MaxModelSteps: 8, MaxCostQuota: 10000})
	require.NoError(t, err)
	acceptTeamPlan(t, s, contexts, owner, envelope, receipt, accepted)
	run, err := s.Read(context.Background(), owner, accepted.RunID)
	require.NoError(t, err)
	var task model.TeamTask
	require.NoError(t, s.DB.Where("run_id = ? AND role_key = ?", run.ID, model.TeamRoleMainProgram).First(&task).Error)
	grant, err := s.IssueGrant(context.Background(), owner, run.ID, task.ID, "client1")
	require.NoError(t, err)
	f := expertRuntimeFixture{s: s, owner: owner, run: *run, task: task, grant: grant}
	initial := f.operation(t, "initial", "exec", TeamExpertToolJournal{TestOutcome: "fail"})
	f.issue, err = s.OpenIssue(context.Background(), owner, TeamIssueOpenInput{RunID: run.ID, TaskID: task.ID, FaultFingerprint: TeamBytesDigest([]byte("stable failing regression")), EvidenceOperationID: initial.ID})
	require.NoError(t, err)
	require.NoError(t, s.DB.Create(&model.Channel{Id: 950, Type: 1, Name: "expert fixture", Status: common.ChannelStatusEnabled, Models: "gpt-6-astra", Group: "default"}).Error)
	require.NoError(t, s.DB.Create(&model.Ability{Group: "default", Model: "gpt-6-astra", ChannelId: 950, Enabled: true}).Error)
	prices := []byte(`{"default":{"model_price":0.001}}`)
	digest, err := TeamJSONDigest(prices)
	require.NoError(t, err)
	f.quote = model.TeamRoleQuote{ID: common.GetUUID(), RunID: run.ID, TaskID: task.ID, OwnerKey: run.OwnerKey, Model: "gpt-6-astra", ReasoningEffort: "xhigh", InputSnapshotID: run.InputSnapshotID, PriceDigest: digest, PricesJSON: model.TeamDocument(prices), EstimatedQuota: 100, ExpiresAt: time.Now().Unix() + 1800, CreatedAt: time.Now().Unix()}
	require.NoError(t, s.DB.Create(&f.quote).Error)
	return f
}

func TestTeamExpertHourlyLimitCountsOnlyRecentProjectEscalations(t *testing.T) {
	s, _, _, _, _ := teamRunFixture(t)
	db := s.DB
	require.NoError(t, db.AutoMigrate(&model.TeamExpertEscalation{}))
	now := time.Now().Unix()
	rows := []model.TeamExpertEscalation{
		{ID: "hourly-1", CandidateKey: "candidate-1", OwnerKey: "owner", ProjectID: "project", CreatedAt: now - 10},
		{ID: "hourly-2", CandidateKey: "candidate-2", OwnerKey: "owner", ProjectID: "project", CreatedAt: now - 20},
		{ID: "hourly-3", CandidateKey: "candidate-3", OwnerKey: "owner", ProjectID: "project", CreatedAt: now - 30},
		{ID: "old", CandidateKey: "candidate-old", OwnerKey: "owner", ProjectID: "project", CreatedAt: now - 3601},
		{ID: "other-project", CandidateKey: "candidate-other", OwnerKey: "owner", ProjectID: "other", CreatedAt: now - 1},
	}
	require.NoError(t, db.Create(&rows).Error)
	reached, err := teamExpertHourlyLimitReached(db, "owner", "project", now)
	require.NoError(t, err)
	assert.True(t, reached)
	reached, err = teamExpertHourlyLimitReached(db, "owner", "other", now)
	require.NoError(t, err)
	assert.False(t, reached)
}

func (f expertRuntimeFixture) operation(t *testing.T, key, tool string, facts TeamExpertToolJournal) *model.TeamToolOperation {
	t.Helper()
	request, err := common.Marshal(map[string]string{"action": key})
	require.NoError(t, err)
	op, err := f.s.AdmitToolOperation(context.Background(), f.owner, f.grant.GrantID, f.grant.Token, "client1", key, tool, request)
	require.NoError(t, err)
	if facts.ActionOperationID == "self" {
		facts.ActionOperationID = op.ID
	}
	result, err := common.Marshal(facts)
	require.NoError(t, err)
	require.NoError(t, f.s.RecordToolResult(context.Background(), f.owner, op.ID, "client1", result, "completed"))
	require.NoError(t, f.s.DB.First(op, "id = ?", op.ID).Error)
	return op
}

func (f expertRuntimeFixture) attempt(t *testing.T, index int, kind string, duration *int64, environment bool) *model.TeamIssueAttempt {
	t.Helper()
	facts := TeamExpertToolJournal{IssueID: f.issue.ID, AcceptanceVersion: f.issue.AcceptanceVersion, ActionKind: kind, Hypothesis: "verify the current failure hypothesis", CodeVersion: fmt.Sprintf("code-%d", index), ActiveDurationMS: duration, EnvironmentBlocked: environment}
	if kind == "diagnosis" {
		facts.ActionOperationID = "self"
	}
	action := f.operation(t, fmt.Sprintf("action-%d", index), "apply_patch", facts)
	result := action
	if kind == "repair" {
		facts.ActionOperationID = action.ID
		facts.TestOutcome = "fail"
		facts.ActiveDurationMS = nil
		result = f.operation(t, fmt.Sprintf("result-%d", index), "exec", facts)
	}
	attempt, err := f.s.RecordIssueAttempt(context.Background(), f.owner, TeamIssueAttemptInput{IssueID: f.issue.ID, ActionOperationID: action.ID, ResultOperationID: result.ID})
	require.NoError(t, err)
	return attempt
}

func (f expertRuntimeFixture) claimInput(t *testing.T) TeamExpertClaimInput {
	t.Helper()
	issue, err := f.s.ReadIssue(context.Background(), f.owner, f.issue.ID)
	require.NoError(t, err)
	return TeamExpertClaimInput{RunID: f.run.ID, SourceTaskID: f.task.ID, IssueID: issue.ID, ExpectedIssueVersion: issue.Version, QuoteID: f.quote.ID}
}

func prepareExpertRuntimeTask(t *testing.T, f expertRuntimeFixture, run model.TeamRun) (model.TeamTask, *TeamRoleBundle) {
	t.Helper()
	spec, err := common.Marshal(dto.TeamPlannedTask{TaskKey: "expert-diagnosis", RoleKey: model.TeamRoleTechnicalExpert, Goal: "diagnose the actual unresolved issue", ActivityKind: "discovery", EscalationReason: "repeated_failure", EscalationIssueID: f.issue.ID, AcceptanceCriteria: []string{"separate confirmed root cause from remaining unknowns"}, AllowedTools: []string{"exec"}, MaxModelSteps: 2})
	require.NoError(t, err)
	task := model.TeamTask{ID: common.GetUUID(), RunID: run.ID, TaskKey: "expert-diagnosis", PlanVersion: run.Version, RoleKey: model.TeamRoleTechnicalExpert, Model: "gpt-6-astra", ReasoningEffort: "xhigh", Specification: model.TeamDocument(spec), State: "ready", Version: 1, WorkerEpoch: run.WorkerEpoch, MaxModelSteps: 2, NextAction: "read_only_diagnosis"}
	require.NoError(t, f.s.DB.Create(&task).Error)
	quote := f.quote
	quote.ID, quote.RunID, quote.TaskID, quote.InputSnapshotID = common.GetUUID(), run.ID, task.ID, run.InputSnapshotID
	require.NoError(t, f.s.DB.Create(&quote).Error)
	input, err := f.s.ReadExpertIssueInput(context.Background(), f.owner, f.issue.ID)
	require.NoError(t, err)
	assert.Contains(t, input.Body, "journal")
	assert.Contains(t, input.Body, "test_outcome")
	bundle, err := f.s.FreezeRoleBundle(context.Background(), f.owner, TeamRoleBundleInput{Run: run, Task: task, ActivityKind: "discovery", AcceptanceIDs: []string{"diagnosis1"}, Inputs: []TeamRoleInput{*input}, NextAction: task.NextAction, QuoteRef: quote.ID, Deadline: quote.ExpiresAt})
	require.NoError(t, err)
	require.True(t, bundle.Ready)
	return task, bundle
}

func TestTeamExpertRuntimeUsesActualAttemptsAndPreservesIssueAcrossRuns(t *testing.T) {
	f := newExpertRuntimeFixture(t, "repair the actual defect")
	first := f.attempt(t, 1, "repair", nil, false)
	f.attempt(t, 2, "repair", nil, false)
	result, err := f.s.EvaluateAndClaimExpert(context.Background(), f.owner, f.claimInput(t))
	require.NoError(t, err)
	assert.Equal(t, "candidate", result.Decision.Action)
	require.NotNil(t, result.Escalation)
	firstEscalationID := result.Escalation.ID
	assert.True(t, result.Decision.DiagnosisReassessmentRequired)
	assert.Equal(t, 2, result.Decision.ValidFailedAttempts)
	assert.Zero(t, result.Decision.EffectiveSeconds, "wall-clock age is never effective execution time")
	replay, err := f.s.RecordIssueAttempt(context.Background(), f.owner, TeamIssueAttemptInput{IssueID: f.issue.ID, ActionOperationID: first.ActionOperationID, ResultOperationID: first.ResultOperationID})
	require.NoError(t, err)
	assert.Equal(t, first.ID, replay.ID)
	third := f.attempt(t, 3, "repair", nil, false)
	assert.Greater(t, third.Sequence, first.Sequence, "same-second attempts retain their actual order")
	result, err = f.s.EvaluateAndClaimExpert(context.Background(), f.owner, f.claimInput(t))
	require.NoError(t, err)
	require.NotNil(t, result.Escalation)
	assert.Equal(t, firstEscalationID, result.Escalation.ID, "new failure updates the same active expert slot")
	assert.Equal(t, 3, result.Decision.ValidFailedAttempts)
	assert.Equal(t, "read_only", result.Decision.AllowedMode)
	assert.Zero(t, f.run.StartedModelSteps, "the claim does not send or reserve a generation")
	newRun := f.run
	newRun.ID = common.GetUUID()
	require.NoError(t, f.s.DB.Create(&newRun).Error)
	newTask := f.task
	newTask.ID, newTask.RunID, newTask.TaskKey = common.GetUUID(), newRun.ID, "renamed-task"
	require.NoError(t, f.s.DB.Create(&newTask).Error)
	var initial model.TeamToolOperation
	require.NoError(t, f.s.DB.First(&initial, "id = ?", f.issue.InitialEvidenceID).Error)
	initial.ID, initial.RunID, initial.TaskID = common.GetUUID(), newRun.ID, newTask.ID
	require.NoError(t, f.s.DB.Create(&initial).Error)
	open := TeamIssueOpenInput{RunID: newRun.ID, TaskID: newTask.ID, FaultFingerprint: f.issue.FaultFingerprint, EvidenceOperationID: initial.ID}
	stable, err := f.s.OpenIssue(context.Background(), f.owner, open)
	require.NoError(t, err)
	assert.Equal(t, f.issue.ID, stable.ID)
	assert.Equal(t, f.issue.InitialInputSnapshotID, stable.InitialInputSnapshotID)
	var count int64
	require.NoError(t, f.s.DB.Model(&model.TeamIssueAttempt{}).Where("issue_id = ?", stable.ID).Count(&count).Error)
	assert.EqualValues(t, 3, count)
	var spec dto.TeamPlannedTask
	require.NoError(t, common.Unmarshal([]byte(newTask.Specification), &spec))
	spec.AcceptanceCriteria = []string{"weakened criterion"}
	changed, err := common.Marshal(spec)
	require.NoError(t, err)
	require.NoError(t, f.s.DB.Model(&newTask).Update("specification", string(changed)).Error)
	_, err = f.s.OpenIssue(context.Background(), f.owner, open)
	requireTeamContextError(t, err, "team_issue_baseline_conflict")
	_, err = f.s.ReadIssue(context.Background(), TeamOwner{UserID: 99, AnswerUserID: "other"}, f.issue.ID)
	requireTeamContextError(t, err, "team_issue_not_found")
}

func TestTeamExpertRuntimeSingleSlotCASAndNewEvidenceEpoch(t *testing.T) {
	f := newExpertRuntimeFixture(t, "fix the same issue")
	for i := 1; i <= 3; i++ {
		f.attempt(t, i, "repair", nil, false)
	}
	input := f.claimInput(t)
	type outcome struct {
		result *TeamExpertClaimResult
		err    error
	}
	start := make(chan struct{})
	out := make(chan outcome, 2)
	for range 2 {
		go func() {
			<-start
			r, e := f.s.EvaluateAndClaimExpert(context.Background(), f.owner, input)
			out <- outcome{r, e}
		}()
	}
	close(start)
	var claim *TeamExpertClaimResult
	success := 0
	for range 2 {
		result := <-out
		if result.err == nil {
			success++
			claim = result.result
		} else {
			requireTeamContextError(t, result.err, "team_issue_conflict")
		}
	}
	require.Equal(t, 1, success)
	require.NotNil(t, claim.Escalation)
	updated, err := f.s.EvaluateAndClaimExpert(context.Background(), f.owner, f.claimInput(t))
	require.NoError(t, err)
	assert.Equal(t, "update_existing", updated.Decision.Action)
	assert.Equal(t, claim.Escalation.ID, updated.Escalation.ID)
	assert.EqualValues(t, 1, updated.Escalation.Epoch)
	assert.Equal(t, claim.Escalation.DecisionJSON, updated.Escalation.DecisionJSON, "original trigger is retained byte-for-byte")
	var count int64
	require.NoError(t, f.s.DB.Model(&model.TeamExpertEscalation{}).Count(&count).Error)
	assert.EqualValues(t, 1, count)
	pending, err := f.s.AdmitToolOperation(context.Background(), f.owner, f.grant.GrantID, f.grant.Token, "client1", "pending", "exec", []byte(`{"action":"verify"}`))
	require.NoError(t, err)
	finish := TeamExpertClaimFinish{IssueID: f.issue.ID, EscalationID: updated.Escalation.ID, Epoch: updated.Escalation.Epoch, ExpectedVersion: updated.Escalation.Version, State: "canceled"}
	requireTeamContextError(t, f.s.FinishExpertClaim(context.Background(), f.owner, finish), "team_operations_unresolved")
	require.NoError(t, f.s.RecordToolResult(context.Background(), f.owner, pending.ID, "client1", []byte(`{"canceled":true}`), "canceled"))
	require.NoError(t, f.s.FinishExpertClaim(context.Background(), f.owner, finish))
	require.NoError(t, f.s.FinishExpertClaim(context.Background(), f.owner, finish), "same finish is idempotent")
	again, err := f.s.EvaluateAndClaimExpert(context.Background(), f.owner, f.claimInput(t))
	require.NoError(t, err)
	assert.Equal(t, "no_new_evidence", again.Decision.Reason)
	f.attempt(t, 4, "repair", nil, false)
	next, err := f.s.EvaluateAndClaimExpert(context.Background(), f.owner, f.claimInput(t))
	require.NoError(t, err)
	require.NotNil(t, next.Escalation)
	assert.EqualValues(t, 2, next.Escalation.Epoch)
	assert.NotEqual(t, claim.Escalation.ID, next.Escalation.ID)
	require.NoError(t, f.s.FinishExpertClaim(context.Background(), f.owner, finish), "late replay cannot clear the new slot")
	issue, err := f.s.ReadIssue(context.Background(), f.owner, f.issue.ID)
	require.NoError(t, err)
	assert.Equal(t, next.Escalation.ID, issue.ActiveEscalationID)
	assert.Equal(t, "open", issue.State, "releasing a diagnostic claim never resolves the bug")
	finish.Epoch++
	requireTeamContextError(t, f.s.FinishExpertClaim(context.Background(), f.owner, finish), "team_expert_claim_conflict")
}

func TestTeamExpertRuntimeOnlyTrustedActiveTimeCounts(t *testing.T) {
	for _, blocked := range []bool{false, true} {
		t.Run(fmt.Sprint(blocked), func(t *testing.T) {
			f := newExpertRuntimeFixture(t, "diagnose actual evidence")
			duration := int64(600000)
			f.attempt(t, 1, "diagnosis", &duration, false)
			f.attempt(t, 2, "diagnosis", &duration, blocked)
			result, err := f.s.EvaluateAndClaimExpert(context.Background(), f.owner, f.claimInput(t))
			require.NoError(t, err)
			if blocked {
				assert.Equal(t, "wait", result.Decision.Action)
				assert.Equal(t, "environment_or_operations_unresolved", result.Decision.Reason)
				assert.NotEmpty(t, result.Evaluation.EnvironmentBlock)
				assert.EqualValues(t, 600, result.Evaluation.Attempts[0].EffectiveSeconds)
				assert.Zero(t, result.Evaluation.Attempts[1].EffectiveSeconds)
			} else {
				assert.Equal(t, "candidate", result.Decision.Action)
				assert.EqualValues(t, 1200, result.Decision.EffectiveSeconds)
			}
			assert.Zero(t, result.Decision.ValidFailedAttempts)
		})
	}
}

func TestTeamExpertRuntimeLatestEnvironmentBlockPrecedesFailureThreshold(t *testing.T) {
	f := newExpertRuntimeFixture(t, "diagnose verified failures after restoring the environment")
	for i := 1; i <= 3; i++ {
		f.attempt(t, i, "repair", nil, false)
	}
	blocked := f.attempt(t, 4, "diagnosis", nil, true)
	result, err := f.s.EvaluateAndClaimExpert(context.Background(), f.owner, f.claimInput(t))
	require.NoError(t, err)
	assert.Equal(t, "wait", result.Decision.Action)
	assert.Equal(t, "environment_or_operations_unresolved", result.Decision.Reason)
	assert.Equal(t, "operation:"+blocked.ResultOperationID, result.Evaluation.EnvironmentBlock)
	assert.Nil(t, result.Escalation)
	f.attempt(t, 5, "diagnosis", nil, false)
	result, err = f.s.EvaluateAndClaimExpert(context.Background(), f.owner, f.claimInput(t))
	require.NoError(t, err)
	assert.Empty(t, result.Evaluation.EnvironmentBlock)
	assert.Equal(t, "candidate", result.Decision.Action)
	assert.Equal(t, 3, result.Decision.ValidFailedAttempts)
}

func TestTeamExpertRuntimeFeedbackUsesPersistedUserAndStopWins(t *testing.T) {
	for _, text := range []string{"请专家解决", "日志引用：“请专家解决”"} {
		t.Run(text, func(t *testing.T) {
			f := newExpertRuntimeFixture(t, text)
			input := f.claimInput(t)
			start := strings.Index(text, "请专家解决")
			input.Feedback = []TeamExpertFeedback{{Level: "expert_request", TurnID: f.run.LatestTurnID, TargetIssueID: f.issue.ID, EvidenceSpan: "请专家解决", StartByte: start, EndByte: start + len("请专家解决"), ReportedRepeatFailure: true}}
			result, err := f.s.EvaluateAndClaimExpert(context.Background(), f.owner, input)
			require.NoError(t, err)
			if start == 0 {
				assert.Equal(t, "candidate", result.Decision.Action)
			} else {
				assert.Equal(t, "check_evidence", result.Decision.Action)
				assert.True(t, result.Decision.InterpretationUncertain)
			}
			assert.Zero(t, result.Decision.ValidFailedAttempts, "a user's repeated-failure report is not three tool facts")
			input = f.claimInput(t)
			input.Feedback = []TeamExpertFeedback{{TurnID: "unowned-turn"}}
			_, err = f.s.EvaluateAndClaimExpert(context.Background(), f.owner, input)
			requireTeamContextError(t, err, "team_expert_feedback_invalid")
			require.NoError(t, f.s.DB.Model(&model.TeamRun{}).Where("id = ?", f.run.ID).Update("state", "cancel_requested").Error)
			input.QuoteID = "nonexistent"
			stopped, err := f.s.EvaluateAndClaimExpert(context.Background(), f.owner, input)
			require.NoError(t, err)
			assert.Equal(t, "stop", stopped.Decision.Action)
			assert.Nil(t, stopped.Escalation)
		})
	}
}

func TestTeamExpertRuntimeRejectsSyntheticFactsAndAllowsQuotedFreePrice(t *testing.T) {
	f := newExpertRuntimeFixture(t, "please inspect")
	first := f.attempt(t, 1, "repair", nil, false)
	_, err := f.s.RecordIssueAttempt(context.Background(), f.owner, TeamIssueAttemptInput{IssueID: f.issue.ID, ActionOperationID: first.ActionOperationID, ResultOperationID: "model-says-failed"})
	require.Error(t, err)
	var original model.TeamToolOperation
	require.NoError(t, f.s.DB.First(&original, "id = ?", first.ResultOperationID).Error)
	require.NoError(t, f.s.DB.Model(&model.TeamToolOperation{}).Where("id = ?", first.ResultOperationID).Update("result_json", `{"test_outcome":"pass"}`).Error)
	_, err = f.s.RecordIssueAttempt(context.Background(), f.owner, TeamIssueAttemptInput{IssueID: f.issue.ID, ActionOperationID: first.ActionOperationID, ResultOperationID: first.ResultOperationID})
	requireTeamContextError(t, err, "team_issue_evidence_invalid")
	_, err = f.s.EvaluateAndClaimExpert(context.Background(), f.owner, f.claimInput(t))
	requireTeamContextError(t, err, "team_issue_evidence_invalid")
	// Restore the original verified fixture bytes before independently testing a
	// free server quote; corrupted evidence never passed the claim boundary.
	require.NoError(t, f.s.DB.Model(&original).Update("result_json", string(original.ResultJSON)).Error)
	f.attempt(t, 2, "repair", nil, false)
	f.attempt(t, 3, "repair", nil, false)
	freePrice := []byte(`{"default":{"model_price":0}}`)
	digest, err := TeamJSONDigest(freePrice)
	require.NoError(t, err)
	require.NoError(t, f.s.DB.Model(&model.TeamRoleQuote{}).Where("id = ?", f.quote.ID).Updates(map[string]any{"estimated_quota": 0, "prices_json": string(freePrice), "price_digest": digest}).Error)
	require.NoError(t, f.s.DB.Model(&model.TeamRun{}).Where("id = ?", f.run.ID).Update("settled_quota", 10000).Error)
	result, err := f.s.EvaluateAndClaimExpert(context.Background(), f.owner, f.claimInput(t))
	require.NoError(t, err)
	assert.Equal(t, "candidate", result.Decision.Action, "server-quoted zero cost still permits bounded free diagnosis")
	assert.Zero(t, result.Evaluation.RemainingQuota)
	assert.Zero(t, result.Evaluation.EstimatedExpertQuota)
}

func TestTeamExpertRuntimeBindsOnlyReadOnlyTaskAndFencesCompletion(t *testing.T) {
	f := newExpertRuntimeFixture(t, "please diagnose")
	for i := 1; i <= 3; i++ {
		f.attempt(t, i, "repair", nil, false)
	}
	claim, err := f.s.EvaluateAndClaimExpert(context.Background(), f.owner, f.claimInput(t))
	require.NoError(t, err)
	require.NotNil(t, claim.Escalation)
	spec, err := common.Marshal(dto.TeamPlannedTask{TaskKey: "expert-diagnosis", RoleKey: model.TeamRoleTechnicalExpert, Goal: "diagnose the issue from its actual evidence", ActivityKind: "discovery", EscalationIssueID: f.issue.ID, AcceptanceCriteria: []string{"distinguish confirmed causes and remaining unknowns"}, AllowedTools: []string{"exec"}, MaxModelSteps: 2})
	require.NoError(t, err)
	task := model.TeamTask{ID: common.GetUUID(), RunID: f.run.ID, TaskKey: "expert-diagnosis", PlanVersion: f.run.Version, RoleKey: model.TeamRoleTechnicalExpert, Model: "gpt-6-astra", ReasoningEffort: "xhigh", Specification: model.TeamDocument(spec), State: "ready", Version: 1, WorkerEpoch: f.run.WorkerEpoch, MaxModelSteps: 2, NextAction: "prepare_read_only_diagnosis"}
	require.NoError(t, f.s.DB.Create(&task).Error)
	evidence, err := common.Marshal(claim.Evaluation)
	require.NoError(t, err)
	bundle, err := f.s.FreezeRoleBundle(context.Background(), f.owner, TeamRoleBundleInput{Run: f.run, Task: task, ActivityKind: "discovery", AcceptanceIDs: []string{"diagnosis1"}, Inputs: []TeamRoleInput{{Key: "escalation_evidence", Source: "issue:" + f.issue.ID, Version: claim.Escalation.EvidenceDigest, State: "loaded", Body: string(evidence), Digest: TeamBytesDigest(evidence)}}, NextAction: task.NextAction, QuoteRef: f.quote.ID, Deadline: f.quote.ExpiresAt})
	require.NoError(t, err)
	require.True(t, bundle.Ready)
	requireTeamContextError(t, ValidateExpertTaskClaimLocked(f.s.DB, f.run, task), "team_expert_claim_conflict")
	writeTask := task
	writeTask.ID, writeTask.TaskKey = common.GetUUID(), "expert-write"
	var writeSpec dto.TeamPlannedTask
	require.NoError(t, common.Unmarshal(spec, &writeSpec))
	writeSpec.TaskKey, writeSpec.WritePaths = writeTask.TaskKey, []string{"src"}
	writeSpecJSON, err := common.Marshal(writeSpec)
	require.NoError(t, err)
	writeTask.Specification = model.TeamDocument(writeSpecJSON)
	require.NoError(t, f.s.DB.Create(&writeTask).Error)
	_, err = f.s.FreezeRoleBundle(context.Background(), f.owner, TeamRoleBundleInput{Run: f.run, Task: writeTask, ActivityKind: "discovery", AcceptanceIDs: []string{"diagnosis1"}, Inputs: bundle.Inputs, NextAction: writeTask.NextAction, QuoteRef: f.quote.ID, Deadline: f.quote.ExpiresAt})
	require.NoError(t, err)
	_, err = f.s.BindExpertClaimTask(context.Background(), f.owner, TeamExpertTaskBinding{IssueID: f.issue.ID, EscalationID: claim.Escalation.ID, TaskID: writeTask.ID, Epoch: claim.Escalation.Epoch, ExpectedVersion: claim.Escalation.Version})
	requireTeamContextError(t, err, "team_expert_task_invalid")
	bound, err := f.s.BindExpertClaimTask(context.Background(), f.owner, TeamExpertTaskBinding{IssueID: f.issue.ID, EscalationID: claim.Escalation.ID, TaskID: task.ID, Epoch: claim.Escalation.Epoch, ExpectedVersion: claim.Escalation.Version})
	require.NoError(t, err)
	assert.Equal(t, task.ID, bound.ExpertTaskID)
	require.NoError(t, ValidateExpertTaskClaimLocked(f.s.DB, f.run, task))
	finish := TeamExpertClaimFinish{IssueID: f.issue.ID, EscalationID: bound.ID, Epoch: bound.Epoch, ExpectedVersion: bound.Version, State: "diagnosed", ResultSubmissionID: "model-invented-report"}
	requireTeamContextError(t, f.s.FinishExpertClaim(context.Background(), f.owner, finish), "team_expert_result_required")
	finish.State = "canceled"
	finish.ResultSubmissionID = ""
	requireTeamContextError(t, f.s.FinishExpertClaim(context.Background(), f.owner, finish), "team_expert_claim_conflict")
	require.NoError(t, f.s.Cancel(context.Background(), f.owner, f.run.ID))
	require.NoError(t, f.s.FinishExpertClaim(context.Background(), f.owner, finish))
	requireTeamContextError(t, ValidateExpertTaskClaimLocked(f.s.DB, f.run, task), "team_expert_claim_conflict")
	issue, err := f.s.ReadIssue(context.Background(), f.owner, f.issue.ID)
	require.NoError(t, err)
	assert.Equal(t, "open", issue.State)
}

func TestTeamExpertRuntimeEnsureUsesHistoricalIssueEvidenceAcrossRuns(t *testing.T) {
	f := newExpertRuntimeFixture(t, "fix the recorded defect")
	for i := 1; i <= 3; i++ {
		f.attempt(t, i, "repair", nil, false)
	}
	require.NoError(t, f.s.Cancel(context.Background(), f.owner, f.run.ID))
	require.NoError(t, f.s.ReconcileQuiescence(context.Background(), f.owner, f.run.ID, "client1"))
	current := f.run
	current.ID, current.State = common.GetUUID(), "running"
	require.NoError(t, f.s.DB.Create(&current).Error)
	require.NoError(t, f.s.DB.Model(&model.TeamProject{}).Where("id = ?", current.ProjectID).Update("active_run_id", current.ID).Error)
	task, _ := prepareExpertRuntimeTask(t, f, current)
	require.NoError(t, f.s.EnsureExpertClaimForTask(context.Background(), f.owner, current.ID, task.ID))
	require.NoError(t, f.s.EnsureExpertClaimForTask(context.Background(), f.owner, current.ID, task.ID))
	var claim model.TeamExpertEscalation
	require.NoError(t, f.s.DB.Where("expert_task_id = ?", task.ID).First(&claim).Error)
	assert.Equal(t, current.ID, claim.RunID)
	assert.Equal(t, f.task.ID, claim.SourceTaskID, "the actual historical source task is retained across runs")
	require.NoError(t, ValidateExpertTaskClaimLocked(f.s.DB, current, task))
	var count int64
	require.NoError(t, f.s.DB.Model(&model.TeamExpertEscalation{}).Count(&count).Error)
	assert.EqualValues(t, 1, count)
}

func TestTeamExpertRuntimeReasonAloneCannotDispatch(t *testing.T) {
	f := newExpertRuntimeFixture(t, "inspect the defect")
	f.attempt(t, 1, "repair", nil, false)
	task, _ := prepareExpertRuntimeTask(t, f, f.run)
	requireTeamContextError(t, f.s.EnsureExpertClaimForTask(context.Background(), f.owner, f.run.ID, task.ID), "team_expert_escalation_not_eligible")
	var count int64
	require.NoError(t, f.s.DB.Model(&model.TeamExpertEscalation{}).Count(&count).Error)
	assert.Zero(t, count)
}

func TestTeamExpertRuntimeActualRoleACKCanFinishDiagnosisWithoutResolvingIssue(t *testing.T) {
	f := newExpertRuntimeFixture(t, "diagnose the repeatedly failing defect")
	var last *model.TeamIssueAttempt
	for i := 1; i <= 3; i++ {
		last = f.attempt(t, i, "repair", nil, false)
	}
	// Freeze the future expert assignment before its sibling hands off. Its
	// immutable quote/input must survive the ordinary receipt advancement.
	task, bundle := prepareExpertRuntimeTask(t, f, f.run)
	contexts := TeamContextService{DB: f.s.DB}
	primary, err := f.s.ReadRoleBundle(context.Background(), f.owner, f.run.ID, f.task.ID)
	require.NoError(t, err)
	primaryResult := dto.TeamRoleResult{SchemaVersion: 1, TaskID: f.task.ID, RoleKey: model.TeamRoleMainProgram, ContractVersion: model.TeamRoleContractVersion, InputSnapshotID: primary.Bundle.InputSnapshotID, ActivityKind: primary.Bundle.ActivityKind, Outcome: "failed", Summary: "three actual repairs still reproduce the defect", Evidence: []dto.TeamRoleEvidence{{Source: "tool_journal", Version: last.ResultDigest, ActualResultRef: "operation:" + last.ResultOperationID}}, Gaps: []dto.TeamRoleGapProposal{{GapKey: "unresolved-defect", Kind: "bug", MissingItem: "verified root cause", Impact: "regression remains failing", NextAction: "obtain bounded expert diagnosis", ResumeCondition: "diagnosis and subsequent repair verified"}}, NextRecipient: model.TeamRoleTechnicalExpert}
	body, err := common.Marshal(primaryResult)
	require.NoError(t, err)
	step := teamCompletedJSONStep(t, f.s, f.owner, f.grant, "primary-unresolved-report", body)
	candidate, err := f.s.SubmitRoleResult(context.Background(), f.owner, f.run.ID, TeamRoleSubmitRequest{GrantID: f.grant.GrantID, GrantToken: f.grant.Token, ClientInstanceID: "client1", ModelStepID: step.ID, Result: body})
	require.NoError(t, err)
	commitTeamRoleCandidate(t, f.s, contexts, f.owner, candidate)
	run, err := f.s.Read(context.Background(), f.owner, f.run.ID)
	require.NoError(t, err)
	f.run = *run
	assert.NotEqual(t, bundle.InputSnapshotID, run.InputSnapshotID)
	_, err = f.s.EvaluateAndClaimExpert(context.Background(), f.owner, f.claimInput(t))
	requireTeamContextError(t, err, "team_expert_quote_required")
	require.NoError(t, f.s.EnsureExpertClaimForTask(context.Background(), f.owner, run.ID, task.ID))
	grant, err := f.s.IssueGrant(context.Background(), f.owner, run.ID, task.ID, "client1")
	require.NoError(t, err)
	op := teamRecordedTestOperation(t, f.s, f.owner, grant, "expert-observation")
	result := dto.TeamRoleResult{SchemaVersion: 1, TaskID: task.ID, RoleKey: model.TeamRoleTechnicalExpert, ContractVersion: model.TeamRoleContractVersion, InputSnapshotID: bundle.InputSnapshotID, ActivityKind: bundle.ActivityKind, Outcome: "delivered", Summary: "diagnosis is supported by the actual observation; repair and regression remain required", Evidence: []dto.TeamRoleEvidence{{Source: "tool_journal", Version: op.ResultDigest, ActualResultRef: "operation:" + op.ID}}, NextRecipient: model.TeamRoleMainProgram}
	body, err = common.Marshal(result)
	require.NoError(t, err)
	step = teamCompletedJSONStep(t, f.s, f.owner, grant, "expert-diagnosis-report", body)
	candidate, err = f.s.SubmitRoleResult(context.Background(), f.owner, run.ID, TeamRoleSubmitRequest{GrantID: grant.GrantID, GrantToken: grant.Token, ClientInstanceID: "client1", ModelStepID: step.ID, Result: body})
	require.NoError(t, err)
	committed := commitTeamRoleCandidate(t, f.s, contexts, f.owner, candidate)
	assert.NotEqual(t, bundle.InputSnapshotID, committed.SnapshotID)
	var submission model.TeamRoleSubmission
	require.NoError(t, f.s.DB.Where("task_id = ?", task.ID).First(&submission).Error)
	assert.Equal(t, "locally_committed", submission.State)
	var claim model.TeamExpertEscalation
	require.NoError(t, f.s.DB.Where("expert_task_id = ?", task.ID).First(&claim).Error)
	observed, err := f.s.ReconcileExpertClaimsForRun(context.Background(), f.owner, run.ID)
	require.NoError(t, err)
	require.Len(t, observed, 1)
	assert.Equal(t, "diagnosed", observed[0].State)
	assert.Equal(t, claim.ID, observed[0].EscalationID)
	again, err := f.s.ReconcileExpertClaimsForRun(context.Background(), f.owner, run.ID)
	require.NoError(t, err)
	assert.Empty(t, again, "a repeated observation cannot create another diagnosis")
	require.NoError(t, f.s.DB.Where("id = ?", claim.ID).First(&claim).Error)
	assert.Equal(t, submission.ID, claim.ResultRef)
	issue, err := f.s.ReadIssue(context.Background(), f.owner, f.issue.ID)
	require.NoError(t, err)
	assert.Empty(t, issue.ActiveEscalationID)
	assert.Equal(t, "open", issue.State)
	current, err := f.s.Read(context.Background(), f.owner, run.ID)
	require.NoError(t, err)
	assert.Equal(t, "running", current.State, "diagnosis delivery does not finish the project")
}
