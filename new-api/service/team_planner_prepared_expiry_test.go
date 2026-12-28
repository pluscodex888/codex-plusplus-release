package service

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func plannerPreparedExpiryFixture(t *testing.T) (TeamPlannerService, TeamOwner, TeamPlannerPreparedExpiryAuthorization) {
	t.Helper()
	s, original, rejection := plannerUnsentFixture(t)
	ctx := context.Background()
	var run model.TeamRun
	require.NoError(t, s.DB.First(&run, "id = ?", original.RunID).Error)
	owner := TeamOwner{UserID: run.UserID, AnswerUserID: run.AnswerUserID}
	sequence, err := s.ImportVerifiedPreSendRejection(ctx, original, rejection)
	require.NoError(t, err)
	_, err = s.ReconcileUnsent(ctx, original.ID, sequence)
	require.NoError(t, err)
	marker, err := s.ResumeReconciledPlanner(ctx, owner, run.ID, original.ID, sequence, "prior-recovery")
	require.NoError(t, err)
	attempt, _, err := s.Prepare(ctx, owner, run.ID, marker.Key)
	require.NoError(t, err)
	claimed, err := s.Claim(ctx, attempt)
	require.NoError(t, err)
	require.True(t, claimed)
	require.NoError(t, s.DB.First(attempt, "id = ?", attempt.ID).Error)
	require.NoError(t, s.DB.First(&run, "id = ?", run.ID).Error)
	s.now = func() time.Time { return time.Unix(attempt.ClaimExpiresAt+1, 0) }
	scope, err := TeamPlannerPreparedExpiryScopeDigest(run)
	require.NoError(t, err)
	raw, err := common.Marshal(attempt)
	require.NoError(t, err)
	digest, err := TeamJSONDigest(raw)
	require.NoError(t, err)
	e := TeamPlannerPreparedExpiryEvidence{
		Schema: "team-planner-prepared-expiry-evidence/v1", Source: "verified_closed_execution",
		ClosureDigest: strings.Repeat("a", 64), LedgerDigest: strings.Repeat("b", 64), SnapshotDigest: strings.Repeat("c", 64), AuthorityDigest: strings.Repeat("d", 64),
		AttemptDigest: digest, ScopeDigest: scope, ClosedAt: attempt.AttemptStartedAt,
		OwnerExited: true, AuthorityRevoked: true, LedgerClosed: true, NeverReserved: true, NeverSent: true, LedgerRequestsBefore: 4, LedgerRequestsAfter: 4,
	}
	return s, owner, TeamPlannerPreparedExpiryAuthorization{RecoveryID: "prepared-expiry-recovery", ExpectedAttempt: *attempt, PriorMarker: *marker, Evidence: e}
}

