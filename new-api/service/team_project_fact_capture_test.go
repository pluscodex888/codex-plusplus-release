package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	mysqlDriver "github.com/go-sql-driver/mysql"
	"github.com/stretchr/testify/require"
	mysqlDialect "gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func teamFactCaptureFixture(t *testing.T) (TeamProjectFactCaptureService, model.TeamProject) {
	t.Helper()
	view, p := teamDashboardFixture(t)
	require.NoError(t, view.DB.AutoMigrate(&model.TeamModelStep{}, &model.TeamProjectFactCapture{}, &model.TeamProjectFactCaptureSource{}, &model.TeamProjectFactPage{}, &model.TeamProjectFactCaptureHead{}))
	require.NoError(t, view.DB.AutoMigrate(model.TeamProjectFactStagingModels()...))
	// A canceled SQL connection must not erase a :memory: database and mask
	// actual rollback/reconciliation behavior. Persist only synthetic runtime.
	runtimeRoot, err := os.MkdirTemp(os.TempDir(), "answer-fact-capture-r483-")
	require.NoError(t, err)
	file := filepath.Join(runtimeRoot, "fixture.sqlite")
	t.Logf("retained_runtime=%s creator=service/team_project_fact_capture_test.go", runtimeRoot)
	require.NoError(t, view.DB.Exec("VACUUM INTO ?", file).Error)
	db, err := gorm.Open(sqlite.Open(file), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })
	return TeamProjectFactCaptureService{DB: db, Now: view.Now}, p
}

func teamFactAssertNoCopiedRows(t *testing.T, s TeamProjectFactCaptureService, id string) {
	t.Helper()
	for _, spec := range model.TeamProjectFactSourceSpecs() {
		var count int64
		require.NoError(t, s.DB.Table(spec.StagingTable).Where("capture_id = ?", id).Count(&count).Error)
		require.Zero(t, count, spec.Kind)
	}
	var checkpoints int64
	require.NoError(t, s.DB.Model(&model.TeamProjectFactCaptureSource{}).Where("capture_id = ?", id).Count(&checkpoints).Error)
	require.Zero(t, checkpoints)
}

