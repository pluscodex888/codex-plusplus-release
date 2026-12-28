package service

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTeamLoopMaintenanceClassificationKeepsPendingUnknown(t *testing.T) {
	rows := []TeamLoopObservation{loopReviewObservation("unverified-one", 100), loopReviewObservation("unverified-two", 200), loopReviewObservation("busy", 300)}
	rows[0].FailureCode = "team_git_remote_verification_pending"
	rows[1].FailureCode = "team_git_push_not_verified"
	rows[2].FailureCode = "team_execution_git_busy"
	before := append([]TeamLoopObservation(nil), rows...)
	result, err := ReviewTeamWorkflowLoops("owner", "project", teamLoopMaintenanceWorkflow, rows)
	require.NoError(t, err)
	assert.Zero(t, result.ActualFailureCount)
	assert.Equal(t, 2, result.UnknownCount)
	assert.Equal(t, 1, result.BlockedCount)
	assert.Equal(t, 3, result.OutcomeCorrections)
	assert.Empty(t, result.Findings)
	assert.Equal(t, before, rows, "stored source facts are not rewritten")
	assert.Equal(t, "maintenance_failure_receipts_only", result.AttemptCoverage)
	assert.False(t, result.ExecutionAuthority)
}

func TestTeamLoopMaintenanceClassificationDoesNotInventFullAttemptWindow(t *testing.T) {
	rows := []TeamLoopObservation{loopReviewObservation("real-one", 100), loopReviewObservation("real-two", 200), loopReviewObservation("real-three", 300)}
	for i := range rows {
		rows[i].InputIdentityStatus = "unverified"
	}
	result, err := ReviewTeamWorkflowLoops("owner", "project", teamLoopMaintenanceWorkflow, rows)
	require.NoError(t, err)
	assert.Equal(t, 3, result.ActualFailureCount)
	require.NotEmpty(t, result.Findings)
	for _, finding := range result.Findings {
		assert.Equal(t, "repeated_node_failure", finding.Code)
		assert.Contains(t, finding.NextAction, "successful and unknown attempts")
	}
	assert.Equal(t, "maintenance_failure_receipts_only", result.AttemptCoverage)
}

func TestTeamLoopMaintenanceClassificationOtherWorkflowsUnchanged(t *testing.T) {
	rows := []TeamLoopObservation{loopReviewObservation("one", 100), loopReviewObservation("two", 200), loopReviewObservation("three", 300)}
	for i := range rows {
		rows[i].FailureCode = "team_git_remote_verification_pending"
	}
	result, err := ReviewTeamWorkflowLoops("owner", "project", "external-workflow", rows)
	require.NoError(t, err)
	assert.Equal(t, 3, result.ActualFailureCount)
	assert.Zero(t, result.OutcomeCorrections)
	assert.Empty(t, result.AttemptCoverage)
	found := false
	for _, finding := range result.Findings {
		if finding.Code == "adjacent_failure_concentration" {
			found = true
		}
	}
	assert.True(t, found)
}
