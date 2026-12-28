package service

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func expiredUnsentRepairFixture(t *testing.T) (TeamPlannerService, contextOutputFixture, *model.TeamPlannerAttempt, *model.TeamPlannerAttempt, TeamPlannerUnsentRepairAuthorization) {
	t.Helper()
	s, f, parent, recovery := expiredRejectedContinuationFixture(t)
	old, _, err := s.ResumeExpiredRejectedPlanner(context.Background(), f.owner, recovery)
	require.NoError(t, err)
	prior, err := readTeamPlannerRejectedRecovery(s.DB, *old)
	require.NoError(t, err)
	now := old.CreatedAt + 361
	s.now = func() time.Time { return time.Unix(now, 0) }
	run, err := f.s.Read(context.Background(), f.owner, parent.RunID)
	require.NoError(t, err)
	raw, err := common.Marshal(old)
	require.NoError(t, err)
	digest, err := TeamJSONDigest(raw)
	require.NoError(t, err)
	recovery.RecoveryID = "unsent-repair-successor"
	recovery.ClosedAt = old.CreatedAt + 1
	recovery.IssuedAt = now
	recovery.ExpiresAt = now + 300
	evidence := TeamPlannerPreparedExpiryEvidence{Schema: "team-planner-prepared-expiry-evidence/v1", Source: "verified_closed_execution", ClosureDigest: recovery.ClosureDigest, LedgerDigest: recovery.LedgerDigest, SnapshotDigest: recovery.SnapshotDigest, AuthorityDigest: recovery.AuthorityDigest, AttemptDigest: digest, ScopeDigest: recovery.ScopeDigest, ClosedAt: recovery.ClosedAt, OwnerExited: true, AuthorityRevoked: true, LedgerClosed: true, NeverReserved: true, NeverSent: true, LedgerRequestsBefore: 5, LedgerRequestsAfter: 5}
	return s, f, parent, old, TeamPlannerUnsentRepairAuthorization{Recovery: recovery, AttemptID: old.ID, PriorAuthorizationDigest: prior.AuthorizationDigest, ExpectedEventSequence: run.EventSequence, Evidence: evidence}
}

