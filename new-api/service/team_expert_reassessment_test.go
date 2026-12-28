package service

import (
	"context"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestTeamExpertTwoRepairReassessmentReachesFrozenInput(t *testing.T) {
	f := newExpertRuntimeFixture(t, "reassess the same unresolved defect")
	first := f.attempt(t, 1, "repair", nil, false)
	second := f.attempt(t, 2, "repair", nil, false)
	task, bundle := prepareExpertRuntimeTask(t, f, f.run)
	require.NoError(t, f.s.EnsureExpertClaimForTask(context.Background(), f.owner, f.run.ID, task.ID))
	var claim model.TeamExpertEscalation
	require.NoError(t, f.s.DB.First(&claim, "issue_id = ?", f.issue.ID).Error)
	require.Equal(t, task.ID, claim.ExpertTaskID)
	require.Equal(t, bundle.QuoteRef, claim.QuoteID)
	var stored TeamExpertDecision
	require.NoError(t, common.Unmarshal([]byte(claim.DecisionJSON), &stored))
	require.True(t, stored.DiagnosisReassessmentRequired)
	require.Equal(t, []string{first.ID, second.ID}, stored.FailedRepairAttemptIDs)
	require.Len(t, bundle.Inputs, 1)
	var input struct {
		IssueID  string                   `json:"issue_id"`
		Policy   string                   `json:"diagnosis_reassessment_policy"`
		Attempts []model.TeamIssueAttempt `json:"attempts"`
	}
	require.NoError(t, common.Unmarshal([]byte(bundle.Inputs[0].Body), &input))
	require.Equal(t, f.issue.ID, input.IssueID)
	require.Contains(t, input.Policy, "alternative explanation")
	require.Contains(t, input.Policy, "dependency direction and completion definition")
	require.Contains(t, input.Policy, "smallest check")
	require.Len(t, input.Attempts, 2)
	require.Contains(t, bundle.Inputs[0].Body, "operation:"+first.ResultOperationID)
	require.Contains(t, bundle.Inputs[0].Body, "operation:"+second.ResultOperationID)
	// No new issue, generation or business success is manufactured by escalation.
	current, err := f.s.ReadIssue(context.Background(), f.owner, f.issue.ID)
	require.NoError(t, err)
	require.Equal(t, "open", current.State)
	require.Equal(t, f.issue.CreatedAt, current.CreatedAt)
	require.Equal(t, f.issue.AcceptanceVersion, current.AcceptanceVersion)
	run, err := f.s.Read(context.Background(), f.owner, f.run.ID)
	require.NoError(t, err)
	require.Zero(t, run.StartedModelSteps)
	require.Zero(t, run.ReservedQuota)
	require.Zero(t, run.SettledQuota)
}
