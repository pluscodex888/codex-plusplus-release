package service

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func openTeamPatrolTestDB(t *testing.T, path string) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(path+"?_pragma=busy_timeout(5000)"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })
	require.NoError(t, db.AutoMigrate(&model.TeamRun{}, &model.TeamTask{}, &model.TeamRunEvent{}, &model.TeamGoalPatrolReport{}, &model.TeamContextReceipt{}, &model.TeamExpertEscalation{}))
	return db
}

func TestTeamGoalPatrolAdmissionAgeAndState(t *testing.T) {
	now := time.Now().Unix()
	for _, tc := range []struct {
		name, state, kind string
		created           int64
		want              int
	}{
		{"59m59s", "running", "", now - 3599, 0},
		{"exactly1h", "running", "", now - 3600, 1},
		{"older", "planning", "", now - 7200, 1},
		{"future", "running", "", now + 1, 0},
		{"unknown_age", "running", "", -1, 0},
		{"completed", "completed", "", now - 7200, 0},
		{"canceled", "canceled", "", now - 7200, 0},
		{"paused", "paused", "", now - 7200, 0},
		{"intake", "running", "intake", now - 7200, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := openTeamPatrolTestDB(t, filepath.Join(t.TempDir(), "patrol.db"))
			run := model.TeamRun{ID: "run", OwnerKey: "owner", ProjectID: "project", State: tc.state, WorkstreamKind: tc.kind, CreatedAt: tc.created, UpdatedAt: now}
			require.NoError(t, db.Create(&run).Error)
			summary, err := (TeamRunService{DB: db}).patrolTeamGoalsAt(context.Background(), 16, now)
			require.NoError(t, err)
			assert.Equal(t, tc.want, summary.ReportsCreated)
			var count int64
			require.NoError(t, db.Model(&model.TeamGoalPatrolReport{}).Count(&count).Error)
			assert.EqualValues(t, tc.want, count)
			if tc.want == 0 {
				var stored model.TeamRun
				require.NoError(t, db.First(&stored, "id = ?", run.ID).Error)
				assert.Equal(t, run, stored)
			}
		})
	}
}

func TestTeamGoalPatrolRollingIntervalSurvivesReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "patrol.db")
	db := openTeamPatrolTestDB(t, path)
	// The first report occurs at 10:59. Crossing 11:00 is not another hour.
	firstAt := time.Date(2026, 10, 1, 10, 59, 0, 0, time.UTC).Unix()
	run := model.TeamRun{ID: "run", OwnerKey: "owner", ProjectID: "project", State: "planning", CreatedAt: firstAt - 7200}
	require.NoError(t, db.Create(&run).Error)
	first, err := (TeamRunService{DB: db}).patrolTeamGoalsAt(context.Background(), 16, firstAt)
	require.NoError(t, err)
	assert.Equal(t, 1, first.ReportsCreated)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	require.NoError(t, sqlDB.Close())
	s := TeamRunService{DB: openTeamPatrolTestDB(t, path)}
	for _, offset := range []int64{60, 3599, 3600} {
		summary, err := s.patrolTeamGoalsAt(context.Background(), 16, firstAt+offset)
		require.NoError(t, err)
		if offset < 3600 {
			assert.Zero(t, summary.ReportsCreated)
			assert.Zero(t, summary.Findings)
		} else {
			assert.Equal(t, 1, summary.ReportsCreated)
		}
	}
	var reports []model.TeamGoalPatrolReport
	require.NoError(t, s.DB.Order("window_end").Find(&reports).Error)
	require.Len(t, reports, 2)
	assert.Equal(t, int64(3600), reports[1].WindowEnd-reports[0].WindowEnd)
}

func TestTeamGoalPatrolQuotaScopeAndHelpIndependence(t *testing.T) {
	db := openTeamPatrolTestDB(t, filepath.Join(t.TempDir(), "patrol.db"))
	now := time.Now().Unix()
	run := model.TeamRun{ID: "run", OwnerKey: "owner", ProjectID: "project", State: "planning", CreatedAt: now - 7200}
	require.NoError(t, db.Create(&run).Error)
	// Neither another scope's reports nor three issue-help claims consume this patrol.
	for i, report := range []model.TeamGoalPatrolReport{
		{ID: "foreign-owner", OwnerKey: "other", ProjectID: run.ProjectID, RunID: run.ID},
		{ID: "foreign-project", OwnerKey: run.OwnerKey, ProjectID: "other", RunID: run.ID},
		{ID: "foreign-run", OwnerKey: run.OwnerKey, ProjectID: run.ProjectID, RunID: "other"},
	} {
		report.PatrolWindowKey, report.CreatedAt, report.WindowEnd = report.ID, now, now
		require.NoError(t, db.Create(&report).Error)
		claim := model.TeamExpertEscalation{ID: report.ID, CandidateKey: report.ID, OwnerKey: run.OwnerKey, ProjectID: run.ProjectID, CreatedAt: now - int64(i)}
		require.NoError(t, db.Create(&claim).Error)
	}
	limited, err := teamExpertHourlyLimitReached(db, run.OwnerKey, run.ProjectID, now)
	require.NoError(t, err)
	assert.True(t, limited)
	summary, err := (TeamRunService{DB: db}).patrolTeamGoalsAt(context.Background(), 16, now)
	require.NoError(t, err)
	assert.Equal(t, 1, summary.ReportsCreated)
	var count int64
	require.NoError(t, db.Model(&model.TeamExpertEscalation{}).Count(&count).Error)
	assert.EqualValues(t, 3, count)
	// Conversely, a persisted patrol report does not consume any help quota.
	require.NoError(t, db.Where("owner_key = ?", run.OwnerKey).Delete(&model.TeamExpertEscalation{}).Error)
	limited, err = teamExpertHourlyLimitReached(db, run.OwnerKey, run.ProjectID, now)
	require.NoError(t, err)
	assert.False(t, limited)
}