func TestTeamPlannerUnsentRepairPreservesHistoryAndReconnect(t *testing.T) {
	s, f, parent, old, auth := expiredUnsentRepairFixture(t)
	ctx := context.Background()
	before, err := f.s.Read(ctx, f.owner, parent.RunID)
	require.NoError(t, err)
	var originalParentStep model.TeamModelStep
	require.NoError(t, s.DB.First(&originalParentStep, "id = ?", parent.ID).Error)
	next, step, err := s.ResumeExpiredUnsentRepair(ctx, f.owner, auth)
	require.NoError(t, err)
	require.Equal(t, "prepared", step.State)
	require.NotEqual(t, old.ID, next.ID)
	require.Equal(t, parent.ID, next.ParentAttemptID)
	require.Equal(t, 1, next.RepairGeneration)
	var saved model.TeamPlannerAttempt
	var savedParentStep, savedOldStep model.TeamModelStep
	require.NoError(t, s.DB.First(&saved, "id = ?", old.ID).Error)
	require.Equal(t, *old, saved)
	require.NoError(t, s.DB.First(&savedParentStep, "id = ?", parent.ID).Error)
	require.Equal(t, originalParentStep, savedParentStep)
	require.NoError(t, s.DB.First(&savedOldStep, "id = ?", old.ID).Error)
	require.Equal(t, "failed", savedOldStep.State)
	require.True(t, *savedOldStep.BillingConfirmed)
	require.Zero(t, savedOldStep.ActualQuota)
	after, err := f.s.Read(ctx, f.owner, parent.RunID)
	require.NoError(t, err)
	require.Equal(t, before.StartedModelSteps, after.StartedModelSteps)
	require.Equal(t, before.SettledQuota, after.SettledQuota)
	require.Equal(t, before.ReservedQuota, after.ReservedQuota)
	require.Equal(t, before.MaxModelSteps, after.MaxModelSteps)
	require.Equal(t, before.MaxCostQuota, after.MaxCostQuota)
	require.Equal(t, before.EventSequence+3, after.EventSequence)
	restarted := TeamPlannerService{DB: s.DB, now: s.now}
	again, _, err := restarted.ResumeExpiredUnsentRepair(ctx, f.owner, auth)
	require.NoError(t, err)
	require.Equal(t, next.ID, again.ID)
	selected, _, err := s.PrepareForControl(ctx, f.owner, parent.RunID, parent.IdempotencyKey)
	require.NoError(t, err)
	require.Equal(t, next.ID, selected.ID)
	claimed, err := s.Claim(ctx, old)
	requireTeamContextError(t, err, "team_planner_claim_lost")
	require.False(t, claimed)
	still, err := f.s.Read(ctx, f.owner, parent.RunID)
	require.NoError(t, err)
	require.Equal(t, after, still, "stale child must not pause the successor")
	_, policy, err := loadTeamPlannerDeadline(s.DB, *next)
	require.NoError(t, err)
	require.Equal(t, next.CreatedAt+360, policy.HardDeadlineAt)
	claimed, err = s.Claim(ctx, next)
	require.NoError(t, err)
	require.True(t, claimed)
	require.NoError(t, s.Reserve(ctx, *next, 500))
	require.NoError(t, s.BeginSend(ctx, *next, "responses", "successor-wire"))
	require.NoError(t, s.Finish(ctx, *next, plannerSchemaResponse(t, `{"version":1,"unknown":"invalid"}`), true, true, 130))
	cause := s.ProposeStored(ctx, f.owner, *next)
	require.Error(t, cause)
	require.NoError(t, s.Reject(ctx, *next, cause))
	_, _, err = s.PrepareRepair(ctx, f.owner, *next)
	requireTeamContextError(t, err, "team_planner_repair_denied")
}

