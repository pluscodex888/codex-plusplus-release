package service

import (
	"path/filepath"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func openTeamStagnationTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "stagnation.db")+"?_pragma=busy_timeout(5000)"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })
	require.NoError(t, db.AutoMigrate(&model.TeamRun{}, &model.TeamTask{}, &model.TeamRunEvent{}, &model.TeamModelStep{}, &model.TeamToolOperation{}, &model.TeamSemanticAcceptance{}))
	return db
}

func TestTeamStagnationUsesDurableProgressAndDeduplicatesEpisode(t *testing.T) {
	const now int64 = 1000000
	db := openTeamStagnationTestDB(t)
	run := model.TeamRun{ID: "stagnant-run", State: "running", Version: 7, WorkerEpoch: 3, GoalAnchorDigest: TeamBytesDigest([]byte("goal")), CreatedAt: now - 12*3600, UpdatedAt: now}
	require.NoError(t, db.Create(&run).Error)
	require.NoError(t, db.Create(&model.TeamModelStep{ID: "completed-step", RunID: run.ID, TaskID: "parent-task", State: "completed", CreatedAt: now - 7*3600, UpdatedAt: now - 6*3600}).Error)
	require.NoError(t, db.Create(&model.TeamSemanticAcceptance{ID: "acceptance", RunID: run.ID, SubmissionID: "submission", Decision: "accept", CreatedAt: now - 7*3600}).Error)

	s := TeamRunService{DB: db}
	first, err := s.refreshTeamStagnation(&run, now)
	require.NoError(t, err)
	assert.True(t, first.Detected)
	assert.Equal(t, now-6*3600, first.LastVerifiedStepProgressAt)
	assert.Equal(t, now-7*3600, first.LastBusinessAcceptanceAt)
	assert.NotEmpty(t, first.EpisodeKey)
	assert.Equal(t, "pending", run.StagnationEscalationState)

	var events int64
	require.NoError(t, db.Model(&model.TeamRunEvent{}).Where("run_id = ? AND kind = ?", run.ID, "team.stagnation_detected").Count(&events).Error)
	assert.Equal(t, int64(1), events)

	var reloaded model.TeamRun
	require.NoError(t, db.First(&reloaded, "id = ?", run.ID).Error)
	// A later heartbeat/report call does not alter the progress clock or create
	// another escalation for the same evidence episode.
	reloaded.UpdatedAt = now
	second, err := s.refreshTeamStagnation(&reloaded, now+60)
	require.NoError(t, err)
	assert.True(t, second.Detected)
	assert.Equal(t, first.EpisodeKey, second.EpisodeKey)
	require.NoError(t, db.Model(&model.TeamRunEvent{}).Where("run_id = ? AND kind = ?", run.ID, "team.stagnation_detected").Count(&events).Error)
	assert.Equal(t, int64(1), events)

	// Incremental version changes preserve the episode key because the durable
	// evidence baseline is unchanged.
	reloaded.Version++
	require.NoError(t, db.Model(&model.TeamRun{}).Where("id = ?", run.ID).Update("version", reloaded.Version).Error)
	third, err := s.refreshTeamStagnation(&reloaded, now+120)
	require.NoError(t, err)
	assert.Equal(t, first.EpisodeKey, third.EpisodeKey)
	assert.Equal(t, "pending", reloaded.StagnationEscalationState)
}

func TestTeamStagnationWithoutVerifiedEvidenceRemainsUnknown(t *testing.T) {
	const now int64 = 1000000
	db := openTeamStagnationTestDB(t)
	run := model.TeamRun{ID: "no-evidence", State: "running", CreatedAt: now - 12*3600, UpdatedAt: now}
	require.NoError(t, db.Create(&run).Error)

	snapshot, err := (TeamRunService{DB: db}).refreshTeamStagnation(&run, now)
	require.NoError(t, err)
	assert.False(t, snapshot.Detected)
	assert.Zero(t, snapshot.StagnationSeconds)
	assert.Empty(t, run.StagnationEpisodeKey)
	assert.Empty(t, run.StagnationEscalationState)
	var events int64
	require.NoError(t, db.Model(&model.TeamRunEvent{}).Where("run_id = ?", run.ID).Count(&events).Error)
	assert.Zero(t, events)
}
