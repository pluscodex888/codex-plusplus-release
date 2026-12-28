package service

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type teamDispatchFixture struct {
	s       TeamDispatchService
	owner   TeamOwner
	run     model.TeamRun
	task    model.TeamTask
	request TeamDispatchRequest
}

func newTeamDispatchFixture(t *testing.T) teamDispatchFixture {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })
	migrations := []any{&model.TeamRun{}, &model.TeamTask{}}
	migrations = append(migrations, model.TeamDispatchModels()...)
	require.NoError(t, db.AutoMigrate(migrations...))
	owner := TeamOwner{UserID: 7, AnswerUserID: "answer-owner-7"}
	run := model.TeamRun{ID: "run-dispatch-1", OwnerKey: teamScopeKey(owner.UserID, owner.AnswerUserID), UserID: owner.UserID, AnswerUserID: owner.AnswerUserID, TeamID: 11, ProjectID: "project-1", SessionID: "session-1", WorkspaceID: "workspace-1", WorkspaceEpoch: "workspace-epoch-1", State: "running", Version: 3, WorkerEpoch: 4}
	task := model.TeamTask{ID: "task-dispatch-1", RunID: run.ID, TaskKey: "implementation", PlanVersion: run.Version, Version: 2, WorkerEpoch: run.WorkerEpoch, State: "ready", RoleKey: model.TeamRoleMainProgram}
	require.NoError(t, db.Create(&run).Error)
	require.NoError(t, db.Create(&task).Error)
	request := TeamDispatchRequest{RunID: run.ID, TaskID: task.ID, SessionID: run.SessionID, DispatchKey: "dispatch-key-1", WorkspaceEpoch: run.WorkspaceEpoch, RunVersion: run.Version, WorkerEpoch: run.WorkerEpoch, TaskRevision: task.Version, Payload: []byte(`{"role":"main_program","input":"implement"}`)}
	return teamDispatchFixture{s: TeamDispatchService{DB: db}, owner: owner, run: run, task: task, request: request}
}

func requireTeamDispatchError(t *testing.T, err error, code string) {
	t.Helper()
	var protocol *dto.TeamProtocolError
	require.Error(t, err)
	require.ErrorAs(t, err, &protocol)
	assert.Equal(t, code, protocol.Code)
}

func TestTeamDispatchEnqueueIsStrictlyBoundAndIdempotent(t *testing.T) {
	f := newTeamDispatchFixture(t)
	ctx := context.Background()
	first, err := f.s.Enqueue(ctx, f.owner, f.request)
	require.NoError(t, err)
	require.NotNil(t, first)
	assert.Equal(t, TeamDispatchPending, first.State)
	assert.EqualValues(t, 1, first.Revision)
	assert.EqualValues(t, 1, first.EventSequence)
	second, err := f.s.Enqueue(ctx, f.owner, f.request)
	require.NoError(t, err)
	assert.Equal(t, first.ID, second.ID)
	assert.Equal(t, first.RequestDigest, second.RequestDigest)
	var events []model.TeamDispatchEvent
	require.NoError(t, f.s.DB.Where("dispatch_id = ?", first.ID).Find(&events).Error)
	assert.Len(t, events, 1)
	assert.Equal(t, TeamDispatchPending, events[0].State)

	changed := f.request
	changed.Payload = []byte(`{"role":"main_program","input":"different"}`)
	_, err = f.s.Enqueue(ctx, f.owner, changed)
	requireTeamDispatchError(t, err, "team_dispatch_idempotency_conflict")

	wrongSession := f.request
	wrongSession.SessionID = "session-other"
	_, err = f.s.Enqueue(ctx, f.owner, wrongSession)
	requireTeamDispatchError(t, err, "team_dispatch_binding_conflict")
}

