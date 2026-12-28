package service

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestTeamPlannerPreparedExpiryAfterCancellation(t *testing.T) {
	for _, test := range []string{"same-run-success", "owner-not-exited", "sent-step", "wrong-marker", "user-stopped"} {
		t.Run(test, func(t *testing.T) {
			s, owner, old, cancelAuth := canceledResumeFixture(t)
			ctx := context.Background()
			prior, err := s.ResumeCanceledPlanner(ctx, owner, cancelAuth)
			require.NoError(t, err)
			a, _, err := s.Prepare(ctx, owner, old.RunID, prior.Key)
			require.NoError(t, err)
			claimed, err := s.Claim(ctx, a)
			require.NoError(t, err)
			require.True(t, claimed)
			s.now = func() time.Time { return time.Unix(a.ClaimExpiresAt+1, 0) }
			var run model.TeamRun
			require.NoError(t, s.DB.First(&run, "id = ?", old.RunID).Error)
			scope, err := TeamPlannerPreparedExpiryScopeDigest(run)
			require.NoError(t, err)
			raw, err := common.Marshal(a)
			require.NoError(t, err)
			digest, err := TeamJSONDigest(raw)
			require.NoError(t, err)
			auth := TeamPlannerPreparedExpiryAuthorization{RecoveryID: "verified-never-sent-window", ExpectedAttempt: *a, PriorMarker: PlannerCancellationResumeProjection(*prior), Evidence: TeamPlannerPreparedExpiryEvidence{
				Schema: "team-planner-prepared-expiry-evidence/v1", Source: "verified_closed_execution",
				ClosureDigest: strings.Repeat("a", 64), LedgerDigest: strings.Repeat("b", 64), SnapshotDigest: strings.Repeat("c", 64), AuthorityDigest: strings.Repeat("d", 64), AttemptDigest: digest, ScopeDigest: scope,
				ClosedAt: a.AttemptStartedAt, OwnerExited: true, AuthorityRevoked: true, LedgerClosed: true, NeverReserved: true, NeverSent: true, LedgerRequestsBefore: 1, LedgerRequestsAfter: 1,
			}}
			switch test {
			case "owner-not-exited":
				auth.Evidence.OwnerExited = false
			case "sent-step":
				require.NoError(t, s.DB.Model(&model.TeamModelStep{}).Where("id = ?", a.ID).Update("sent_at", a.AttemptStartedAt).Error)
			case "wrong-marker":
				auth.PriorMarker.RecoveryID = "wrong"
			case "user-stopped":
				require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", run.ID).Update("state", "cancelled").Error)
			}
			result, err := s.ResumeExpiredPrepared(ctx, owner, auth)
			if test != "same-run-success" {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			replay, err := s.ResumeExpiredPrepared(ctx, owner, auth)
			require.NoError(t, err)
			require.True(t, replay.AlreadyResumed)
			key, err := s.PlannerControlKey(ctx, owner, run.ID, "ordinary")
			require.NoError(t, err)
			require.Equal(t, result.Key, key)
			var after model.TeamRun
			require.NoError(t, s.DB.First(&after, "id = ?", run.ID).Error)
			require.Equal(t, run.StartedModelSteps, after.StartedModelSteps)
			require.Equal(t, run.MaxModelSteps, after.MaxModelSteps)
			var original model.TeamPlannerAttempt
			require.NoError(t, s.DB.First(&original, "id = ?", a.ID).Error)
			require.Equal(t, *a, original, "original attempt identity and deadlines remain immutable")
			fresh, _, err := s.Prepare(ctx, owner, run.ID, key)
			require.NoError(t, err)
			require.NotEqual(t, a.ID, fresh.ID)
			require.Equal(t, run.ID, fresh.RunID)
		})
	}
}
