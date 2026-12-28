package service

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func plannerUnsentFixture(t *testing.T) (TeamPlannerService, model.TeamPlannerAttempt, TeamPlannerUnsentEvidence) {
	t.Helper()
	s, _, _, a := plannerFixture(t)
	ctx := context.Background()
	claimed, err := s.Claim(ctx, a)
	require.NoError(t, err)
	require.True(t, claimed)
	require.NoError(t, s.Reserve(ctx, *a, 500))
	require.NoError(t, s.BeginSend(ctx, *a, "responses", strings.Repeat("a", 64)))
	require.NoError(t, s.DB.Where("id = ?", a.ID).First(a).Error)
	provenance := model.TeamDocument(`{"schema":"team-planner-presend-evidence/v1","source":"trusted transport exact reject branch; fixture test"}`)
	e := TeamPlannerUnsentEvidence{Source: "verified_historical_transport", EvidenceDigest: TeamBytesDigest([]byte(provenance)), BoundaryDigest: strings.Repeat("b", 64), RejectionCode: "scope_stopped", ObservedAt: time.Now().Unix(), Provenance: provenance}
	require.NoError(t, s.Finish(ctx, *a, nil, false, true, 0))
	return s, *a, e
}

func TestTeamPlannerUnsentReconcilePreservesUnknownHistory(t *testing.T) {
	s, a, e := plannerUnsentFixture(t)
	ctx := context.Background()
	var before model.TeamModelStep
	var runBefore model.TeamRun
	require.NoError(t, s.DB.First(&before, "id = ?", a.ID).Error)
	require.NoError(t, s.DB.First(&runBefore, "id = ?", a.RunID).Error)
	var finished model.TeamRunEvent
	require.NoError(t, s.DB.Where("run_id = ? AND kind = ?", a.RunID, "planner.finished").First(&finished).Error)
	seq, err := s.ImportVerifiedPreSendRejection(ctx, a, e)
	require.NoError(t, err)
	again, err := s.ImportVerifiedPreSendRejection(ctx, a, e)
	require.NoError(t, err)
	require.Equal(t, seq, again)
	result, err := s.ReconcileUnsent(ctx, a.ID, seq)
	require.NoError(t, err)
	require.EqualValues(t, 500, result.ReleasedQuota)
	var after model.TeamModelStep
	var runAfter model.TeamRun
	var original model.TeamRunEvent
	require.NoError(t, s.DB.First(&after, "id = ?", a.ID).Error)
	require.NoError(t, s.DB.First(&runAfter, "id = ?", a.RunID).Error)
	require.NoError(t, s.DB.First(&original, finished.ID).Error)
	assert.Equal(t, "failed", after.State)
	assert.Zero(t, after.ReservedQuota)
	assert.Zero(t, after.ActualQuota)
	require.NotNil(t, after.BillingConfirmed)
	assert.True(t, *after.BillingConfirmed)
	assert.Equal(t, before.SentAt, after.SentAt)
	assert.Equal(t, before.RequestJSON, after.RequestJSON)
	assert.Equal(t, finished, original)
	assert.Equal(t, "paused", runAfter.State)
	assert.Equal(t, runBefore.StartedModelSteps, runAfter.StartedModelSteps)
	assert.Equal(t, runBefore.SettledQuota, runAfter.SettledQuota)
	assert.Zero(t, runAfter.ReservedQuota)
	second, err := s.ReconcileUnsent(ctx, a.ID, seq)
	require.NoError(t, err)
	assert.True(t, second.AlreadyReconciled)
	var saved model.TeamPlannerAttempt
	require.NoError(t, s.DB.First(&saved, "id = ?", a.ID).Error)
	assert.Equal(t, a, saved)
}