func TestTeamPlannerPreparedExpiryPreservesHistoryAndCreatesFreshRoot(t *testing.T) {
	s, owner, auth := plannerPreparedExpiryFixture(t)
	ctx := context.Background()
	var before model.TeamRun
	var stepBefore model.TeamModelStep
	var priorEvents []model.TeamRunEvent
	require.NoError(t, s.DB.First(&before, "id = ?", auth.ExpectedAttempt.RunID).Error)
	require.NoError(t, s.DB.First(&stepBefore, "id = ?", auth.ExpectedAttempt.ID).Error)
	require.NoError(t, s.DB.Where("run_id = ?", before.ID).Order("sequence").Find(&priorEvents).Error)
	marker, err := s.ResumeExpiredPrepared(ctx, owner, auth)
	require.NoError(t, err)
	require.False(t, marker.AlreadyResumed)
	require.NotEqual(t, auth.PriorMarker.Key, marker.Key)
	require.Equal(t, auth.ExpectedAttempt.ID, marker.AttemptID)
	require.Equal(t, before.EventSequence+1, marker.ReceiptSequence)
	again, err := s.ResumeExpiredPrepared(ctx, owner, auth)
	require.NoError(t, err)
	require.True(t, again.AlreadyResumed)
	again.AlreadyResumed = false
	require.Equal(t, marker, again)
	var old model.TeamPlannerAttempt
	var after model.TeamRun
	var step model.TeamModelStep
	var savedEvents []model.TeamRunEvent
	require.NoError(t, s.DB.First(&old, "id = ?", auth.ExpectedAttempt.ID).Error)
	require.Equal(t, auth.ExpectedAttempt, old)
	require.NoError(t, s.DB.First(&step, "id = ?", old.ID).Error)
	require.Equal(t, "failed", step.State)
	require.NotNil(t, step.BillingConfirmed)
	require.True(t, *step.BillingConfirmed)
	step.State, step.BillingConfirmed, step.UpdatedAt = stepBefore.State, stepBefore.BillingConfirmed, stepBefore.UpdatedAt
	require.Equal(t, stepBefore, step)
	require.NoError(t, s.DB.First(&after, "id = ?", before.ID).Error)
	beforeScope, _ := TeamPlannerPreparedExpiryScopeDigest(before)
	afterScope, _ := TeamPlannerPreparedExpiryScopeDigest(after)
	require.Equal(t, beforeScope, afterScope)
	require.Equal(t, before.EventSequence+2, after.EventSequence)
	require.NoError(t, s.DB.Where("run_id = ? AND sequence <= ?", before.ID, before.EventSequence).Order("sequence").Find(&savedEvents).Error)
	require.Equal(t, priorEvents, savedEvents)
	key, err := s.PlannerControlKey(ctx, owner, before.ID, "ordinary-key")
	require.NoError(t, err)
	require.Equal(t, marker.Key, key)
	fresh, freshStep, err := s.Prepare(ctx, owner, before.ID, key)
	require.NoError(t, err)
	require.NotEqual(t, old.ID, fresh.ID)
	require.Empty(t, fresh.ParentAttemptID)
	require.Zero(t, fresh.RepairGeneration)
	require.Zero(t, fresh.AttemptDeadlineAt)
	require.Empty(t, fresh.ClaimID)
	require.Equal(t, "prepared", freshStep.State)
	policy, err := teamPlannerRequestDeadline(fresh.RequestJSON)
	require.NoError(t, err)
	require.Equal(t, fresh.ID, policy.RootAttemptID)
	require.Equal(t, fresh.CreatedAt+policy.rootWindowSeconds(), policy.HardDeadlineAt)
	require.NoError(t, s.DB.First(&old, "id = ?", old.ID).Error)
	require.Equal(t, auth.ExpectedAttempt, old)
}

