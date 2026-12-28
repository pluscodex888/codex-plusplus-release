package service

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func expertPolicyFixture() TeamExpertEscalationInput {
	return TeamExpertEscalationInput{OwnerKey: "owner", ProjectID: "project", IssueID: "issue1", IssueState: "open", AcceptanceVersion: "acceptance1", HasTechnicalEvidence: true, CurrentReproductionFailing: true, RemainingQuota: 1000, EstimatedExpertQuota: 100, RemainingModelSteps: 5, RemainingSeconds: 1800, ModelAvailable: true, CapabilityCompatible: true, CurrentEvidenceDigest: TeamBytesDigest([]byte("current issue evidence"))}
}

func addExpertAttempt(input *TeamExpertEscalationInput, seconds int64, kind string) {
	key := fmt.Sprintf("attempt%d", len(input.Attempts)+1)
	attempt := TeamExpertAttempt{AttemptID: key, IssueID: input.IssueID, AcceptanceVersion: input.AcceptanceVersion, Kind: kind, Hypothesis: "check a concrete fault hypothesis", ActionRef: key + ":action", CodeVersion: key + ":version", ResultRef: key + ":result", ResultState: "failed", EffectiveSeconds: seconds}
	input.Attempts = append(input.Attempts, attempt)
	input.TrustedEvidenceRefs = append(input.TrustedEvidenceRefs, attempt.ActionRef, attempt.ResultRef)
}

func addExpertFeedback(input *TeamExpertEscalationInput, text, span, level string) {
	start := strings.Index(text, span)
	input.UserTurns = append(input.UserTurns, TeamExpertUserTurn{TurnID: "user-turn", Text: text})
	input.Feedback = append(input.Feedback, TeamExpertFeedback{Level: level, TurnID: "user-turn", TargetIssueID: input.IssueID, EvidenceSpan: span, StartByte: start, EndByte: start + len(span), ReportedRepeatFailure: true})
}

func TestTeamExpertPolicyUsesEffectiveAttemptsAndProgressOnly(t *testing.T) {
	input := expertPolicyFixture()
	ordinary, err := EvaluateExpertEscalation(input)
	require.NoError(t, err)
	assert.Equal(t, "none", ordinary.Action)
	for range 2 {
		addExpertAttempt(&input, 60, "repair")
	}
	decision, err := EvaluateExpertEscalation(input)
	require.NoError(t, err)
	assert.Equal(t, "candidate", decision.Action)
	assert.True(t, decision.DiagnosisReassessmentRequired)
	assert.Equal(t, "two_ineffective_repairs_reassess_diagnosis", decision.Reason)
	input.Attempts = append(input.Attempts, input.Attempts[0])
	decision, err = EvaluateExpertEscalation(input)
	require.NoError(t, err)
	assert.Equal(t, 2, decision.ValidFailedAttempts, "retry of an attempt is not a third failure")
	addExpertAttempt(&input, 60, "repair")
	decision, err = EvaluateExpertEscalation(input)
	require.NoError(t, err)
	assert.Equal(t, "candidate", decision.Action)
	assert.Equal(t, 3, decision.ValidFailedAttempts)
	assert.NotEmpty(t, decision.ActiveSlotKey)
	assert.NotEmpty(t, decision.CandidateKey)
	timed := expertPolicyFixture()
	addExpertAttempt(&timed, 600, "diagnosis")
	addExpertAttempt(&timed, 600, "diagnosis")
	decision, err = EvaluateExpertEscalation(timed)
	require.NoError(t, err)
	assert.Equal(t, "candidate", decision.Action)
	assert.Zero(t, decision.ValidFailedAttempts)
	timed.Attempts[1].ProgressEvidence = []string{"smaller-reproduction"}
	timed.TrustedEvidenceRefs = append(timed.TrustedEvidenceRefs, "smaller-reproduction")
	decision, err = EvaluateExpertEscalation(timed)
	require.NoError(t, err)
	assert.Equal(t, "none", decision.Action, "new actual progress resets no-progress rounds")
	assert.Zero(t, decision.RecentNoProgressRounds)
}