func TestTeamProjectFactCaptureCopiesLargeExactCutAndReusesRequest(t *testing.T) {
	s, p := teamFactCaptureFixture(t)
	ctx := context.Background()
	// Only fixture generation is batched in Go. The capture itself must issue
	// database-side INSERT SELECT and never load the 5003 source task rows.
	for start := 0; start < 5001; start += 200 {
		batch := []model.TeamTask{}
		for i := start; i < min(start+200, 5001); i++ {
			batch = append(batch, model.TeamTask{ID: fmt.Sprintf("bulk-%05d", i), RunID: "run-a", TaskKey: fmt.Sprintf("key-%05d", i), PlanVersion: 1, Version: 1, State: "ready"})
		}
		require.NoError(t, s.DB.Create(&batch).Error)
	}
	original := " {\r\n  \"中文\" : [1, 2], \"exact\" : true\r\n}\n"
	require.NoError(t, s.DB.Model(&model.TeamTask{}).Where("id = ?", "task-a").Updates(map[string]any{"result_json": model.TeamDocument(original), "specification": nil, "waiting_reason": ""}).Error)
	require.NoError(t, s.DB.Create(&model.TeamRun{ID: "same-config", OwnerKey: p.OwnerKey, UserID: p.UserID, AnswerUserID: p.AnswerUserID, ProjectID: p.ID, TeamID: p.TeamID, ConfigSnapshotID: 1}).Error)
	require.NoError(t, s.DB.Create(&model.TeamRun{ID: "foreign-owner-run", OwnerKey: teamScopeKey(2, "other"), UserID: 2, AnswerUserID: "other", ProjectID: p.ID, TeamID: 22}).Error)
	require.NoError(t, s.DB.Create(&model.TeamTask{ID: "foreign-task", RunID: "foreign-owner-run", TaskKey: "foreign", PlanVersion: 1}).Error)
	require.NoError(t, s.DB.Create(&model.TeamToolOperation{ID: "orphan-tool", RunID: "run-a", TaskID: "task-no-longer-present", OperationKey: "orphan-op", ResultJSON: " {\"raw\": 1} "}).Error)
	require.NoError(t, s.DB.Create(&model.TeamTaskResultReviewEpisode{ID: "missing-run-review", OwnerKey: p.OwnerKey, ProjectID: p.ID, RunID: "missing-run", TaskID: "missing-task", EpisodeKey: "missing-review-key", DecisionJSON: " {\"decision\": true} "}).Error)
	require.NoError(t, s.DB.Create(&model.TeamRunEvent{ID: 1, RunID: "run-a", Sequence: 1, Kind: "known", Payload: " {\"event\":1} "}).Error)
	require.NoError(t, s.DB.Create(&model.TeamRunEvent{ID: 2, RunID: "run-a", Sequence: 2, Kind: "beyond-fixed-sequence", Payload: "{}"}).Error)
	var sourceQueryLoadedRows bool
	callback := "test:fact-no-full-task-select"
	require.NoError(t, s.DB.Callback().Query().After("gorm:query").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Table == "team_tasks" && tx.RowsAffected > 1 {
			sourceQueryLoadedRows = true
		}
	}))
	t.Cleanup(func() { _ = s.DB.Callback().Query().Remove(callback) })
	first, err := s.Capture(ctx, 1, p.ID, "request-stable")
	require.NoError(t, err)
	require.Equal(t, "staged", first.State)
	require.False(t, sourceQueryLoadedRows)
	counts := map[string]int64{}
	require.NoError(t, common.Unmarshal([]byte(first.SourceCountsJSON), &counts))
	require.Len(t, counts, 15)
	require.EqualValues(t, 5003, counts["tasks"])
	require.EqualValues(t, 2, counts["runs"])
	require.EqualValues(t, 1, counts["execution_snapshots"], "shared configuration copied once")
	require.EqualValues(t, 1, counts["tool_operations"], "orphan task binding cannot erase an original")
	require.EqualValues(t, 1, counts["result_review_episodes"])
	require.EqualValues(t, 1, counts["run_events"])
	var staged model.TeamCaptureTask
	require.NoError(t, s.DB.First(&staged, "capture_id = ? AND id = ?", first.ID, "task-a").Error)
	require.NotNil(t, staged.ResultJSON)
	require.Equal(t, original, string(*staged.ResultJSON))
	require.Nil(t, staged.Specification)
	require.NotNil(t, staged.WaitingReason)
	require.Empty(t, *staged.WaitingReason)
	require.NoError(t, s.DB.Model(&model.TeamTask{}).Where("id = ?", "task-a").Update("result_json", model.TeamDocument("{\"new\":true}")).Error)
	second, err := s.Capture(ctx, 1, p.ID, "request-stable")
	require.NoError(t, err)
	require.Equal(t, first.ID, second.ID)
	require.Equal(t, first.CopyAttempt, second.CopyAttempt)
	require.Equal(t, first.SourceCountsJSON, second.SourceCountsJSON)
	require.NoError(t, s.DB.First(&staged, "capture_id = ? AND id = ?", first.ID, "task-a").Error)
	require.Equal(t, original, string(*staged.ResultJSON))
	newCut, err := s.Capture(ctx, 1, p.ID, "request-new-facts")
	require.NoError(t, err)
	require.NotEqual(t, first.ID, newCut.ID)
	staged = model.TeamCaptureTask{}
	require.NoError(t, s.DB.First(&staged, "capture_id = ? AND id = ?", newCut.ID, "task-a").Error)
	require.Equal(t, "{\"new\":true}", string(*staged.ResultJSON))
	_, err = s.Capture(ctx, 2, p.ID, "request-stable")
	require.ErrorIs(t, err, model.ErrTeamNotFound)
}

func TestTeamProjectFactCaptureRollbackBudgetAndFailureHistory(t *testing.T) {
	for _, mode := range []string{"sql_failure", "explicit_budget", "canceled"} {
		t.Run(mode, func(t *testing.T) {
			s, p := teamFactCaptureFixture(t)
			ctx := context.Background()
			var cancel context.CancelFunc
			if mode == "explicit_budget" {
				s.MaxRows = 1
			}
			if mode == "canceled" {
				ctx, cancel = context.WithCancel(ctx)
				defer cancel()
			}
			callback := "test:fact-injected-copy"
			if mode != "explicit_budget" {
				require.NoError(t, s.DB.Callback().Raw().Before("gorm:raw").Register(callback, func(tx *gorm.DB) {
					statement := tx.Statement.SQL.String()
					if strings.HasPrefix(statement, "INSERT INTO") && strings.Contains(statement, "team_capture_tasks") {
						if cancel != nil {
							cancel()
							tx.AddError(context.Canceled)
						} else {
							tx.AddError(errors.New("synthetic copy SQL failure"))
						}
					}
				}))
				defer func() { _ = s.DB.Callback().Raw().Remove(callback) }()
			}
			capture, err := s.Capture(ctx, 1, p.ID, "failure-"+mode)
			require.Error(t, err)
			require.NotNil(t, capture)
			require.NotEqual(t, "staged", capture.State)
			teamFactAssertNoCopiedRows(t, s, capture.ID)
			var saved model.TeamProjectFactCapture
			require.NoError(t, s.DB.First(&saved, "id = ?", capture.ID).Error)
			require.Equal(t, "copy_retry_pending", saved.State)
			require.Contains(t, string(saved.FailureHistoryJSON), "code")
			require.EqualValues(t, 1, saved.CopyAttempt)
			if mode == "explicit_budget" {
				retry, err := s.Capture(context.Background(), 1, p.ID, "failure-"+mode)
				require.ErrorContains(t, err, "budget_unresolved")
				require.Equal(t, saved.CopyAttempt, retry.CopyAttempt)
			} else if mode == "sql_failure" {
				require.NoError(t, s.DB.Callback().Raw().Remove(callback))
				s.Now = func() time.Time { return time.Unix(saved.NextRetryAt+1, 0) }
				recovered, err := s.Capture(context.Background(), 1, p.ID, "failure-"+mode)
				require.NoError(t, err)
				require.Equal(t, saved.ID, recovered.ID)
				require.EqualValues(t, 2, recovered.CopyAttempt)
				require.Equal(t, saved.FailureHistoryJSON, recovered.FailureHistoryJSON)
			}
		})
	}
}