func TestTeamPlannerUnsentReconcileRejectsUntrustedOrChangedEvidence(t *testing.T) {
	for _, name := range []string{"boolean_only", "bad_digest", "client_source", "wire", "claim", "owner", "version", "epoch", "future", "before_sent"} {
		t.Run(name, func(t *testing.T) {
			s, a, e := plannerUnsentFixture(t)
			switch name {
			case "boolean_only":
				e.Provenance = model.TeamDocument(`{"unsent":true}`)
				e.EvidenceDigest = TeamBytesDigest([]byte(e.Provenance))
			case "bad_digest":
				e.EvidenceDigest = strings.Repeat("0", 64)
			case "client_source":
				e.Source = "client"
			case "wire":
				a.WireDigest = strings.Repeat("f", 64)
			case "claim":
				a.ClaimID = "foreign"
			case "owner":
				a.OwnerKey = "foreign"
			case "version":
				a.RunVersion++
			case "epoch":
				a.WorkerEpoch++
			case "future":
				e.ObservedAt = time.Now().Unix() + 100
			case "before_sent":
				e.ObservedAt = 1
			}
			_, err := s.ImportVerifiedPreSendRejection(context.Background(), a, e)
			require.Error(t, err)
			var step model.TeamModelStep
			require.NoError(t, s.DB.First(&step, "id = ?", a.ID).Error)
			assert.Equal(t, "unknown", step.State)
			assert.EqualValues(t, 500, step.ReservedQuota)
		})
	}
}

func TestTeamPlannerUnsentReconcileCannotOverrideStopsOrCharges(t *testing.T) {
	for _, name := range []string{"no_receipt", "foreign_receipt", "user_pause", "cancel", "changed_epoch", "charged", "not_planner_pause", "receipt_tampered", "underflow", "completed"} {
		t.Run(name, func(t *testing.T) {
			s, a, e := plannerUnsentFixture(t)
			ctx := context.Background()
			seq, err := s.ImportVerifiedPreSendRejection(ctx, a, e)
			require.NoError(t, err)
			switch name {
			case "no_receipt":
				seq = 0
			case "foreign_receipt":
				seq++
			case "user_pause":
				var run model.TeamRun
				require.NoError(t, s.DB.First(&run, "id = ?", a.RunID).Error)
				require.NoError(t, persistTeamRunEventTx(s.DB, &run, "run.paused", map[string]any{"reason": "user"}))
			case "cancel":
				require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", a.RunID).Update("state", "cancel_requested").Error)
			case "changed_epoch":
				require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", a.RunID).Update("worker_epoch", a.WorkerEpoch+1).Error)
			case "charged":
				require.NoError(t, s.DB.Model(&model.TeamModelStep{}).Where("id = ?", a.ID).Update("actual_quota", 1).Error)
			case "not_planner_pause":
				require.NoError(t, s.DB.Model(&model.TeamRunEvent{}).Where("run_id = ? AND kind = ?", a.RunID, "planner.finished").Update("payload", model.TeamDocument(`{"attempt_id":"`+a.ID+`","state":"unknown","actual_quota":0,"pause_owned_by_planner":false}`)).Error)
			case "receipt_tampered":
				require.NoError(t, s.DB.Model(&model.TeamRunEvent{}).Where("run_id = ? AND sequence = ?", a.RunID, seq).Update("payload", model.TeamDocument(`{"schema":"forged"}`)).Error)
			case "underflow":
				require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", a.RunID).Update("reserved_quota", 499).Error)
			case "completed":
				require.NoError(t, s.DB.Model(&model.TeamModelStep{}).Where("id = ?", a.ID).Update("state", "completed").Error)
			}
			_, err = s.ReconcileUnsent(ctx, a.ID, seq)
			require.Error(t, err)
			var step model.TeamModelStep
			require.NoError(t, s.DB.First(&step, "id = ?", a.ID).Error)
			assert.EqualValues(t, 500, step.ReservedQuota)
		})
	}
}