func TestTeamDispatchStateMachinePersistsCASAndReplayEvents(t *testing.T) {
	f := newTeamDispatchFixture(t)
	ctx := context.Background()
	record, err := f.s.Enqueue(ctx, f.owner, f.request)
	require.NoError(t, err)
	transition := func(state string, revision int64, result []byte, errorCode string) *model.TeamDispatchRecord {
		next, e := f.s.Transition(ctx, f.owner, TeamDispatchTransition{RecordID: record.ID, RunID: f.run.ID, TaskID: f.task.ID, SessionID: f.run.SessionID, WorkspaceEpoch: f.run.WorkspaceEpoch, RunVersion: f.run.Version, WorkerEpoch: f.run.WorkerEpoch, TaskRevision: f.task.Version, ExpectedRevision: revision, State: state, Result: result, ErrorCode: errorCode})
		require.NoError(t, e)
		record = next
		return next
	}
	transition(TeamDispatchLeased, 1, nil, "")
	transition(TeamDispatchSent, 2, nil, "")
	transition(TeamDispatchSucceeded, 3, []byte(`{"ok":true}`), "")
	assert.Equal(t, TeamDispatchSucceeded, record.State)
	assert.EqualValues(t, 4, record.Revision)
	assert.NotEmpty(t, record.ResultDigest)

	_, err = f.s.Transition(ctx, f.owner, TeamDispatchTransition{RecordID: record.ID, RunID: f.run.ID, TaskID: f.task.ID, SessionID: f.run.SessionID, WorkspaceEpoch: f.run.WorkspaceEpoch, RunVersion: f.run.Version, WorkerEpoch: f.run.WorkerEpoch, TaskRevision: f.task.Version, ExpectedRevision: 3, State: TeamDispatchFailed, ErrorCode: "late"})
	requireTeamDispatchError(t, err, "team_dispatch_revision_conflict")

	replay, err := f.s.Replay(ctx, f.owner, TeamDispatchReplayQuery{RecordID: record.ID, RunID: f.run.ID, TaskID: f.task.ID, SessionID: f.run.SessionID, WorkspaceEpoch: f.run.WorkspaceEpoch, RunVersion: f.run.Version, WorkerEpoch: f.run.WorkerEpoch, TaskRevision: f.task.Version})
	require.NoError(t, err)
	require.Equal(t, TeamDispatchSucceeded, replay.Record.State)
	require.Len(t, replay.Events, 4)
	assert.Equal(t, int64(1), replay.Events[0].Sequence)
	assert.Equal(t, int64(4), replay.Events[3].Sequence)
	assert.Equal(t, TeamDispatchSucceeded, replay.Events[3].State)

	_, err = f.s.Replay(ctx, TeamOwner{UserID: 99, AnswerUserID: "other"}, TeamDispatchReplayQuery{RecordID: record.ID, RunID: f.run.ID, TaskID: f.task.ID, SessionID: f.run.SessionID, WorkspaceEpoch: f.run.WorkspaceEpoch, RunVersion: f.run.Version, WorkerEpoch: f.run.WorkerEpoch, TaskRevision: f.task.Version})
	requireTeamDispatchError(t, err, "team_dispatch_not_found")
}

func TestTeamDispatchRejectsStaleEpochRevisionAndIllegalTransition(t *testing.T) {
	f := newTeamDispatchFixture(t)
	ctx := context.Background()
	record, err := f.s.Enqueue(ctx, f.owner, f.request)
	require.NoError(t, err)
	_, err = f.s.Transition(ctx, f.owner, TeamDispatchTransition{RecordID: record.ID, RunID: f.run.ID, TaskID: f.task.ID, SessionID: f.run.SessionID, WorkspaceEpoch: "old-epoch", RunVersion: f.run.Version, WorkerEpoch: f.run.WorkerEpoch, TaskRevision: f.task.Version, ExpectedRevision: 1, State: TeamDispatchLeased})
	requireTeamDispatchError(t, err, "team_dispatch_not_found")
	_, err = f.s.Transition(ctx, f.owner, TeamDispatchTransition{RecordID: record.ID, RunID: f.run.ID, TaskID: f.task.ID, SessionID: f.run.SessionID, WorkspaceEpoch: f.run.WorkspaceEpoch, RunVersion: f.run.Version, WorkerEpoch: f.run.WorkerEpoch, TaskRevision: f.task.Version, ExpectedRevision: 1, State: TeamDispatchSucceeded, Result: []byte(`{"ok":true}`)})
	requireTeamDispatchError(t, err, "team_dispatch_state_conflict")
	_, err = f.s.Transition(ctx, f.owner, TeamDispatchTransition{RecordID: record.ID, RunID: f.run.ID, TaskID: f.task.ID, SessionID: f.run.SessionID, WorkspaceEpoch: f.run.WorkspaceEpoch, RunVersion: f.run.Version, WorkerEpoch: f.run.WorkerEpoch, TaskRevision: f.task.Version, ExpectedRevision: 1, State: TeamDispatchLeased})
	require.NoError(t, err)
	_, err = f.s.Transition(ctx, f.owner, TeamDispatchTransition{RecordID: record.ID, RunID: f.run.ID, TaskID: f.task.ID, SessionID: f.run.SessionID, WorkspaceEpoch: f.run.WorkspaceEpoch, RunVersion: f.run.Version, WorkerEpoch: f.run.WorkerEpoch + 1, TaskRevision: f.task.Version, ExpectedRevision: 2, State: TeamDispatchSent})
	requireTeamDispatchError(t, err, "team_dispatch_not_found")
}

