package service

import (
	"context"
	"errors"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestTeamIssueObserverRegistersStableFailureAcrossNamesAndRuns(t *testing.T) {
	f := newExpertRuntimeFixture(t, "track actual failures")
	fingerprint := TeamBytesDigest([]byte("test:orders:reject-negative-total"))
	op := f.operation(t, "first-actual-failure", "exec", TeamExpertToolJournal{FaultFingerprint: fingerprint, TestOutcome: "fail"})
	observed, err := f.s.ObserveTeamIssueToolResult(context.Background(), f.owner, op.ID)
	require.NoError(t, err)
	require.Equal(t, "registered", observed.Status)
	require.Equal(t, "open", observed.State)
	require.NotEmpty(t, observed.IssueID)
	require.NotEmpty(t, observed.AcceptanceVersion)
	for range 2 {
		replayed, e := f.s.ObserveTeamIssueToolResult(context.Background(), f.owner, op.ID)
		require.NoError(t, e)
		assert.Equal(t, observed, replayed)
	}
	newRun := f.run
	newRun.ID = common.GetUUID()
	require.NoError(t, f.s.DB.Create(&newRun).Error)
	newTask := f.task
	newTask.ID, newTask.RunID, newTask.TaskKey = common.GetUUID(), newRun.ID, "renamed-follow-up-task"
	require.NoError(t, f.s.DB.Create(&newTask).Error)
	// A historical run fixture changes only execution identity, not the actual
	// fault signature or immutable acceptance criteria.
	newOp := *op
	newOp.ID, newOp.RunID, newOp.TaskID = common.GetUUID(), newRun.ID, newTask.ID
	require.NoError(t, f.s.DB.Create(&newOp).Error)
	continued, err := f.s.ObserveTeamIssueToolResult(context.Background(), f.owner, newOp.ID)
	require.NoError(t, err)
	assert.Equal(t, observed.IssueID, continued.IssueID)
	assert.Equal(t, observed.AcceptanceVersion, continued.AcceptanceVersion)
	var issue model.TeamIssue
	require.NoError(t, f.s.DB.First(&issue, "id = ?", observed.IssueID).Error)
	assert.Equal(t, op.ID, issue.InitialEvidenceID)
	assert.Equal(t, f.run.ID, issue.InitialRunID)
	var count int64
	require.NoError(t, f.s.DB.Model(&model.TeamIssue{}).Where("fault_fingerprint = ?", fingerprint).Count(&count).Error)
	assert.EqualValues(t, 1, count)
	require.NoError(t, f.s.DB.Model(&model.TeamIssueAttempt{}).Where("issue_id = ?", issue.ID).Count(&count).Error)
	assert.Zero(t, count, "an observed first failure is not a completed repair attempt")
}

func TestTeamIssueObserverRecordsOnlyActualPairedAttemptAndRetriesWithoutToolReplay(t *testing.T) {
	f := newExpertRuntimeFixture(t, "verify the actual patch")
	duration := int64(60000)
	action := f.operation(t, "actual-patch", "apply_patch", TeamExpertToolJournal{IssueID: f.issue.ID, AcceptanceVersion: f.issue.AcceptanceVersion, ActionKind: "repair", Hypothesis: "guard the observed boundary", CodeVersion: "revision-one", ActiveDurationMS: &duration})
	observed, err := f.s.ObserveTeamIssueToolResult(context.Background(), f.owner, action.ID)
	require.NoError(t, err)
	assert.Equal(t, "not_eligible", observed.Status)
	assert.Contains(t, observed.MissingFields, "action_operation_id")
	verification := f.operation(t, "actual-regression", "exec", TeamExpertToolJournal{IssueID: f.issue.ID, AcceptanceVersion: f.issue.AcceptanceVersion, ActionOperationID: action.ID, CodeVersion: "revision-one", TestOutcome: "fail"})
	require.NoError(t, f.s.DB.Callback().Create().Before("gorm:create").Register("test_issue_observer_storage_failure", func(tx *gorm.DB) {
		if tx.Statement.Table == "team_issue_attempts" {
			tx.AddError(errors.New("temporary issue storage failure"))
		}
	}))
	t.Cleanup(func() { _ = f.s.DB.Callback().Create().Remove("test_issue_observer_storage_failure") })
	_, err = f.s.ObserveTeamIssueToolResult(context.Background(), f.owner, verification.ID)
	require.ErrorContains(t, err, "temporary issue storage failure")
	var persisted model.TeamToolOperation
	require.NoError(t, f.s.DB.First(&persisted, "id = ?", verification.ID).Error)
	assert.Equal(t, "completed", persisted.State)
	assert.Equal(t, verification.ResultDigest, persisted.ResultDigest)
	assert.Equal(t, verification.ResultJSON, persisted.ResultJSON)
	var count int64
	require.NoError(t, f.s.DB.Model(&model.TeamIssueAttempt{}).Count(&count).Error)
	assert.Zero(t, count)
	require.NoError(t, f.s.DB.Callback().Create().Remove("test_issue_observer_storage_failure"))
	for range 2 {
		observed, err = f.s.ObserveTeamIssueToolResult(context.Background(), f.owner, verification.ID)
		require.NoError(t, err)
		assert.Equal(t, "attempt_recorded", observed.Status)
		assert.Equal(t, f.issue.ID, observed.IssueID)
	}
	require.NoError(t, f.s.DB.Model(&model.TeamIssueAttempt{}).Count(&count).Error)
	assert.EqualValues(t, 1, count)
	var attempt model.TeamIssueAttempt
	require.NoError(t, f.s.DB.First(&attempt).Error)
	assert.Equal(t, action.ID, attempt.ActionOperationID)
	assert.Equal(t, verification.ID, attempt.ResultOperationID)
	assert.EqualValues(t, 60000, attempt.EffectiveMilliseconds)
	assert.Equal(t, "failed", attempt.ResultState, "test failure is distinct from a successfully completed test process")
}

func TestTeamIssueObserverMissingEvidenceDoesNotInventIssuesOrAttempts(t *testing.T) {
	f := newExpertRuntimeFixture(t, "do not invent failed repairs")
	for _, tc := range []struct {
		name, reason string
		facts        TeamExpertToolJournal
	}{
		{"no-fingerprint", "issue_metadata_missing", TeamExpertToolJournal{TestOutcome: "fail"}},
		{"model-label-not-fingerprint", "stable_fault_fingerprint_required", TeamExpertToolJournal{FaultFingerprint: "task-name-or-run-id", TestOutcome: "fail"}},
		{"no-actual-failure", "actual_failure_required", TeamExpertToolJournal{FaultFingerprint: TeamBytesDigest([]byte("real-failure-id")), TestOutcome: "pass"}},
		{"environment-wait", "actual_failure_required", TeamExpertToolJournal{FaultFingerprint: TeamBytesDigest([]byte("unavailable-service")), TestOutcome: "fail", EnvironmentBlocked: true}},
		{"issue-without-verification", "verification_metadata_missing", TeamExpertToolJournal{IssueID: f.issue.ID}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			op := f.operation(t, tc.name, "exec", tc.facts)
			result, err := f.s.ObserveTeamIssueToolResult(context.Background(), f.owner, op.ID)
			require.NoError(t, err)
			assert.Equal(t, "not_eligible", result.Status)
			assert.Equal(t, tc.reason, result.Reason)
			var persisted model.TeamToolOperation
			require.NoError(t, f.s.DB.First(&persisted, "id = ?", op.ID).Error)
			assert.Equal(t, "completed", persisted.State)
		})
	}
	var count int64
	require.NoError(t, f.s.DB.Model(&model.TeamIssue{}).Count(&count).Error)
	assert.EqualValues(t, 1, count, "only the existing fixture issue remains")
	require.NoError(t, f.s.DB.Model(&model.TeamIssueAttempt{}).Count(&count).Error)
	assert.Zero(t, count)
	pending, err := f.s.AdmitToolOperation(context.Background(), f.owner, f.grant.GrantID, f.grant.Token, "client1", "pending-operation", "exec", []byte(`{"action":"pending"}`))
	require.NoError(t, err)
	require.NoError(t, f.s.RecordToolResult(context.Background(), f.owner, pending.ID, "client1", []byte(`{"fault_fingerprint":"untrusted","test_outcome":"fail"}`), "unknown"))
	result, err := f.s.ObserveTeamIssueToolResult(context.Background(), f.owner, pending.ID)
	require.NoError(t, err)
	assert.Equal(t, "operation_not_terminal", result.Reason)
}