func TestTeamProjectFactCaptureReconcilesUnknownCommitWithoutRecopy(t *testing.T) {
	s, p := teamFactCaptureFixture(t)
	transactions := 0
	s.copyTransaction = func(db *gorm.DB, options *sql.TxOptions, work func(*gorm.DB) error) error {
		transactions++
		if err := db.Transaction(work, options); err != nil {
			return err
		}
		return errors.New("synthetic connection lost after commit")
	}
	capture, err := s.Capture(context.Background(), 1, p.ID, "commit-outcome")
	require.NoError(t, err)
	require.Equal(t, "staged", capture.State)
	require.Equal(t, 1, transactions)
	require.NoError(t, s.DB.Model(&model.TeamProjectFactCapture{}).Where("id = ?", capture.ID).Update("state", "paging").Error)
	same, err := s.Capture(context.Background(), 1, p.ID, "commit-outcome")
	require.NoError(t, err)
	require.Equal(t, capture.ID, same.ID)
	require.Equal(t, "paging", same.State)
	require.Equal(t, 1, transactions, "B2 work cannot restart B1")
}

type teamFactTestSQLState struct{ value string }

func (e teamFactTestSQLState) Error() string    { return "synthetic SQL with password=do-not-persist" }
func (e teamFactTestSQLState) SQLState() string { return e.value }

func TestTeamProjectFactCaptureDialectPlansAndSafeFailureClassification(t *testing.T) {
	tables := teamFactTransactionalTables()
	require.Len(t, tables, 34)
	for _, name := range []string{"team_project_fact_captures", "team_project_fact_capture_sources", "team_project_fact_pages", "team_project_fact_capture_heads"} {
		require.Contains(t, tables, name)
	}
	for _, dialect := range []gorm.Dialector{sqlite.Open(":memory:"), postgres.New(postgres.Config{}), mysqlDialect.New(mysqlDialect.Config{SkipInitializeWithVersion: true})} {
		t.Run(dialect.Name(), func(t *testing.T) {
			db := &gorm.DB{Config: &gorm.Config{Dialector: dialect}}
			s := TeamProjectFactCaptureService{DB: db}
			_, timeout, options, err := s.policy()
			require.NoError(t, err)
			require.Equal(t, 30*time.Second, timeout)
			switch dialect.Name() {
			case "sqlite":
				require.Nil(t, options)
			case "postgres":
				require.Equal(t, sql.LevelRepeatableRead, options.Isolation)
			case "mysql":
				require.Equal(t, sql.LevelSerializable, options.Isolation)
			}
			for _, spec := range model.TeamProjectFactSourceSpecs() {
				query, args, err := teamFactSourceSelection(db, spec, model.TeamProjectFactCapture{ID: "fixed-cut"}, model.TeamProject{ID: "project'unsafe", OwnerKey: "owner", UserID: 1, AnswerUserID: "answer"})
				require.NoError(t, err)
				require.NotContains(t, query, "project'unsafe")
				require.NotEmpty(t, args)
				require.NotContains(t, query, "SELECT *")
				if spec.Kind == "tasks" || spec.Kind == "tool_operations" {
					require.Contains(t, query, "team_capture_runs")
					require.Contains(t, query, "capture_id")
					require.Equal(t, []any{"fixed-cut"}, args)
				}
				if spec.Kind == "run_events" {
					require.Contains(t, query, "event_sequence")
				}
			}
		})
	}
	for _, tc := range []struct {
		cause  error
		suffix string
	}{{&mysqlDriver.MySQLError{Number: 1213, Message: "synthetic password=do-not-persist"}, "mysql_1213"}, {teamFactTestSQLState{"40001"}, "sqlstate_40001"}, {context.Canceled, "canceled"}, {errors.New("synthetic password=do-not-persist"), "database_error"}} {
		wrapped := &teamFactCopyStageError{Source: "tasks", Stage: "insert", Cause: tc.cause}
		code := teamFactCopyErrorCode(wrapped)
		require.Equal(t, "team_fact_copy_tasks_insert_"+tc.suffix, code)
		require.NotContains(t, code, "password")
		require.ErrorIs(t, wrapped, tc.cause)
		history, err := teamFactCopyFailureHistory(model.TeamProjectFactCapture{CopyAttempt: 1, CopyPolicy: "synthetic"}, code, 1)
		require.NoError(t, err)
		require.NotContains(t, string(history), "password")
	}
}