func TestTeamPlannerUnsentRepairRejectsUnsafeRecovery(t *testing.T) {
	for _, change := range []string{"owner", "answer_owner", "scope", "attempt_digest", "prior_authority", "request", "response", "event", "recovery_id", "unclosed", "unrevoked", "ledger_open", "not_unsent", "not_unreserved", "ledger_increment", "future", "expired", "unbounded", "before_expiry", "user_pause", "cancel", "active_claim", "reserved", "sent", "unknown", "billed", "wire", "response_present", "other_active", "binding_changed", "turn_changed"} {
		t.Run(change, func(t *testing.T) {
			s, f, parent, old, auth := expiredUnsentRepairFixture(t)
			owner := f.owner
			switch change {
			case "owner":
				owner.UserID++
			case "answer_owner":
				owner.AnswerUserID += "-other"
			case "scope":
				auth.Evidence.ScopeDigest = TeamBytesDigest([]byte("changed"))
				auth.Recovery.ScopeDigest = auth.Evidence.ScopeDigest
			case "attempt_digest":
				auth.Evidence.AttemptDigest = TeamBytesDigest([]byte("changed"))
			case "prior_authority":
				auth.PriorAuthorizationDigest = TeamBytesDigest([]byte("changed"))
			case "request":
				auth.Recovery.RequestDigest = TeamBytesDigest([]byte("changed"))
			case "response":
				auth.Recovery.ResponseDigest = TeamBytesDigest([]byte("changed"))
			case "event":
				auth.ExpectedEventSequence--
			case "recovery_id":
				auth.Recovery.RecoveryID = "recover-rejected-once"
			case "unclosed":
				auth.Evidence.OwnerExited = false
			case "unrevoked":
				auth.Evidence.AuthorityRevoked = false
			case "ledger_open":
				auth.Evidence.LedgerClosed = false
			case "not_unsent":
				auth.Evidence.NeverSent = false
			case "not_unreserved":
				auth.Evidence.NeverReserved = false
			case "ledger_increment":
				auth.Evidence.LedgerRequestsAfter++
			case "future":
				auth.Recovery.IssuedAt++
			case "expired":
				auth.Recovery.ExpiresAt = auth.Recovery.IssuedAt
			case "unbounded":
				auth.Recovery.ExpiresAt = auth.Recovery.IssuedAt + 3601
			case "before_expiry":
				s.now = func() time.Time { return time.Unix(old.CreatedAt+100, 0) }
				auth.Recovery.IssuedAt = old.CreatedAt + 100
			case "user_pause":
				require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", parent.RunID).Updates(map[string]any{"state": "paused", "next_action": "user_paused"}).Error)
			case "cancel":
				require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", parent.RunID).Update("state", "cancel_requested").Error)
			case "active_claim":
				require.NoError(t, s.DB.Model(&model.TeamPlannerAttempt{}).Where("id = ?", old.ID).Update("claim_expires_at", auth.Recovery.IssuedAt+100).Error)
			case "reserved", "sent", "unknown":
				require.NoError(t, s.DB.Model(&model.TeamModelStep{}).Where("id = ?", old.ID).Update("state", change).Error)
			case "billed":
				require.NoError(t, s.DB.Model(&model.TeamModelStep{}).Where("id = ?", old.ID).Update("billing_confirmed", true).Error)
			case "wire":
				require.NoError(t, s.DB.Model(&model.TeamPlannerAttempt{}).Where("id = ?", old.ID).Update("wire_digest", "wire").Error)
			case "response_present":
				require.NoError(t, s.DB.Model(&model.TeamModelStep{}).Where("id = ?", old.ID).Update("response_json", "{}").Error)
			case "other_active":
				require.NoError(t, s.DB.Create(&model.TeamModelStep{ID: "other-step", RunID: parent.RunID, IdempotencyKey: "other-step", State: "unknown"}).Error)
			case "binding_changed":
				require.NoError(t, s.DB.Model(&model.TeamWorkspaceBinding{}).Where("owner_key = ?", old.OwnerKey).Update("latest_receipt_id", "changed").Error)
			case "turn_changed":
				require.NoError(t, s.DB.Model(&model.TeamRunTurn{}).Where("id = ?", old.TurnID).Update("input_json", `"changed"`).Error)
			}
			_, _, err := s.ResumeExpiredUnsentRepair(context.Background(), owner, auth)
			require.Error(t, err)
			var count int64
			require.NoError(t, s.DB.Model(&model.TeamPlannerAttempt{}).Where("parent_attempt_id = ?", parent.ID).Count(&count).Error)
			require.EqualValues(t, 1, count)
			if change == "turn_changed" {
				var preserved model.TeamModelStep
				require.NoError(t, s.DB.First(&preserved, "id = ?", old.ID).Error)
				require.Equal(t, "prepared", preserved.State, "post-retirement validation must roll back")
				require.Nil(t, preserved.BillingConfirmed)
			}
		})
	}
}

