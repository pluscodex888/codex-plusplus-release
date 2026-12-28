package service

import (
	"context"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func reconciledPreCreateRepairFixture(t *testing.T) (TeamPlannerService, contextOutputFixture, *model.TeamPlannerAttempt, *model.TeamPlannerAttempt, TeamPlannerPreCreateRepairAuthorization) {
	t.Helper()
	s, f, parent, recovery := expiredRejectedContinuationFixture(t)
	ctx := context.Background()
	old, _, err := s.ResumeExpiredRejectedPlanner(ctx, f.owner, recovery)
	require.NoError(t, err)
	prior, err := readTeamPlannerRejectedRecovery(s.DB, *old)
	require.NoError(t, err)
	claimed, err := s.Claim(ctx, old)
	require.NoError(t, err)
	require.True(t, claimed)
	require.NoError(t, s.Reserve(ctx, *old, 500))
	require.NoError(t, s.BeginSend(ctx, *old, "responses", TeamBytesDigest([]byte("failed-wire"))))
	require.NoError(t, s.DB.First(old, "id = ?", old.ID).Error)
	require.NoError(t, s.Finish(ctx, *old, nil, false, false, 0))
	var step model.TeamModelStep
	require.NoError(t, s.DB.First(&step, "id = ?", old.ID).Error)
	p := plannerBridgeProof(t, *old, TeamPlannerUnsentEvidence{ObservedAt: step.SentAt})
	e := plannerBridgeEvidence(t, p)
	seq, err := s.ImportVerifiedPreSendRejection(ctx, *old, e)
	require.NoError(t, err)
	_, err = s.ReconcileUnsent(ctx, old.ID, seq)
	require.NoError(t, err)
	run, err := f.s.Read(ctx, f.owner, old.RunID)
	require.NoError(t, err)
	raw, err := common.Marshal(old)
	require.NoError(t, err)
	digest, err := TeamJSONDigest(raw)
	require.NoError(t, err)
	now := old.CreatedAt + 361
	s.now = func() time.Time { return time.Unix(now, 0) }
	recovery.RecoveryID = "precreate-successor"
	recovery.ClosedAt, recovery.IssuedAt, recovery.ExpiresAt = p.ClosedAt, now, now+300
	recovery.ClosureDigest, recovery.LedgerDigest = p.ClosureDigest, p.LedgerDigest
	recovery.ScopeDigest, err = TeamPlannerPreparedExpiryScopeDigest(*run)
	require.NoError(t, err)
	return s, f, parent, old, TeamPlannerPreCreateRepairAuthorization{Recovery: recovery, AttemptID: old.ID, AttemptDigest: digest, PriorAuthorizationDigest: prior.AuthorizationDigest, ExpectedEventSequence: run.EventSequence, ReceiptSequence: seq, ReconciliationSequence: run.EventSequence, EvidenceDigest: e.EvidenceDigest}
}

func TestTeamPlannerPreCreateRepairPreservesAndReconnects(t *testing.T) {
	s, f, parent, old, auth := reconciledPreCreateRepairFixture(t)
	ctx := context.Background()
	before, err := f.s.Read(ctx, f.owner, old.RunID)
	require.NoError(t, err)
	var originalStep model.TeamModelStep
	require.NoError(t, s.DB.First(&originalStep, "id = ?", old.ID).Error)
	next, step, err := s.ResumeReconciledPreCreateRepair(ctx, f.owner, auth)
	require.NoError(t, err)
	require.Equal(t, "prepared", step.State)
	require.NotEqual(t, old.ID, next.ID)
	require.Equal(t, parent.ID, next.ParentAttemptID)
	require.Empty(t, next.WireDigest)
	require.Empty(t, next.ClaimID)
	after, err := f.s.Read(ctx, f.owner, old.RunID)
	require.NoError(t, err)
	require.Equal(t, before.EventSequence+3, after.EventSequence)
	require.Equal(t, before.StartedModelSteps, after.StartedModelSteps)
	require.Equal(t, before.SettledQuota, after.SettledQuota)
	require.Equal(t, before.ReservedQuota, after.ReservedQuota)
	var saved model.TeamPlannerAttempt
	var savedStep model.TeamModelStep
	require.NoError(t, s.DB.First(&saved, "id = ?", old.ID).Error)
	require.NoError(t, s.DB.First(&savedStep, "id = ?", old.ID).Error)
	require.Equal(t, *old, saved)
	require.Equal(t, originalStep, savedStep)
	again, _, err := s.ResumeReconciledPreCreateRepair(ctx, f.owner, auth)
	require.NoError(t, err)
	require.Equal(t, next.ID, again.ID)
	selected, _, err := s.PrepareForControl(ctx, f.owner, parent.RunID, parent.IdempotencyKey)
	require.NoError(t, err)
	require.Equal(t, next.ID, selected.ID)
	claimed, err := s.Claim(ctx, old)
	requireTeamContextError(t, err, "team_planner_claim_lost")
	require.False(t, claimed)
	claimed, err = s.Claim(ctx, next)
	require.NoError(t, err)
	require.True(t, claimed)
	require.NoError(t, s.Reserve(ctx, *next, 500))
	require.NoError(t, s.BeginSend(ctx, *next, "responses", "new-successor-wire"))
	require.NoError(t, s.Finish(ctx, *next, plannerSchemaResponse(t, `{"version":1,"unknown":"invalid"}`), true, true, 130))
	cause := s.ProposeStored(ctx, f.owner, *next)
	require.Error(t, cause)
	require.NoError(t, s.Reject(ctx, *next, cause))
	_, _, err = s.PrepareRepair(ctx, f.owner, *next)
	requireTeamContextError(t, err, "team_planner_repair_denied")
}

func TestTeamPlannerPreCreateRepairRejectsUnsafeRecovery(t *testing.T) {
	for _, name := range []string{"owner", "scope", "attempt", "prior", "evidence", "receipt", "reconcile", "event", "unclosed", "authority_live", "ledger_open", "expired", "future", "unbounded", "same_authority", "closure", "ledger", "unknown", "unbilled", "actual", "reserve", "response", "active_claim", "cancel", "user_pause", "other_active", "input", "budget"} {
		t.Run(name, func(t *testing.T) {
			s, f, _, old, auth := reconciledPreCreateRepairFixture(t)
			owner := f.owner
			switch name {
			case "owner":
				owner.UserID++
			case "scope":
				auth.Recovery.ScopeDigest = TeamBytesDigest([]byte("other"))
			case "attempt":
				auth.AttemptDigest = TeamBytesDigest([]byte("other"))
			case "prior":
				auth.PriorAuthorizationDigest = TeamBytesDigest([]byte("other"))
			case "evidence":
				auth.EvidenceDigest = TeamBytesDigest([]byte("other"))
			case "receipt":
				auth.ReceiptSequence--
			case "reconcile":
				auth.ReconciliationSequence--
			case "event":
				auth.ExpectedEventSequence++
			case "unclosed":
				auth.Recovery.OwnerExited = false
			case "authority_live":
				auth.Recovery.AuthorityRevoked = false
			case "ledger_open":
				auth.Recovery.LedgerClosed = false
			case "expired":
				auth.Recovery.ExpiresAt = s.plannerNow().Unix()
			case "future":
				auth.Recovery.IssuedAt = s.plannerNow().Unix() + 1
			case "unbounded":
				auth.Recovery.ExpiresAt = auth.Recovery.IssuedAt + 3601
			case "same_authority":
				auth.Recovery.RecoveryID = "recover-rejected-once"
			case "closure":
				auth.Recovery.ClosureDigest = TeamBytesDigest([]byte("other"))
			case "ledger":
				auth.Recovery.LedgerDigest = TeamBytesDigest([]byte("other"))
			case "unknown":
				require.NoError(t, s.DB.Model(&model.TeamModelStep{}).Where("id = ?", old.ID).Update("state", "unknown").Error)
			case "unbilled":
				require.NoError(t, s.DB.Model(&model.TeamModelStep{}).Where("id = ?", old.ID).Update("billing_confirmed", false).Error)
			case "actual":
				require.NoError(t, s.DB.Model(&model.TeamModelStep{}).Where("id = ?", old.ID).Update("actual_quota", 1).Error)
			case "reserve":
				require.NoError(t, s.DB.Model(&model.TeamModelStep{}).Where("id = ?", old.ID).Update("reserved_quota", 1).Error)
			case "response":
				require.NoError(t, s.DB.Model(&model.TeamModelStep{}).Where("id = ?", old.ID).Update("response_digest", "response").Error)
			case "active_claim":
				s.now = func() time.Time { return time.Unix(old.ClaimExpiresAt-1, 0) }
			case "cancel":
				require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", old.RunID).Update("state", "canceled").Error)
			case "user_pause":
				var run model.TeamRun
				require.NoError(t, s.DB.First(&run, "id = ?", old.RunID).Error)
				require.NoError(t, persistTeamRunEventTx(s.DB, &run, "run.paused", map[string]any{"reason": "user"}))
			case "other_active":
				require.NoError(t, s.DB.Create(&model.TeamModelStep{ID: common.GetUUID(), RunID: old.RunID, IdempotencyKey: "other-active", State: "unknown"}).Error)
			case "input":
				require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", old.RunID).Update("input_snapshot_id", "changed").Error)
			case "budget":
				require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", old.RunID).Update("max_model_steps", 1).Error)
			}
			before, err := f.s.Read(context.Background(), f.owner, old.RunID)
			require.NoError(t, err)
			_, _, err = s.ResumeReconciledPreCreateRepair(context.Background(), owner, auth)
			require.Error(t, err)
			after, err := f.s.Read(context.Background(), f.owner, old.RunID)
			require.NoError(t, err)
			require.Equal(t, before, after)
		})
	}
}