func TestTeamDispatchPersistsAcrossDatabaseReopen(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "team-dispatch.db")
	open := func() (*gorm.DB, *sqlDBCloser) {
		db, err := gorm.Open(sqlite.Open(dbPath), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
		require.NoError(t, err)
		sqlDB, err := db.DB()
		require.NoError(t, err)
		sqlDB.SetMaxOpenConns(1)
		return db, &sqlDBCloser{close: sqlDB.Close}
	}
	migrations := []any{&model.TeamRun{}, &model.TeamTask{}}
	migrations = append(migrations, model.TeamDispatchModels()...)
	db, closer := open()
	require.NoError(t, db.AutoMigrate(migrations...))
	assert.True(t, db.Migrator().HasTable(&model.TeamDispatchRecord{}))
	assert.True(t, db.Migrator().HasTable(&model.TeamDispatchEvent{}))
	owner := TeamOwner{UserID: 8, AnswerUserID: "answer-reopen"}
	run := model.TeamRun{ID: "run-reopen", OwnerKey: teamScopeKey(owner.UserID, owner.AnswerUserID), UserID: owner.UserID, AnswerUserID: owner.AnswerUserID, SessionID: "session-reopen", WorkspaceEpoch: "epoch-reopen", Version: 1, WorkerEpoch: 1, State: "running"}
	task := model.TeamTask{ID: "task-reopen", RunID: run.ID, PlanVersion: 1, Version: 1, WorkerEpoch: 1, State: "ready"}
	require.NoError(t, db.Create(&run).Error)
	require.NoError(t, db.Create(&task).Error)
	req := TeamDispatchRequest{RunID: run.ID, TaskID: task.ID, SessionID: run.SessionID, DispatchKey: "reopen-key", WorkspaceEpoch: run.WorkspaceEpoch, RunVersion: run.Version, WorkerEpoch: run.WorkerEpoch, TaskRevision: task.Version, Payload: []byte(`{"persisted":true}`)}
	record, err := (TeamDispatchService{DB: db}).Enqueue(context.Background(), owner, req)
	require.NoError(t, err)
	require.NoError(t, closer.Close())

	db2, closer2 := open()
	t.Cleanup(func() { _ = closer2.Close() })
	replay, err := (TeamDispatchService{DB: db2}).Replay(context.Background(), owner, TeamDispatchReplayQuery{RecordID: record.ID, RunID: run.ID, TaskID: task.ID, SessionID: run.SessionID, WorkspaceEpoch: run.WorkspaceEpoch, RunVersion: run.Version, WorkerEpoch: run.WorkerEpoch, TaskRevision: task.Version})
	require.NoError(t, err)
	assert.Equal(t, record.ID, replay.Record.ID)
	assert.Equal(t, TeamDispatchPending, replay.Record.State)
	assert.Len(t, replay.Events, 1)
}

type sqlDBCloser struct{ close func() error }

func (c *sqlDBCloser) Close() error { return c.close() }