func TestTeamIssueObserverRejectsFingerprintResetAndWrongOwner(t *testing.T) {
	f := newExpertRuntimeFixture(t, "preserve the issue identity")
	action := f.operation(t, "actual-action", "apply_patch", TeamExpertToolJournal{IssueID: f.issue.ID, AcceptanceVersion: f.issue.AcceptanceVersion, ActionKind: "repair", Hypothesis: "verify the same failure", CodeVersion: "code-one"})
	result := f.operation(t, "reset-fingerprint", "exec", TeamExpertToolJournal{ActionOperationID: action.ID, FaultFingerprint: TeamBytesDigest([]byte("attempted-new-identity")), TestOutcome: "fail"})
	observation, err := f.s.ObserveTeamIssueToolResult(context.Background(), f.owner, result.ID)
	requireTeamContextError(t, err, "team_issue_fingerprint_conflict")
	assert.Equal(t, f.issue.ID, observation.IssueID)
	_, err = f.s.ObserveTeamIssueToolResult(context.Background(), TeamOwner{UserID: 2, AnswerUserID: "other"}, result.ID)
	requireTeamContextError(t, err, "team_run_not_found")
	require.NoError(t, f.s.DB.Model(&model.TeamToolOperation{}).Where("id = ?", result.ID).Update("result_json", `{"test_outcome":"pass"}`).Error)
	_, err = f.s.ObserveTeamIssueToolResult(context.Background(), f.owner, result.ID)
	requireTeamContextError(t, err, "team_issue_evidence_invalid")
}