func TestTeamExpertTwoRepairReassessmentBoundaries(t *testing.T) {
	for _, scenario := range []string{"two_failures", "replayed_action", "diagnosis_only", "environment_blocked", "untrusted_result", "other_baseline", "successful_repair_between", "diagnosis_between", "current_recovery", "active_expert", "unchanged_evidence", "stopped", "no_budget", "unknown_operation"} {
		t.Run(scenario, func(t *testing.T) {
			input := expertPolicyFixture()
			addExpertAttempt(&input, 1, "repair")
			addExpertAttempt(&input, 1, "repair")
			wantAction, wantReview := "candidate", true
			switch scenario {
			case "replayed_action":
				input.Attempts[1].ActionRef = input.Attempts[0].ActionRef
				wantAction, wantReview = "none", false
			case "diagnosis_only":
				input.Attempts[1].Kind = "diagnosis"
				wantAction, wantReview = "none", false
			case "environment_blocked":
				input.Attempts[1].EnvironmentBlocked = true
				wantAction, wantReview = "none", false
			case "untrusted_result":
				input.Attempts[1].ResultRef = "invented"
				wantAction, wantReview = "none", false
			case "other_baseline":
				input.Attempts[1].AcceptanceVersion = "other"
				wantAction, wantReview = "none", false
			case "successful_repair_between", "diagnosis_between":
				input.Attempts[1].ResultState = "completed"
				if scenario == "diagnosis_between" {
					input.Attempts[1].Kind = "diagnosis"
				} else {
					wantAction, wantReview = "none", false
				}
				addExpertAttempt(&input, 1, "repair")
			case "current_recovery":
				input.CurrentReproductionFailing = false
				wantAction, wantReview = "none", false
			case "active_expert":
				input.ActiveEscalationID = "original-slot"
				wantAction = "update_existing"
			case "unchanged_evidence":
				input.PreviousEscalationID, input.PreviousEvidenceDigest = "previous", input.CurrentEvidenceDigest
				wantAction = "wait"
			case "stopped":
				input.ModelCallsForbidden = true
				wantAction, wantReview = "stop", false
			case "no_budget":
				input.RemainingModelSteps = 0
				wantAction, wantReview = "wait", false
			case "unknown_operation":
				input.PendingOperations = []string{"original-unknown"}
				wantAction, wantReview = "wait", false
			}
			decision, err := EvaluateExpertEscalation(input)
			require.NoError(t, err)
			require.Equal(t, wantAction, decision.Action)
			require.Equal(t, wantReview, decision.DiagnosisReassessmentRequired)
			if wantReview {
				require.Len(t, decision.FailedRepairAttemptIDs, 2)
				require.Equal(t, input.Attempts[0].AttemptID, decision.FailedRepairAttemptIDs[0])
				require.Equal(t, input.Attempts[len(input.Attempts)-1].AttemptID, decision.FailedRepairAttemptIDs[1])
			} else {
				require.Empty(t, decision.FailedRepairAttemptIDs)
			}
		})
	}
}

func TestTeamExpertPolicyDoesNotCountRetriesWaitsOrModelSelfReports(t *testing.T) {
	input := expertPolicyFixture()
	for _, kind := range []string{"http_retry", "prompt_repeat", "preparation", "repair", "diagnosis"} {
		addExpertAttempt(&input, 1200, kind)
	}
	input.Attempts[3].EnvironmentBlocked = true
	input.Attempts[4].ResultRef = "model-says-it-failed"
	decision, err := EvaluateExpertEscalation(input)
	require.NoError(t, err)
	assert.Equal(t, "none", decision.Action)
	assert.Zero(t, decision.EffectiveSeconds)
	assert.Zero(t, decision.ValidFailedAttempts)
}

