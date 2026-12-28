package service

import (
	"context"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRecoverStalePlanningRunMarksWakeWithoutCreatingModelAttempt(t *testing.T) {
	runs, _, owner, _, receipt := teamRunFixture(t)
	require.NoError(t, runs.DB.AutoMigrate(&model.TeamPlannerAttempt{}))
	accepted, _ := startTeamRun(t, runs, owner, receipt)
	old := time.Now().Unix() - int64(teamPlannerRecoveryStaleAfter/time.Second) - 1
	require.NoError(t, runs.DB.Model(&model.TeamRun{}).Where("id = ?", accepted.RunID).
		Updates(map[string]any{"created_at": old, "updated_at": old, "next_action": "", "next_check_at": 0}).Error)
	stale, err := (TeamPlannerService{DB: runs.DB}).HasStalePlanningRuns(context.Background(), time.Now().Unix(), 128)
	require.NoError(t, err)
	assert.True(t, stale, "scheduler hint should create a task only for a stale run")

	summary, err := (TeamPlannerService{DB: runs.DB}).RecoverStalePlanningRuns(context.Background(), 128)
	require.NoError(t, err)
	assert.Equal(t, 1, summary.Scanned)
	assert.Equal(t, 1, summary.Marked)

	var run model.TeamRun
	require.NoError(t, runs.DB.First(&run, "id = ?", accepted.RunID).Error)
	assert.Equal(t, "planning", run.State)
	assert.Equal(t, "planner_resume_required", run.NextAction)
	assert.Greater(t, run.NextCheckAt, time.Now().Unix())
	stale, err = (TeamPlannerService{DB: runs.DB}).HasStalePlanningRuns(context.Background(), time.Now().Unix(), 128)
	require.NoError(t, err)
	assert.False(t, stale, "the marker suppresses repeated SystemTask rows until the client resumes")
	var attempts int64
	require.NoError(t, runs.DB.Model(&model.TeamPlannerAttempt{}).Where("run_id = ?", run.ID).Count(&attempts).Error)
	assert.Zero(t, attempts, "the durable wake must not create or replay a planner request")

	// The next scheduled pass is deduplicated by NextCheckAt and does not flood
	// the event stream while the authenticated client is offline.
	second, err := (TeamPlannerService{DB: runs.DB}).RecoverStalePlanningRuns(context.Background(), 128)
	require.NoError(t, err)
	assert.Equal(t, 0, second.Marked)
	assert.Equal(t, 1, second.Skipped)

	var events []model.TeamRunEvent
	require.NoError(t, runs.DB.Where("run_id = ? AND kind = ?", run.ID, "planner.resume_required").Find(&events).Error)
	assert.Len(t, events, 1)
}

func TestRecoverStalePlannerDoesNotWakeLiveClaim(t *testing.T) {
	runs, _, owner, _, receipt := teamRunFixture(t)
	require.NoError(t, runs.DB.AutoMigrate(&model.TeamPlannerAttempt{}))
	accepted, _ := startTeamRun(t, runs, owner, receipt)
	old := time.Now().Unix() - int64(teamPlannerRecoveryStaleAfter/time.Second) - 1
	run, err := runs.Read(context.Background(), owner, accepted.RunID)
	require.NoError(t, err)
	require.NoError(t, runs.DB.Model(&model.TeamRun{}).Where("id = ?", run.ID).
		Updates(map[string]any{"created_at": old, "updated_at": old, "next_action": "", "next_check_at": 0}).Error)
	attempt := model.TeamPlannerAttempt{ID: "recovery-live-attempt", RunID: run.ID, IdempotencyKey: "recovery-live-key", OwnerKey: run.OwnerKey, RunVersion: run.Version, WorkerEpoch: run.WorkerEpoch, CreatedAt: old, ClaimID: "live-claim", ClaimExpiresAt: time.Now().Unix() + 60}
	require.NoError(t, runs.DB.Create(&attempt).Error)
	require.NoError(t, runs.DB.Create(&model.TeamModelStep{ID: attempt.ID, RunID: run.ID, IdempotencyKey: "planner:recovery-live-key", State: "prepared", CreatedAt: old, UpdatedAt: old}).Error)

	summary, err := (TeamPlannerService{DB: runs.DB}).RecoverStalePlanningRuns(context.Background(), 128)
	require.NoError(t, err)
	assert.Equal(t, 1, summary.Scanned)
	assert.Zero(t, summary.Marked)
	assert.Equal(t, 1, summary.Skipped)
	var unchanged model.TeamRun
	require.NoError(t, runs.DB.First(&unchanged, "id = ?", run.ID).Error)
	assert.NotEqual(t, "planner_resume_required", unchanged.NextAction)
}