func TestTeamGoalPatrolConcurrentConnectionsCreateOneReport(t *testing.T) {
	path := filepath.Join(t.TempDir(), "patrol.db")
	firstDB, secondDB := openTeamPatrolTestDB(t, path), openTeamPatrolTestDB(t, path)
	now := time.Now().Unix()
	require.NoError(t, firstDB.Create(&model.TeamRun{ID: "run", OwnerKey: "owner", ProjectID: "project", State: "planning", CreatedAt: now - 7200}).Error)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	scanned, release := make(chan struct{}, 2), make(chan struct{})
	for _, db := range []*gorm.DB{firstDB, secondDB} {
		require.NoError(t, db.Callback().Query().After("gorm:query").Register("test_patrol_scan_barrier", func(tx *gorm.DB) {
			if _, ok := tx.Statement.Dest.(*[]model.TeamRun); !ok {
				return
			}
			scanned <- struct{}{}
			select {
			case <-release:
			case <-ctx.Done():
				tx.AddError(ctx.Err())
			}
		}))
	}
	type result struct {
		summary TeamGoalPatrolSummary
		err     error
	}
	results := make(chan result, 2)
	for _, db := range []*gorm.DB{firstDB, secondDB} {
		go func(db *gorm.DB) {
			summary, err := (TeamRunService{DB: db}).patrolTeamGoalsAt(ctx, 16, now)
			results <- result{summary, err}
		}(db)
	}
	for i := 0; i < 2; i++ {
		select {
		case <-scanned:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	close(release)
	created := 0
	for i := 0; i < 2; i++ {
		out := <-results
		require.NoError(t, out.err)
		created += out.summary.ReportsCreated
	}
	assert.Equal(t, 1, created)
	var reports, events int64
	require.NoError(t, firstDB.Model(&model.TeamGoalPatrolReport{}).Count(&reports).Error)
	require.NoError(t, firstDB.Model(&model.TeamRunEvent{}).Where("kind = ?", "goal.patrol_report").Count(&events).Error)
	assert.EqualValues(t, 1, reports)
	assert.EqualValues(t, 1, events)
}

func TestTeamGoalPatrolRechecksAdmissionAfterScan(t *testing.T) {
	for _, change := range []map[string]any{{"state": "completed"}, {"created_at": time.Now().Unix()}, {"workstream_kind": "intake"}} {
		db := openTeamPatrolTestDB(t, filepath.Join(t.TempDir(), "patrol.db"))
		now := time.Now().Unix()
		require.NoError(t, db.Create(&model.TeamRun{ID: "run", OwnerKey: "owner", ProjectID: "project", State: "planning", CreatedAt: now - 7200}).Error)
		var once sync.Once
		require.NoError(t, db.Callback().Query().After("gorm:query").Register("test_patrol_change_after_scan", func(tx *gorm.DB) {
			if _, ok := tx.Statement.Dest.(*[]model.TeamRun); ok {
				once.Do(func() { tx.AddError(db.Model(&model.TeamRun{}).Where("id = ?", "run").Updates(change).Error) })
			}
		}))
		summary, err := (TeamRunService{DB: db}).patrolTeamGoalsAt(context.Background(), 16, now)
		require.NoError(t, err)
		assert.Zero(t, summary.ReportsCreated)
	}
}

func TestTeamGoalPatrolReportAndFindingCommitTogether(t *testing.T) {
	db := openTeamPatrolTestDB(t, filepath.Join(t.TempDir(), "patrol.db"))
	now := time.Now().Unix()
	require.NoError(t, db.Create(&model.TeamRun{ID: "run", OwnerKey: "owner", ProjectID: "project", State: "running", CreatedAt: now - 7200}).Error)
	injected := errors.New("injected patrol event persistence failure")
	require.NoError(t, db.Callback().Create().Before("gorm:create").Register("test_fail_patrol_event", func(tx *gorm.DB) {
		if event, ok := tx.Statement.Dest.(*model.TeamRunEvent); ok && event.Kind == "goal.patrol_drift" {
			tx.AddError(injected)
		}
	}))
	s := TeamRunService{DB: db}
	_, err := s.patrolTeamGoalsAt(context.Background(), 16, now)
	require.ErrorIs(t, err, injected)
	var count int64
	require.NoError(t, db.Model(&model.TeamGoalPatrolReport{}).Count(&count).Error)
	assert.Zero(t, count)
	var run model.TeamRun
	require.NoError(t, db.First(&run, "id = ?", "run").Error)
	assert.Equal(t, "running", run.State)
	assert.Zero(t, run.EventSequence)
	require.NoError(t, db.Callback().Create().Remove("test_fail_patrol_event"))
	summary, err := s.patrolTeamGoalsAt(context.Background(), 16, now)
	require.NoError(t, err)
	assert.Equal(t, 1, summary.ReportsCreated)
	assert.Equal(t, 1, summary.FrozenRuns)
}