func TestTeamPlannerPreparedExpiryRejectsUnprovenOrChangedScope(t *testing.T) {
	tests := []struct {
		name   string
		change func(TeamPlannerService, *TeamOwner, *TeamPlannerPreparedExpiryAuthorization)
	}{
		{"wrong-owner", func(_ TeamPlannerService, o *TeamOwner, _ *TeamPlannerPreparedExpiryAuthorization) { o.UserID++ }},
		{"live-owner", func(_ TeamPlannerService, _ *TeamOwner, a *TeamPlannerPreparedExpiryAuthorization) {
			a.Evidence.OwnerExited = false
		}},
		{"authority-not-revoked", func(_ TeamPlannerService, _ *TeamOwner, a *TeamPlannerPreparedExpiryAuthorization) {
			a.Evidence.AuthorityRevoked = false
		}},
		{"ledger-open", func(_ TeamPlannerService, _ *TeamOwner, a *TeamPlannerPreparedExpiryAuthorization) {
			a.Evidence.LedgerClosed = false
		}},
		{"not-never-reserved", func(_ TeamPlannerService, _ *TeamOwner, a *TeamPlannerPreparedExpiryAuthorization) {
			a.Evidence.NeverReserved = false
		}},
		{"not-never-sent", func(_ TeamPlannerService, _ *TeamOwner, a *TeamPlannerPreparedExpiryAuthorization) {
			a.Evidence.NeverSent = false
		}},
		{"new-send", func(_ TeamPlannerService, _ *TeamOwner, a *TeamPlannerPreparedExpiryAuthorization) {
			a.Evidence.LedgerRequestsAfter++
		}},
		{"unknown-source", func(_ TeamPlannerService, _ *TeamOwner, a *TeamPlannerPreparedExpiryAuthorization) {
			a.Evidence.Source = "client"
		}},
		{"missing-closure", func(_ TeamPlannerService, _ *TeamOwner, a *TeamPlannerPreparedExpiryAuthorization) {
			a.Evidence.ClosureDigest = ""
		}},
		{"future-closure", func(s TeamPlannerService, _ *TeamOwner, a *TeamPlannerPreparedExpiryAuthorization) {
			a.Evidence.ClosedAt = s.plannerNow().Unix() + 1
		}},
		{"claim-drift", func(s TeamPlannerService, _ *TeamOwner, a *TeamPlannerPreparedExpiryAuthorization) {
			require.NoError(t, s.DB.Model(&model.TeamPlannerAttempt{}).Where("id = ?", a.ExpectedAttempt.ID).Update("claim_id", "different-claim").Error)
		}},
		{"epoch-drift", func(s TeamPlannerService, _ *TeamOwner, a *TeamPlannerPreparedExpiryAuthorization) {
			require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", a.ExpectedAttempt.RunID).Update("worker_epoch", a.ExpectedAttempt.WorkerEpoch+1).Error)
		}},
		{"input-drift", func(s TeamPlannerService, _ *TeamOwner, a *TeamPlannerPreparedExpiryAuthorization) {
			require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", a.ExpectedAttempt.RunID).Update("input_snapshot_id", "changed-input").Error)
		}},
		{"context-drift", func(s TeamPlannerService, _ *TeamOwner, a *TeamPlannerPreparedExpiryAuthorization) {
			require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", a.ExpectedAttempt.RunID).Update("context_continuation_id", "changed-context").Error)
		}},
		{"user-pause", func(s TeamPlannerService, _ *TeamOwner, a *TeamPlannerPreparedExpiryAuthorization) {
			require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", a.ExpectedAttempt.RunID).Updates(map[string]any{"state": "paused", "next_action": "user_paused"}).Error)
		}},
		{"cancelled", func(s TeamPlannerService, _ *TeamOwner, a *TeamPlannerPreparedExpiryAuthorization) {
			require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", a.ExpectedAttempt.RunID).Update("state", "cancelled").Error)
		}},
		{"wrong-marker", func(_ TeamPlannerService, _ *TeamOwner, a *TeamPlannerPreparedExpiryAuthorization) {
			a.PriorMarker.ReceiptSequence++
		}},
		{"reuse-recovery-id", func(_ TeamPlannerService, _ *TeamOwner, a *TeamPlannerPreparedExpiryAuthorization) {
			a.RecoveryID = a.PriorMarker.RecoveryID
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			s, owner, auth := plannerPreparedExpiryFixture(t)
			test.change(s, &owner, &auth)
			var before model.TeamRun
			var attempt model.TeamPlannerAttempt
			require.NoError(t, s.DB.First(&before, "id = ?", auth.ExpectedAttempt.RunID).Error)
			require.NoError(t, s.DB.First(&attempt, "id = ?", auth.ExpectedAttempt.ID).Error)
			_, err := s.ResumeExpiredPrepared(context.Background(), owner, auth)
			require.Error(t, err)
			var after model.TeamRun
			var saved model.TeamPlannerAttempt
			require.NoError(t, s.DB.First(&after, "id = ?", before.ID).Error)
			require.NoError(t, s.DB.First(&saved, "id = ?", attempt.ID).Error)
			require.Equal(t, before, after)
			require.Equal(t, attempt, saved)
		})
	}
}

func TestTeamPlannerPreparedExpiryRejectsReservationSendAndUnknownFacts(t *testing.T) {
	changes := []map[string]any{
		{"state": "reserved"}, {"state": "sent"}, {"state": "unknown"}, {"state": "failed"},
		{"sequence": 1}, {"sent_at": 1}, {"reserved_quota": 1}, {"actual_quota": 1},
		{"response_digest": "response"}, {"response_json": "{}"}, {"stored_response_digest": "stored"},
		{"usage_json": "{}"}, {"usage_snapshot_json": "{}"}, {"billing_confirmed": false},
		{"task_id": "task"}, {"grant_id": "grant"}, {"flow_check_id": "flow"}, {"request_digest": strings.Repeat("e", 64)},
	}
	for i, changes := range changes {
		t.Run(strings.Join(mapKeysForPreparedExpiryTest(changes), ","), func(t *testing.T) {
			_ = i
			s, owner, auth := plannerPreparedExpiryFixture(t)
			require.NoError(t, s.DB.Model(&model.TeamModelStep{}).Where("id = ?", auth.ExpectedAttempt.ID).Updates(changes).Error)
			_, err := s.ResumeExpiredPrepared(context.Background(), owner, auth)
			require.Error(t, err)
			var count int64
			require.NoError(t, s.DB.Model(&model.TeamRunEvent{}).Where("run_id = ? AND kind = ?", auth.ExpectedAttempt.RunID, "planner.prepared_expiry_reconciled").Count(&count).Error)
			require.Zero(t, count)
		})
	}
}