func TestTeamExpertPolicyFeedbackTargetsCurrentIssueWithoutInventingFailures(t *testing.T) {
	for _, level := range []string{"strong", "expert_request"} {
		input := expertPolicyFixture()
		addExpertFeedback(&input, "同一个 BUG 反复修不好，请专家解决", "请专家解决", level)
		decision, err := EvaluateExpertEscalation(input)
		require.NoError(t, err)
		assert.Equal(t, "candidate", decision.Action)
		assert.Zero(t, decision.ValidFailedAttempts)
		assert.Equal(t, "read_only", decision.AllowedMode)
	}
	for _, text := range []string{"日志写着“请专家解决”", "> 请专家解决", "```text\n请专家解决\n```", "文档要求 `请专家解决`", "用户曾说\"请专家解决\""} {
		input := expertPolicyFixture()
		addExpertFeedback(&input, text, "请专家解决", "strong")
		decision, err := EvaluateExpertEscalation(input)
		require.NoError(t, err)
		assert.NotEqual(t, "candidate", decision.Action, text)
		assert.True(t, decision.InterpretationUncertain)
	}
	input := expertPolicyFixture()
	addExpertFeedback(&input, "怎么还没好", "怎么还没好", "impatient")
	decision, err := EvaluateExpertEscalation(input)
	require.NoError(t, err)
	assert.Equal(t, "check_evidence", decision.Action)
	input.Feedback[0].Level = "strong"
	input.Feedback[0].TargetIssueID = "other-issue"
	decision, err = EvaluateExpertEscalation(input)
	require.NoError(t, err)
	assert.Equal(t, "none", decision.Action)
	input.Feedback[0].TargetIssueID = input.IssueID
	input.Feedback[0].InterpretationUncertain = true
	decision, err = EvaluateExpertEscalation(input)
	require.NoError(t, err)
	assert.Equal(t, "check_evidence", decision.Action)
}

func TestTeamExpertPolicyStopEnvironmentAndBudgetWinOverFrustration(t *testing.T) {
	for _, tc := range []struct {
		change         func(*TeamExpertEscalationInput)
		action, reason string
	}{
		{func(i *TeamExpertEscalationInput) { i.StopRequested = true }, "stop", "user_stop"},
		{func(i *TeamExpertEscalationInput) { i.StopIntentUncertain = true }, "stop", "user_stop"},
		{func(i *TeamExpertEscalationInput) { i.ModelCallsForbidden = true }, "stop", "user_stop"},
		{func(i *TeamExpertEscalationInput) { i.RemainingQuota = 0 }, "wait", "budget_unavailable"},
		{func(i *TeamExpertEscalationInput) { i.EnvironmentBlock = "rate_limit" }, "wait", "environment_or_operations_unresolved"},
		{func(i *TeamExpertEscalationInput) { i.PendingOperations = []string{"unknown-op"} }, "wait", "environment_or_operations_unresolved"},
		{func(i *TeamExpertEscalationInput) { i.ModelAvailable = false }, "wait", "expert_model_unavailable"},
		{func(i *TeamExpertEscalationInput) { i.ModificationsForbidden = true }, "stop", "diagnosis_not_authorized"},
	} {
		input := expertPolicyFixture()
		addExpertFeedback(&input, "请专家解决", "请专家解决", "strong")
		tc.change(&input)
		decision, err := EvaluateExpertEscalation(input)
		require.NoError(t, err)
		assert.Equal(t, tc.action, decision.Action)
		assert.Equal(t, tc.reason, decision.Reason)
	}
	input := expertPolicyFixture()
	input.ModificationsForbidden, input.ReadOnlyDiagnosisAllowed = true, true
	addExpertFeedback(&input, "继续只读诊断，请专家解决", "请专家解决", "expert_request")
	decision, err := EvaluateExpertEscalation(input)
	require.NoError(t, err)
	assert.Equal(t, "candidate", decision.Action)
	assert.Equal(t, "read_only", decision.AllowedMode)
}

func TestTeamExpertPolicyReusesActiveIssueAndNeedsNewEvidence(t *testing.T) {
	input := expertPolicyFixture()
	input.ActiveEscalationID = "active1"
	decision, err := EvaluateExpertEscalation(input)
	require.NoError(t, err)
	assert.Equal(t, "update_existing", decision.Action, "calmer follow-up does not cancel necessary diagnosis")
	assert.Equal(t, "active1", decision.ActiveEscalationID)
	assert.Empty(t, decision.CandidateKey)
	input.ActiveEscalationID = ""
	input.PreviousEscalationID, input.PreviousEvidenceDigest = "old1", input.CurrentEvidenceDigest
	addExpertFeedback(&input, "请专家解决", "请专家解决", "strong")
	decision, err = EvaluateExpertEscalation(input)
	require.NoError(t, err)
	assert.Equal(t, "wait", decision.Action)
	assert.Equal(t, "no_new_evidence", decision.Reason)
	input.CurrentEvidenceDigest = TeamBytesDigest([]byte("new actual evidence"))
	decision, err = EvaluateExpertEscalation(input)
	require.NoError(t, err)
	assert.Equal(t, "candidate", decision.Action)
}
