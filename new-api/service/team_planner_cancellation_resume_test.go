package service

import (
	"context"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func canceledResumeFixture(t *testing.T) (TeamPlannerService, TeamOwner, model.TeamPlannerAttempt, TeamPlannerCancellationResumeAuthorization) {
	t.Helper()
	s, a, raw, wire := cancellationFixture(t)
	result, err := s.ReconcileVerifiedCancellation(context.Background(), a, 15, raw, wire, TeamBytesDigest(raw))
	require.NoError(t, err)
	var run model.TeamRun
	require.NoError(t, s.DB.First(&run, "id = ?", a.RunID).Error)
	now := time.Now().Unix()
	return s, TeamOwner{UserID: run.UserID, AnswerUserID: run.AnswerUserID}, a, TeamPlannerCancellationResumeAuthorization{RunID: a.RunID, AttemptID: a.ID, ReceiptSequence: run.EventSequence, EvidenceDigest: result.EvidenceDigest, RecoveryID: "canceled-window", IssuedAt: now, ExpiresAt: now + 600}
}

func TestTeamPlannerCancellationResumeNewStepSameRunAndBudget(t *testing.T) {
	s, owner, old, auth := canceledResumeFixture(t)
	ctx := context.Background()
	var before model.TeamRun
	require.NoError(t, s.DB.First(&before, "id = ?", old.RunID).Error)
	// Incidental observation events must not become new acceptance prerequisites.
	require.NoError(t, persistTeamRunEventTx(s.DB, &before, "diagnostic.observed", map[string]any{"kind": "progress-read"}))
	marker, err := s.ResumeCanceledPlanner(ctx, owner, auth)
	require.NoError(t, err)
	require.False(t, marker.AlreadyResumed)
	replay, err := s.ResumeCanceledPlanner(ctx, owner, auth)
	require.NoError(t, err)
	require.True(t, replay.AlreadyResumed)
	require.Equal(t, marker.Key, replay.Key)
	key, err := s.PlannerControlKey(ctx, owner, old.RunID, "ordinary")
	require.NoError(t, err)
	require.Equal(t, marker.Key, key)
	next, step, err := s.PrepareForControl(ctx, owner, old.RunID, key)
	require.NoError(t, err)
	require.NotEqual(t, old.ID, next.ID)
	require.Equal(t, old.RunID, next.RunID)
	require.Equal(t, old.ConfigSnapshotID, next.ConfigSnapshotID)
	require.Equal(t, old.Model, next.Model)
	require.Equal(t, "prepared", step.State)
	require.Empty(t, next.ClaimID)
	require.Zero(t, step.ReservedQuota)
	duplicate, _, err := s.PrepareForControl(ctx, owner, old.RunID, key)
	require.NoError(t, err)
	require.Equal(t, next.ID, duplicate.ID)
	var after model.TeamRun
	require.NoError(t, s.DB.First(&after, "id = ?", old.RunID).Error)
	require.Equal(t, before.StartedModelSteps, after.StartedModelSteps)
	require.Equal(t, before.MaxModelSteps, after.MaxModelSteps)
	require.Equal(t, before.SettledQuota, after.SettledQuota)
	require.Zero(t, after.ReservedQuota)
	var saved model.TeamPlannerAttempt
	require.NoError(t, s.DB.First(&saved, "id = ?", old.ID).Error)
	require.Equal(t, old, saved)
	claimed, err := s.Claim(ctx, &old)
	require.NoError(t, err)
	require.False(t, claimed)
	claimed, err = s.Claim(ctx, next)
	require.NoError(t, err)
	require.True(t, claimed)
	require.NoError(t, s.Reserve(ctx, *next, 500))
	require.NoError(t, s.DB.First(&after, "id = ?", old.RunID).Error)
	require.Equal(t, before.StartedModelSteps+1, after.StartedModelSteps)
	require.Equal(t, before.MaxModelSteps, after.MaxModelSteps)
	// Replaying authorization after preparing/reserving cannot consume again.
	replay, err = s.ResumeCanceledPlanner(ctx, owner, auth)
	require.NoError(t, err)
	require.True(t, replay.AlreadyResumed)
	require.NoError(t, s.DB.First(&after, "id = ?", old.RunID).Error)
	require.Equal(t, before.StartedModelSteps+1, after.StartedModelSteps)
}

func TestTeamPlannerCancellationResumeRejectsStopsAndForeignScope(t *testing.T) {
	for _, name := range []string{"owner", "evidence", "receipt", "expired", "future", "long_window", "user_pause", "cancel", "epoch", "context", "turn", "active_step", "step_budget", "cost_budget", "claim_changed", "still_unknown", "reserved", "charged"} {
		t.Run(name, func(t *testing.T) {
			s, owner, a, auth := canceledResumeFixture(t)
			var run model.TeamRun
			require.NoError(t, s.DB.First(&run, "id = ?", a.RunID).Error)
			switch name {
			case "owner":
				owner.UserID++
			case "evidence":
				auth.EvidenceDigest = TeamBytesDigest([]byte("other"))
			case "receipt":
				auth.ReceiptSequence--
			case "expired":
				auth.IssuedAt = time.Now().Unix() - 601
				auth.ExpiresAt = time.Now().Unix() - 1
			case "future":
				auth.IssuedAt = time.Now().Unix() + 60
				auth.ExpiresAt = auth.IssuedAt + 60
			case "long_window":
				auth.ExpiresAt = auth.IssuedAt + 601
			case "user_pause":
				require.NoError(t, persistTeamRunEventTx(s.DB, &run, "run.paused", map[string]any{"reason": "user"}))
			case "cancel":
				require.NoError(t, s.DB.Model(&run).Update("state", "cancel_requested").Error)
			case "epoch":
				require.NoError(t, s.DB.Model(&run).Update("worker_epoch", run.WorkerEpoch+1).Error)
			case "context":
				require.NoError(t, s.DB.Model(&run).Update("input_snapshot_id", "changed").Error)
			case "turn":
				require.NoError(t, s.DB.Model(&run).Update("latest_turn_id", "changed").Error)
			case "active_step":
				require.NoError(t, s.DB.Create(&model.TeamModelStep{ID: "other", RunID: run.ID, IdempotencyKey: "other", State: "unknown"}).Error)
			case "step_budget":
				require.NoError(t, s.DB.Model(&run).Update("max_model_steps", run.StartedModelSteps).Error)
			case "cost_budget":
				require.NoError(t, s.DB.Model(&run).Update("settled_quota", run.MaxCostQuota).Error)
			case "claim_changed":
				require.NoError(t, s.DB.Model(&a).Update("claim_id", "").Error)
			case "still_unknown":
				require.NoError(t, s.DB.Model(&model.TeamModelStep{}).Where("id = ?", a.ID).Update("state", "unknown").Error)
			case "reserved":
				require.NoError(t, s.DB.Model(&model.TeamModelStep{}).Where("id = ?", a.ID).Update("reserved_quota", 1).Error)
			case "charged":
				require.NoError(t, s.DB.Model(&model.TeamModelStep{}).Where("id = ?", a.ID).Update("actual_quota", 1).Error)
			}
			_, err := s.ResumeCanceledPlanner(context.Background(), owner, auth)
			require.Error(t, err)
			var count int64
			require.NoError(t, s.DB.Model(&model.TeamRunEvent{}).Where("run_id = ? AND kind = ?", run.ID, "planner.cancellation_resume_authorized").Count(&count).Error)
			require.Zero(t, count)
		})
	}
}

func TestTeamPlannerCancellationResumeCannotRenewOrCrossVersion(t *testing.T) {
	s, owner, a, auth := canceledResumeFixture(t)
	ctx := context.Background()
	_, err := s.ResumeCanceledPlanner(ctx, owner, auth)
	require.NoError(t, err)
	changed := auth
	changed.RecoveryID = "another-window"
	_, err = s.ResumeCanceledPlanner(ctx, owner, changed)
	require.Error(t, err)
	changed = auth
	changed.IssuedAt++
	changed.ExpiresAt++
	_, err = s.ResumeCanceledPlanner(ctx, owner, changed)
	require.Error(t, err)
	require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", a.RunID).Update("version", a.RunVersion+1).Error)
	key, err := s.PlannerControlKey(ctx, owner, a.RunID, "ordinary-new-version")
	require.NoError(t, err)
	require.Equal(t, "ordinary-new-version", key)
}