func TestTeamProjectIssueProjectionUsesOwnedActualEvidence(t *testing.T) {
	f := newExpertRuntimeFixture(t, "plan from actual open issues")
	for i := 1; i <= 3; i++ {
		f.attempt(t, i, "repair", nil, false)
	}
	projection, err := f.s.ProjectIssueProjection(context.Background(), f.owner, f.run.ID)
	require.NoError(t, err)
	require.Len(t, projection, 1)
	assert.Equal(t, f.issue.ID, projection[0].IssueID)
	assert.Equal(t, "issue:"+f.issue.ID, projection[0].EvidenceRef)
	assert.Equal(t, f.task.ID, projection[0].SourceTaskID)
	assert.Equal(t, "code-3", projection[0].LatestCodeVersion)
	assert.Equal(t, 3, projection[0].ValidFailedAttempts)
	assert.Equal(t, 3, projection[0].RecentNoProgressRounds)
	assert.True(t, projection[0].CurrentReproductionFailing)
	assert.Zero(t, projection[0].EffectiveSeconds)
	assert.NotEmpty(t, projection[0].EvidenceDigest)
	assert.True(t, projection[0].EvidenceChangedSinceLastEscalation)
	claim, err := f.s.EvaluateAndClaimExpert(context.Background(), f.owner, f.claimInput(t))
	require.NoError(t, err)
	require.NotNil(t, claim.Escalation)
	projection, err = f.s.ProjectIssueProjection(context.Background(), f.owner, f.run.ID)
	require.NoError(t, err)
	require.Len(t, projection, 1)
	assert.Equal(t, claim.Escalation.ID, projection[0].ActiveEscalationID)
	assert.False(t, projection[0].EvidenceChangedSinceLastEscalation)
	_, err = f.s.ProjectIssueProjection(context.Background(), TeamOwner{UserID: 2, AnswerUserID: "other"}, f.run.ID)
	requireTeamContextError(t, err, "team_run_not_found")
	otherRun := f.run
	otherRun.ID, otherRun.ProjectID = common.GetUUID(), "other-project"
	require.NoError(t, f.s.DB.Create(&otherRun).Error)
	other, err := f.s.ProjectIssueProjection(context.Background(), f.owner, otherRun.ID)
	require.NoError(t, err)
	assert.NotNil(t, other)
	assert.Empty(t, other, "same owner in a different project cannot inherit issue evidence")
	require.NoError(t, f.s.DB.Model(&model.TeamIssue{}).Where("id = ?", f.issue.ID).Update("state", "resolved").Error)
	closed, err := f.s.ProjectIssueProjection(context.Background(), f.owner, f.run.ID)
	require.NoError(t, err)
	assert.Empty(t, closed, "planner projection includes only persisted open issues")
}