func mapKeysForPreparedExpiryTest(m map[string]any) []string {
	var keys []string
	for key := range m {
		keys = append(keys, key)
	}
	return keys
}

func TestTeamPlannerPreparedExpiryRequiresBothExpiredClocks(t *testing.T) {
	for _, boundary := range []string{"attempt", "claim"} {
		t.Run(boundary, func(t *testing.T) {
			s, owner, auth := plannerPreparedExpiryFixture(t)
			now := auth.ExpectedAttempt.AttemptDeadlineAt - 1
			if boundary == "claim" {
				now = auth.ExpectedAttempt.ClaimExpiresAt
			}
			s.now = func() time.Time { return time.Unix(now, 0) }
			_, err := s.ResumeExpiredPrepared(context.Background(), owner, auth)
			require.Error(t, err)
		})
	}
}

func TestTeamPlannerPreparedExpiryConflictingRecoveryCannotAppendTwice(t *testing.T) {
	s, owner, auth := plannerPreparedExpiryFixture(t)
	ctx := context.Background()
	_, err := s.ResumeExpiredPrepared(ctx, owner, auth)
	require.NoError(t, err)
	for _, change := range []func(*TeamPlannerPreparedExpiryAuthorization){
		func(a *TeamPlannerPreparedExpiryAuthorization) { a.RecoveryID = "different-recovery" },
		func(a *TeamPlannerPreparedExpiryAuthorization) { a.Evidence.ClosureDigest = strings.Repeat("f", 64) },
	} {
		other := auth
		change(&other)
		_, err := s.ResumeExpiredPrepared(ctx, owner, other)
		require.Error(t, err)
	}
	var count int64
	require.NoError(t, s.DB.Model(&model.TeamRunEvent{}).Where("run_id = ? AND kind = ?", auth.ExpectedAttempt.RunID, "planner.prepared_expiry_reconciled").Count(&count).Error)
	require.EqualValues(t, 1, count)
}

func TestTeamPlannerPreparedExpiryConcurrentAuthorizationHasOneSuccessor(t *testing.T) {
	s, owner, auth := plannerPreparedExpiryFixture(t)
	var wg sync.WaitGroup
	start := make(chan struct{})
	results := make(chan error, 2)
	for _, recovery := range []string{"concurrent-a", "concurrent-b"} {
		other := auth
		other.RecoveryID = recovery
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, err := s.ResumeExpiredPrepared(context.Background(), owner, other)
			results <- err
		}()
	}
	close(start)
	wg.Wait()
	close(results)
	passed := 0
	for err := range results {
		if err == nil {
			passed++
		}
	}
	require.Equal(t, 1, passed)
	var count int64
	require.NoError(t, s.DB.Model(&model.TeamRunEvent{}).Where("run_id = ? AND kind = ?", auth.ExpectedAttempt.RunID, "planner.prepared_expiry_reconciled").Count(&count).Error)
	require.EqualValues(t, 1, count)
}

