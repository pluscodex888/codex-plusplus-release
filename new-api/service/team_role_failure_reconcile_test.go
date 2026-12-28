package service

import (
	"context"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
	"testing"
)

func verifiedRoleFailureFixture(t *testing.T) (*TeamRoleRelay, TeamVerifiedRoleFailure, model.TeamRun) {
	t.Helper()
	o, info := roleRelayFixture(t)
	_, err := o.Reserve(context.Background(), info)
	require.NoError(t, err)
	require.NoError(t, o.BeginWireSend(context.Background(), "responses", o.Authorization.Request))
	o.Billing.recordBilling(0, nil)
	require.NoError(t, o.Finish(context.Background()))
	var run model.TeamRun
	var step model.TeamModelStep
	var claim model.TeamRoleRelayAttempt
	require.NoError(t, o.Service.DB.First(&run, "id = ?", o.Authorization.Run.ID).Error)
	require.NoError(t, o.Service.DB.First(&step, "id = ?", o.Step.ID).Error)
	require.NoError(t, o.Service.DB.First(&claim, "id = ?", o.Step.ID).Error)
	p := TeamVerifiedRoleFailure{Schema: "team-verified-role-failure/v1", RunID: run.ID, StepID: step.ID, ClaimID: claim.ClaimID, RequestDigest: step.RequestDigest, WireDigest: claim.WireDigest, SourceEventSequence: run.EventSequence, ExternalRequestID: "synthetic-refusal", HTTPStatus: 403, RejectionCode: "raw_egress_fingerprint_rejected", ResponseSHA256: TeamBytesDigest([]byte("complete refusal")), BillingReceiptSHA256: TeamBytesDigest([]byte("refunded")), ClosedExecutionSHA256: TeamBytesDigest([]byte("closed")), BillingState: "refunded"}
	return o, p, run
}

func TestVerifiedRoleFailurePreservesBudgetTaskHistoryAndIsIdempotent(t *testing.T) {
	o, p, before := verifiedRoleFailureFixture(t)
	s := o.Service
	owner := o.Authorization.Owner
	var taskBefore model.TeamTask
	require.NoError(t, s.DB.First(&taskBefore, "id = ?", o.Authorization.Task.ID).Error)
	result, err := s.ReconcileVerifiedRoleFailure(t.Context(), owner, p)
	require.NoError(t, err)
	require.Equal(t, before.ReservedQuota, result.ReleasedQuota)
	var after model.TeamRun
	var step model.TeamModelStep
	var taskAfter model.TeamTask
	require.NoError(t, s.DB.First(&after, "id = ?", before.ID).Error)
	require.NoError(t, s.DB.First(&step, "id = ?", p.StepID).Error)
	require.NoError(t, s.DB.First(&taskAfter, "id = ?", taskBefore.ID).Error)
	require.Equal(t, "paused", after.State)
	require.Zero(t, after.ReservedQuota)
	require.Equal(t, before.SettledQuota, after.SettledQuota)
	require.Equal(t, before.StartedModelSteps, after.StartedModelSteps)
	require.Equal(t, before.MaxModelSteps, after.MaxModelSteps)
	require.Equal(t, before.MaxCostQuota, after.MaxCostQuota)
	require.Equal(t, taskBefore, taskAfter)
	require.Equal(t, "failed", step.State)
	require.Zero(t, step.ReservedQuota)
	require.Empty(t, step.ResponseJSON)
	again, err := s.ReconcileVerifiedRoleFailure(t.Context(), owner, p)
	require.NoError(t, err)
	require.True(t, again.AlreadyReconciled)
	var final model.TeamRun
	require.NoError(t, s.DB.First(&final, "id = ?", before.ID).Error)
	require.Equal(t, after, final)
	p.BillingReceiptSHA256 = TeamBytesDigest([]byte("different proof"))
	_, err = s.ReconcileVerifiedRoleFailure(t.Context(), owner, p)
	require.Error(t, err)
}

func TestVerifiedRoleFailureRejectsUnprovenOrForeignEvidence(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*TeamVerifiedRoleFailure)
	}{
		{"missing refund", func(p *TeamVerifiedRoleFailure) { p.BillingState = "pending" }},
		{"pending usage", func(p *TeamVerifiedRoleFailure) { p.UsagePending = true }},
		{"charged", func(p *TeamVerifiedRoleFailure) { p.ActualQuota = 1 }},
		{"missing executor closure", func(p *TeamVerifiedRoleFailure) { p.ClosedExecutionSHA256 = "" }},
		{"foreign request", func(p *TeamVerifiedRoleFailure) { p.RequestDigest = TeamBytesDigest([]byte("other")) }},
		{"foreign wire", func(p *TeamVerifiedRoleFailure) { p.WireDigest = TeamBytesDigest([]byte("other")) }},
		{"foreign claim", func(p *TeamVerifiedRoleFailure) { p.ClaimID = "other" }},
		{"stale event", func(p *TeamVerifiedRoleFailure) { p.SourceEventSequence-- }},
		{"uncertain server failure", func(p *TeamVerifiedRoleFailure) { p.HTTPStatus = 502 }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			o, p, before := verifiedRoleFailureFixture(t)
			c.mutate(&p)
			_, err := o.Service.ReconcileVerifiedRoleFailure(t.Context(), o.Authorization.Owner, p)
			require.Error(t, err)
			var after model.TeamRun
			require.NoError(t, o.Service.DB.First(&after, "id = ?", before.ID).Error)
			require.Equal(t, before, after)
		})
	}
	t.Run("foreign owner", func(t *testing.T) {
		o, p, _ := verifiedRoleFailureFixture(t)
		_, err := o.Service.ReconcileVerifiedRoleFailure(t.Context(), TeamOwner{UserID: 999, AnswerUserID: "other"}, p)
		require.Error(t, err)
	})
}