func TestTeamPlannerUnsentRepairConcurrentAndRepeatedInterruption(t *testing.T) {
	s, f, parent, old, auth := expiredUnsentRepairFixture(t)
	var wg sync.WaitGroup
	ids := make(chan string, 8)
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			next, _, err := s.ResumeExpiredUnsentRepair(context.Background(), f.owner, auth)
			if err != nil {
				errs <- err
				return
			}
			ids <- next.ID
		}()
	}
	wg.Wait()
	close(ids)
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	nextID := ""
	for id := range ids {
		if nextID == "" {
			nextID = id
		}
		require.Equal(t, nextID, id)
	}
	require.NotEmpty(t, nextID)
	var next model.TeamPlannerAttempt
	require.NoError(t, s.DB.First(&next, "id = ?", nextID).Error)
	now := next.CreatedAt + 361
	s.now = func() time.Time { return time.Unix(now, 0) }
	prior, err := readTeamPlannerRejectedRecovery(s.DB, next)
	require.NoError(t, err)
	run, err := f.s.Read(context.Background(), f.owner, parent.RunID)
	require.NoError(t, err)
	auth.AttemptID = next.ID
	auth.PriorAuthorizationDigest = prior.AuthorizationDigest
	auth.ExpectedEventSequence = run.EventSequence
	auth.Recovery.RecoveryID = "second-unsent-interruption"
	auth.Recovery.ClosedAt = next.CreatedAt + 1
	auth.Recovery.IssuedAt = now
	auth.Recovery.ExpiresAt = now + 300
	auth.Evidence.ClosedAt = auth.Recovery.ClosedAt
	raw, err := common.Marshal(next)
	require.NoError(t, err)
	auth.Evidence.AttemptDigest, err = TeamJSONDigest(raw)
	require.NoError(t, err)
	last, _, err := s.ResumeExpiredUnsentRepair(context.Background(), f.owner, auth)
	require.NoError(t, err)
	selected, _, err := s.PrepareForControl(context.Background(), f.owner, parent.RunID, parent.IdempotencyKey)
	require.NoError(t, err)
	require.Equal(t, last.ID, selected.ID)
	var active int64
	require.NoError(t, s.DB.Model(&model.TeamModelStep{}).Where("run_id = ? AND state IN ?", parent.RunID, []string{"prepared", "reserved", "sent", "unknown"}).Count(&active).Error)
	require.EqualValues(t, 1, active)
	var original model.TeamPlannerAttempt
	require.NoError(t, s.DB.First(&original, "id = ?", old.ID).Error)
	require.Equal(t, *old, original)
	after, err := f.s.Read(context.Background(), f.owner, parent.RunID)
	require.NoError(t, err)
	require.Equal(t, run.StartedModelSteps, after.StartedModelSteps)
	require.Equal(t, run.SettledQuota, after.SettledQuota)
}

func TestTeamPlannerUnsentRepairTamperedLineageAndReplay(t *testing.T) {
	for _, change := range []string{"new_recovery_id", "missing_receipt", "request_changed", "previous_deadline_changed", "duplicate_receipt"} {
		t.Run(change, func(t *testing.T) {
			s, f, _, old, auth := expiredUnsentRepairFixture(t)
			next, _, err := s.ResumeExpiredUnsentRepair(context.Background(), f.owner, auth)
			require.NoError(t, err)
			switch change {
			case "new_recovery_id":
				auth.Recovery.RecoveryID = "different"
			case "missing_receipt":
				require.NoError(t, s.DB.Where("run_id = ? AND kind = ?", old.RunID, "planner.unsent_repair_recovered").Delete(&model.TeamRunEvent{}).Error)
			case "request_changed":
				require.NoError(t, s.DB.Model(&model.TeamPlannerAttempt{}).Where("id = ?", next.ID).Update("request_digest", TeamBytesDigest([]byte("changed"))).Error)
			case "previous_deadline_changed":
				require.NoError(t, s.DB.Model(&model.TeamPlannerAttempt{}).Where("id = ?", old.ID).Update("attempt_deadline_at", 99).Error)
			case "duplicate_receipt":
				var event model.TeamRunEvent
				require.NoError(t, s.DB.Where("run_id = ? AND kind = ?", old.RunID, "planner.unsent_repair_recovered").First(&event).Error)
				event.ID = 0
				event.Sequence += 100
				require.NoError(t, s.DB.Create(&event).Error)
			}
			_, _, err = s.ResumeExpiredUnsentRepair(context.Background(), f.owner, auth)
			require.Error(t, err)
			if change != "new_recovery_id" {
				_, _, err = loadTeamPlannerDeadline(s.DB, *next)
				require.Error(t, err)
			}
		})
	}
}
