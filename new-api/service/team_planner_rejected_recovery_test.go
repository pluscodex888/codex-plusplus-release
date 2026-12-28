package service

import (
	"context"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func expiredRejectedContinuationFixture(t *testing.T) (TeamPlannerService, contextOutputFixture, *model.TeamPlannerAttempt, TeamPlannerRejectedRecoveryAuthorization) {
	t.Helper()
	s, f, _, parent := rejectedContinuationPlannerFixture(t)
	now := parent.CreatedAt + 3601
	s.now = func() time.Time { return time.Unix(now, 0) }
	run, err := f.s.Read(context.Background(), f.owner, parent.RunID)
	require.NoError(t, err)
	var step model.TeamModelStep
	require.NoError(t, s.DB.First(&step, "id = ?", parent.ID).Error)
	scope, err := TeamPlannerPreparedExpiryScopeDigest(*run)
	require.NoError(t, err)
	proof := TeamBytesDigest([]byte("offline verified closure fixture; not a production authority"))
	auth := TeamPlannerRejectedRecoveryAuthorization{Schema: "team-planner-rejected-recovery/v1", RecoveryID: "recover-rejected-once", RunID: run.ID, ParentAttemptID: parent.ID, RequestDigest: parent.RequestDigest, ResponseDigest: step.ResponseDigest, ScopeDigest: scope, RejectionSequence: run.EventSequence, ClosureDigest: proof, LedgerDigest: proof, AuthorityDigest: proof, SnapshotDigest: proof, ClosedAt: step.UpdatedAt + 1, IssuedAt: now, ExpiresAt: now + 300, OwnerExited: true, AuthorityRevoked: true, LedgerClosed: true}
	return s, f, parent, auth
}

func TestTeamPlannerRejectedRecoveryKeepsParentAndOneChild(t *testing.T) {
	s, f, parent, auth := expiredRejectedContinuationFixture(t)
	ctx := context.Background()
	var original model.TeamModelStep
	require.NoError(t, s.DB.First(&original, "id = ?", parent.ID).Error)
	var originalParent model.TeamPlannerAttempt
	require.NoError(t, s.DB.First(&originalParent, "id = ?", parent.ID).Error)
	before, err := f.s.Read(ctx, f.owner, parent.RunID)
	require.NoError(t, err)
	_, _, err = s.PrepareRepair(ctx, f.owner, *parent)
	requireTeamContextError(t, err, "team_planner_deadline_exhausted")
	repair, step, err := s.ResumeExpiredRejectedPlanner(ctx, f.owner, auth)
	require.NoError(t, err)
	require.Equal(t, "prepared", step.State)
	require.Equal(t, parent.ID, repair.ParentAttemptID)
	require.Equal(t, parent.RunID, repair.RunID)
	require.Equal(t, 1, repair.RepairGeneration)
	_, policy, err := loadTeamPlannerDeadline(s.DB, *repair)
	require.NoError(t, err)
	require.Equal(t, repair.ID, policy.RootAttemptID)
	require.Equal(t, repair.CreatedAt+360, policy.HardDeadlineAt)
	again, _, err := s.ResumeExpiredRejectedPlanner(ctx, f.owner, auth)
	require.NoError(t, err)
	require.Equal(t, repair.ID, again.ID)
	changed := auth
	changed.RecoveryID = "another-recovery"
	_, _, err = s.ResumeExpiredRejectedPlanner(ctx, f.owner, changed)
	requireTeamContextError(t, err, "team_planner_recovery_invalid")
	var savedParent model.TeamPlannerAttempt
	var savedStep model.TeamModelStep
	require.NoError(t, s.DB.First(&savedParent, "id = ?", parent.ID).Error)
	require.NoError(t, s.DB.First(&savedStep, "id = ?", parent.ID).Error)
	require.Equal(t, originalParent, savedParent)
	require.Equal(t, original, savedStep)
	after, err := f.s.Read(ctx, f.owner, parent.RunID)
	require.NoError(t, err)
	require.Equal(t, before.StartedModelSteps, after.StartedModelSteps)
	require.Equal(t, before.SettledQuota, after.SettledQuota)
	require.Equal(t, before.MaxModelSteps, after.MaxModelSteps)
	require.Equal(t, before.MaxCostQuota, after.MaxCostQuota)
	claimed, err := s.Claim(ctx, repair)
	require.NoError(t, err)
	require.True(t, claimed)
	require.NoError(t, s.Reserve(ctx, *repair, 500))
	require.NoError(t, s.BeginSend(ctx, *repair, "responses", "new-bounded-repair"))
	raw := plannerSchemaResponse(t, `{"version":1,"unknown":"still invalid"}`)
	require.NoError(t, s.Finish(ctx, *repair, raw, true, true, 130))
	cause := s.ProposeStored(ctx, f.owner, *repair)
	require.Error(t, cause)
	require.NoError(t, s.Reject(ctx, *repair, cause))
	_, _, err = s.PrepareRepair(ctx, f.owner, *repair)
	requireTeamContextError(t, err, "team_planner_repair_denied")
	changed.ParentAttemptID = repair.ID
	_, _, err = s.ResumeExpiredRejectedPlanner(ctx, f.owner, changed)
	requireTeamContextError(t, err, "team_planner_repair_denied")
	var count int64
	require.NoError(t, s.DB.Model(&model.TeamPlannerAttempt{}).Where("parent_attempt_id = ?", parent.ID).Count(&count).Error)
	require.EqualValues(t, 1, count)
}

func TestTeamPlannerRejectedRecoveryRejectsInvalidAuthorization(t *testing.T) {
	for _, change := range []string{"owner", "scope", "response", "request", "sequence", "unclosed", "unrevoked", "ledger", "missing_proof", "future", "expired", "unbounded", "active_original", "cancel", "changed_input", "unknown_result", "unbilled"} {
		t.Run(change, func(t *testing.T) {
			s, f, parent, auth := expiredRejectedContinuationFixture(t)
			owner := f.owner
			switch change {
			case "owner":
				owner.UserID++
			case "scope":
				auth.ScopeDigest = TeamBytesDigest([]byte("different"))
			case "response":
				auth.ResponseDigest = TeamBytesDigest([]byte("different"))
			case "request":
				auth.RequestDigest = TeamBytesDigest([]byte("different"))
			case "sequence":
				auth.RejectionSequence--
			case "unclosed":
				auth.OwnerExited = false
			case "unrevoked":
				auth.AuthorityRevoked = false
			case "ledger":
				auth.LedgerClosed = false
			case "missing_proof":
				auth.ClosureDigest = ""
			case "future":
				auth.IssuedAt++
			case "expired":
				auth.ExpiresAt = auth.IssuedAt
			case "unbounded":
				auth.ExpiresAt = auth.IssuedAt + 3601
			case "active_original":
				s.now = func() time.Time { return time.Unix(parent.CreatedAt+3, 0) }
				auth.IssuedAt = parent.CreatedAt + 3
			case "cancel":
				require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", parent.RunID).Update("state", "cancel_requested").Error)
			case "changed_input":
				require.NoError(t, s.DB.Model(&model.TeamRunTurn{}).Where("id = ?", parent.TurnID).Update("input_json", `"changed"`).Error)
			case "unknown_result":
				require.NoError(t, s.DB.Model(&model.TeamModelStep{}).Where("id = ?", parent.ID).Update("state", "unknown").Error)
			case "unbilled":
				require.NoError(t, s.DB.Model(&model.TeamModelStep{}).Where("id = ?", parent.ID).Update("billing_confirmed", false).Error)
			}
			_, _, err := s.ResumeExpiredRejectedPlanner(context.Background(), owner, auth)
			require.Error(t, err)
			var count int64
			require.NoError(t, s.DB.Model(&model.TeamPlannerAttempt{}).Where("parent_attempt_id = ?", parent.ID).Count(&count).Error)
			require.Zero(t, count)
		})
	}
}

func TestTeamPlannerRejectedRecoveryDeadlineNeedsDurableReceipt(t *testing.T) {
	s, f, parent, auth := expiredRejectedContinuationFixture(t)
	repair, _, err := s.ResumeExpiredRejectedPlanner(context.Background(), f.owner, auth)
	require.NoError(t, err)
	require.NoError(t, s.DB.Where("run_id = ? AND kind = ?", parent.RunID, "planner.rejected_recovery_authorized").Delete(&model.TeamRunEvent{}).Error)
	_, _, err = loadTeamPlannerDeadline(s.DB, *repair)
	require.Error(t, err)
	claimed, err := s.Claim(context.Background(), repair)
	require.Error(t, err)
	require.False(t, claimed)
}