func TestTeamPlannerUnsentExplicitResumeCreatesNewRootOnce(t *testing.T) {
	s, a, e := plannerUnsentFixture(t)
	ctx := context.Background()
	var run model.TeamRun
	require.NoError(t, s.DB.First(&run, "id = ?", a.RunID).Error)
	owner := TeamOwner{UserID: run.UserID, AnswerUserID: run.AnswerUserID}
	key, err := s.PlannerControlKey(ctx, owner, run.ID, "ordinary")
	require.NoError(t, err)
	assert.Equal(t, "ordinary", key)
	_, err = s.ResumeReconciledPlanner(ctx, owner, run.ID, a.ID, 1, "recovery")
	require.Error(t, err)
	seq, err := s.ImportVerifiedPreSendRejection(ctx, a, e)
	require.NoError(t, err)
	_, err = s.ReconcileUnsent(ctx, a.ID, seq)
	require.NoError(t, err)
	marker, err := s.ResumeReconciledPlanner(ctx, owner, run.ID, a.ID, seq, "recovery")
	require.NoError(t, err)
	assert.False(t, marker.AlreadyResumed)
	again, err := s.ResumeReconciledPlanner(ctx, owner, run.ID, a.ID, seq, "recovery")
	require.NoError(t, err)
	assert.True(t, again.AlreadyResumed)
	assert.Equal(t, marker.Key, again.Key)
	key, err = s.PlannerControlKey(ctx, owner, run.ID, "ordinary")
	require.NoError(t, err)
	assert.Equal(t, marker.Key, key)
	// A new ordinary root receives its own frozen deadline; old expired timing
	// is preserved and is never extended or reused as a repair parent.
	future := time.Now().Add(time.Hour)
	s.now = func() time.Time { return future }
	fresh, step, err := s.PrepareForControl(ctx, owner, run.ID, key)
	require.NoError(t, err)
	assert.Equal(t, "prepared", step.State)
	assert.NotEqual(t, a.ID, fresh.ID)
	assert.Empty(t, fresh.ParentAttemptID)
	assert.Zero(t, fresh.RepairGeneration)
	assert.Zero(t, fresh.AttemptStartedAt)
	assert.Empty(t, fresh.ClaimID)
	policy, err := teamPlannerRequestDeadline(fresh.RequestJSON)
	require.NoError(t, err)
	require.NotNil(t, policy)
	assert.Equal(t, fresh.ID, policy.RootAttemptID)
	assert.Equal(t, future.Unix()+360, policy.HardDeadlineAt)
	freshAgain, _, err := s.PrepareForControl(ctx, owner, run.ID, key)
	require.NoError(t, err)
	assert.Equal(t, fresh.ID, freshAgain.ID)
	var saved model.TeamPlannerAttempt
	require.NoError(t, s.DB.First(&saved, "id = ?", a.ID).Error)
	assert.Equal(t, a, saved)
	var after model.TeamRun
	require.NoError(t, s.DB.First(&after, "id = ?", run.ID).Error)
	assert.Equal(t, run.StartedModelSteps, after.StartedModelSteps)
	assert.Equal(t, "planning", after.State)
}

func TestTeamPlannerUnsentResumeRetainsUserStopAndContextFences(t *testing.T) {
	for _, name := range []string{"user_pause", "cancel", "epoch", "context", "turn", "foreign_owner", "active_step"} {
		t.Run(name, func(t *testing.T) {
			s, a, e := plannerUnsentFixture(t)
			ctx := context.Background()
			seq, err := s.ImportVerifiedPreSendRejection(ctx, a, e)
			require.NoError(t, err)
			_, err = s.ReconcileUnsent(ctx, a.ID, seq)
			require.NoError(t, err)
			var run model.TeamRun
			require.NoError(t, s.DB.First(&run, "id = ?", a.RunID).Error)
			owner := TeamOwner{UserID: run.UserID, AnswerUserID: run.AnswerUserID}
			switch name {
			case "user_pause":
				require.NoError(t, persistTeamRunEventTx(s.DB, &run, "run.paused", map[string]any{"reason": "user"}))
			case "cancel":
				require.NoError(t, s.DB.Model(&run).Update("state", "cancel_requested").Error)
			case "epoch":
				require.NoError(t, s.DB.Model(&run).Update("worker_epoch", run.WorkerEpoch+1).Error)
			case "context":
				require.NoError(t, s.DB.Model(&run).Update("input_snapshot_id", "foreign").Error)
			case "turn":
				require.NoError(t, s.DB.Model(&run).Update("latest_turn_id", "foreign").Error)
			case "foreign_owner":
				owner.UserID++
			case "active_step":
				require.NoError(t, s.DB.Create(&model.TeamModelStep{ID: "other", RunID: run.ID, IdempotencyKey: "other", State: "unknown", ReservedQuota: 1}).Error)
			}
			_, err = s.ResumeReconciledPlanner(ctx, owner, run.ID, a.ID, seq, "recovery")
			require.Error(t, err)
			var count int64
			require.NoError(t, s.DB.Model(&model.TeamRunEvent{}).Where("run_id = ? AND kind = ?", run.ID, "planner.unsent_resume_authorized").Count(&count).Error)
			assert.Zero(t, count)
		})
	}
}