func TestTeamPlannerPreparedExpiryAtomicRollback(t *testing.T) {
	s, owner, auth := plannerPreparedExpiryFixture(t)
	var before model.TeamRun
	var stepBefore model.TeamModelStep
	require.NoError(t, s.DB.First(&before, "id = ?", auth.ExpectedAttempt.RunID).Error)
	require.NoError(t, s.DB.First(&stepBefore, "id = ?", auth.ExpectedAttempt.ID).Error)
	const callback = "test:prepared-expiry-marker-failure"
	require.NoError(t, s.DB.Callback().Create().Before("gorm:create").Register(callback, func(tx *gorm.DB) {
		if event, ok := tx.Statement.Dest.(*model.TeamRunEvent); ok && event.Kind == "planner.unsent_resume_authorized" {
			tx.AddError(errors.New("simulated marker persistence failure"))
		}
	}))
	t.Cleanup(func() { _ = s.DB.Callback().Create().Remove(callback) })
	_, err := s.ResumeExpiredPrepared(context.Background(), owner, auth)
	require.ErrorContains(t, err, "simulated marker persistence failure")
	var after model.TeamRun
	var stepAfter model.TeamModelStep
	var attempt model.TeamPlannerAttempt
	require.NoError(t, s.DB.First(&after, "id = ?", before.ID).Error)
	require.NoError(t, s.DB.First(&stepAfter, "id = ?", stepBefore.ID).Error)
	require.NoError(t, s.DB.First(&attempt, "id = ?", stepBefore.ID).Error)
	require.Equal(t, before, after)
	require.Equal(t, stepBefore, stepAfter)
	require.Equal(t, auth.ExpectedAttempt, attempt)
	var count int64
	require.NoError(t, s.DB.Model(&model.TeamRunEvent{}).Where("run_id = ? AND kind = ?", before.ID, "planner.prepared_expiry_reconciled").Count(&count).Error)
	require.Zero(t, count)
}

func TestTeamPlannerPreparedExpirySystemDeadlinePause(t *testing.T) {
	s, owner, auth := plannerPreparedExpiryFixture(t)
	ctx := context.Background()
	attempt := auth.ExpectedAttempt
	_, err := s.Claim(ctx, &attempt)
	require.Error(t, err)
	var paused model.TeamRun
	require.NoError(t, s.DB.First(&paused, "id = ?", attempt.RunID).Error)
	require.Equal(t, "paused", paused.State)
	require.Equal(t, "assistant_review_planner_deadline", paused.NextAction)
	marker, err := s.ResumeExpiredPrepared(ctx, owner, auth)
	require.NoError(t, err)
	require.Equal(t, auth.RecoveryID, marker.RecoveryID)
	var after model.TeamRun
	require.NoError(t, s.DB.First(&after, "id = ?", paused.ID).Error)
	require.Equal(t, "planning", after.State)
	var saved model.TeamPlannerAttempt
	require.NoError(t, s.DB.First(&saved, "id = ?", attempt.ID).Error)
	require.Equal(t, auth.ExpectedAttempt, saved)
}

func TestTeamPlannerPreparedExpiryRejectsFrozenWireAndConcurrentState(t *testing.T) {
	for _, boundary := range []string{"wire", "other-unknown", "other-reserved", "other-sent", "other-prepared", "later-event"} {
		t.Run(boundary, func(t *testing.T) {
			s, owner, auth := plannerPreparedExpiryFixture(t)
			if boundary == "wire" {
				auth.ExpectedAttempt.WireProtocol = "responses"
				auth.ExpectedAttempt.WireDigest = strings.Repeat("e", 64)
				require.NoError(t, s.DB.Save(&auth.ExpectedAttempt).Error)
				raw, err := common.Marshal(auth.ExpectedAttempt)
				require.NoError(t, err)
				auth.Evidence.AttemptDigest, err = TeamJSONDigest(raw)
				require.NoError(t, err)
			} else if boundary == "later-event" {
				var run model.TeamRun
				require.NoError(t, s.DB.First(&run, "id = ?", auth.ExpectedAttempt.RunID).Error)
				require.NoError(t, s.DB.Transaction(func(tx *gorm.DB) error {
					return persistTeamRunEventTx(tx, &run, "user.control", map[string]any{"state": "planning"})
				}))
			} else {
				require.NoError(t, s.DB.Create(&model.TeamModelStep{ID: "other-step", RunID: auth.ExpectedAttempt.RunID, IdempotencyKey: "other-key", State: strings.TrimPrefix(boundary, "other-")}).Error)
			}
			_, err := s.ResumeExpiredPrepared(context.Background(), owner, auth)
			require.Error(t, err)
			var step model.TeamModelStep
			require.NoError(t, s.DB.First(&step, "id = ?", auth.ExpectedAttempt.ID).Error)
			require.Equal(t, "prepared", step.State)
		})
	}
}