func TestTeamPlannerUnsentResumeAppendsOnlyVerifiedSuccessor(t *testing.T) {
	for _, name := range []string{"append_once", "foreign_lineage", "same_recovery", "unreconciled", "user_pause", "step_budget"} {
		t.Run(name, func(t *testing.T) {
			s, first, evidence := plannerUnsentFixture(t)
			ctx := context.Background()
			var run model.TeamRun
			require.NoError(t, s.DB.First(&run, "id = ?", first.RunID).Error)
			owner := TeamOwner{UserID: run.UserID, AnswerUserID: run.AnswerUserID}
			sequence, err := s.ImportVerifiedPreSendRejection(ctx, first, evidence)
			require.NoError(t, err)
			_, err = s.ReconcileUnsent(ctx, first.ID, sequence)
			require.NoError(t, err)
			prior, err := s.ResumeReconciledPlanner(ctx, owner, run.ID, first.ID, sequence, "prior-window")
			require.NoError(t, err)
			var originalEvent model.TeamRunEvent
			require.NoError(t, s.DB.Where("run_id = ? AND kind = ?", run.ID, "planner.unsent_resume_authorized").First(&originalEvent).Error)
			fresh, _, err := s.PrepareForControl(ctx, owner, run.ID, prior.Key)
			require.NoError(t, err)
			claimed, err := s.Claim(ctx, fresh)
			require.NoError(t, err)
			require.True(t, claimed)
			require.NoError(t, s.Reserve(ctx, *fresh, 500))
			require.NoError(t, s.BeginSend(ctx, *fresh, "responses", strings.Repeat("c", 64)))
			require.NoError(t, s.DB.First(fresh, "id = ?", fresh.ID).Error)
			require.NoError(t, s.Finish(ctx, *fresh, nil, false, true, 0))
			evidence.ObservedAt = time.Now().Unix()
			sequence, err = s.ImportVerifiedPreSendRejection(ctx, *fresh, evidence)
			require.NoError(t, err)
			if name != "unreconciled" {
				_, err = s.ReconcileUnsent(ctx, fresh.ID, sequence)
				require.NoError(t, err)
			}
			require.NoError(t, s.DB.First(&run, "id = ?", run.ID).Error)
			before := run
			recovery := "next-window"
			switch name {
			case "foreign_lineage":
				require.NoError(t, s.DB.Model(fresh).Update("idempotency_key", "unrelated").Error)
			case "same_recovery":
				recovery = "prior-window"
			case "user_pause":
				require.NoError(t, persistTeamRunEventTx(s.DB, &run, "run.paused", map[string]any{"reason": "user"}))
			case "step_budget":
				require.NoError(t, s.DB.Model(&run).Update("max_model_steps", run.StartedModelSteps).Error)
			}
			result, err := s.ResumeReconciledPlanner(ctx, owner, run.ID, fresh.ID, sequence, recovery)
			var events []model.TeamRunEvent
			require.NoError(t, s.DB.Where("run_id = ? AND kind = ?", run.ID, "planner.unsent_resume_authorized").Order("sequence").Find(&events).Error)
			require.Equal(t, originalEvent, events[0])
			if name != "append_once" {
				require.Error(t, err)
				require.Len(t, events, 1)
				return
			}
			require.NoError(t, err)
			require.Len(t, events, 2)
			require.NotEqual(t, prior.Key, result.Key)
			require.False(t, result.AlreadyResumed)
			again, err := s.ResumeReconciledPlanner(ctx, owner, run.ID, fresh.ID, sequence, recovery)
			require.NoError(t, err)
			require.True(t, again.AlreadyResumed)
			require.Equal(t, result.Key, again.Key)
			require.NoError(t, s.DB.First(&run, "id = ?", run.ID).Error)
			require.Equal(t, before.StartedModelSteps, run.StartedModelSteps)
			require.Equal(t, before.SettledQuota, run.SettledQuota)
			require.Zero(t, run.ReservedQuota)
			var saved model.TeamPlannerAttempt
			require.NoError(t, s.DB.First(&saved, "id = ?", fresh.ID).Error)
			require.Equal(t, *fresh, saved)
		})
	}
}
