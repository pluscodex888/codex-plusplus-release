package service

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func waitFixture(t *testing.T) (TeamWaitService, TeamOwner, model.TeamRun) {
	t.Helper()
	db := visualGatewayTestDB(t, ":memory:")
	require.NoError(t, db.AutoMigrate(&model.TeamRun{}, &model.TeamDispatchRecord{}, &model.TeamDispatchEvent{}, &model.TeamGoalPatrolReport{}, &model.TeamWaitRecord{}, &model.TeamWaitScanCursor{}, &model.TeamTaskReadyFact{}, &model.TeamTask{}))
	now := time.Unix(1800000000, 0)
	owner := TeamOwner{UserID: 17, AnswerUserID: "wait-owner"}
	run := model.TeamRun{ID: "wait-run-000", OwnerKey: teamScopeKey(owner.UserID, owner.AnswerUserID), UserID: owner.UserID, AnswerUserID: owner.AnswerUserID, ProjectID: "wait-project", SessionID: "wait-session", WorkspaceEpoch: "wait-workspace", Version: 1, WorkerEpoch: 1, State: "running", CreatedAt: now.Unix() - 7200, UpdatedAt: now.Unix()}
	require.NoError(t, db.Create(&run).Error)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	return TeamWaitService{DB: db, Now: func() time.Time { return now }}, owner, run
}
func waitTerminal(t *testing.T, s TeamWaitService, run model.TeamRun, id string, created int64) (model.TeamDispatchRecord, model.TeamDispatchEvent) {
	t.Helper()
	dispatch := model.TeamDispatchRecord{ID: id, OwnerKey: run.OwnerKey, UserID: run.UserID, AnswerUserID: run.AnswerUserID, RunID: run.ID, SessionID: run.SessionID, WorkspaceEpoch: run.WorkspaceEpoch, RunVersion: run.Version, WorkerEpoch: run.WorkerEpoch, TaskID: "task-" + id, TaskRevision: 1, DispatchKey: id, State: TeamDispatchSucceeded, CreatedAt: created - 60, UpdatedAt: created, Revision: 3, EventSequence: 1}
	require.NoError(t, s.DB.Create(&dispatch).Error)
	event := model.TeamDispatchEvent{DispatchID: id, Sequence: 1, State: TeamDispatchSucceeded, CreatedAt: created, Payload: model.TeamDocument(`{}`)}
	require.NoError(t, s.DB.Create(&event).Error)
	return dispatch, event
}
func TestTeamWaitTerminalACKUsesOriginalEventAndDoesNotReplay(t *testing.T) {
	s, owner, run := waitFixture(t)
	original, event := waitTerminal(t, s, run, "dispatch-one", s.now().Unix()-31)
	result, err := s.Scan(t.Context(), 100)
	require.NoError(t, err)
	assert.Equal(t, 1, result.Events)
	snapshot, err := s.List(t.Context(), owner, run.ID)
	require.NoError(t, err)
	var terminal model.TeamWaitRecord
	require.NoError(t, s.DB.Where("kind = ?", "dispatch_completion_ack").First(&terminal).Error)
	assert.Equal(t, "overdue", terminal.State)
	assert.Equal(t, event.CreatedAt+30, terminal.DeadlineAt)
	assert.Equal(t, event.CreatedAt, terminal.StartedAt)
	assert.Equal(t, "none", snapshot.Items[0].Authorization)
	now := s.now().Add(16 * time.Second)
	s.Now = func() time.Time { return now }
	_, err = s.Scan(t.Context(), 100)
	require.NoError(t, err)
	var again model.TeamWaitRecord
	require.NoError(t, s.DB.First(&again, "id = ?", terminal.ID).Error)
	assert.Equal(t, terminal.StartedAt, again.StartedAt)
	assert.Equal(t, terminal.DeadlineAt, again.DeadlineAt)
	// A real inbox receipt refers to the original event; it never grants work.
	_, err = (TeamDispatchService{DB: s.DB}).Acknowledge(t.Context(), owner, TeamDispatchAckRequest{RecordID: original.ID, RunID: run.ID, TaskID: original.TaskID, SessionID: run.SessionID, WorkspaceEpoch: run.WorkspaceEpoch, RunVersion: run.Version, WorkerEpoch: run.WorkerEpoch, TaskRevision: 1, AckID: "original-receipt", ObservedEventID: event.ID})
	require.NoError(t, err)
	now = now.Add(16 * time.Second)
	_, err = s.Scan(t.Context(), 100)
	require.NoError(t, err)
	require.NoError(t, s.DB.First(&again, "id = ?", terminal.ID).Error)
	assert.Equal(t, "resolved", again.State)
	assert.Equal(t, "completion_ack_observed", again.ReasonCode)
	var current model.TeamRun
	require.NoError(t, s.DB.First(&current, "id = ?", run.ID).Error)
	assert.Equal(t, run, current)
	var dispatch model.TeamDispatchRecord
	require.NoError(t, s.DB.First(&dispatch, "id = ?", original.ID).Error)
	assert.Equal(t, original.State, dispatch.State)
	assert.Equal(t, original.Revision, dispatch.Revision)
	assert.False(t, s.DB.Migrator().HasTable(&model.TeamModelStep{}))
	assert.False(t, s.DB.Migrator().HasTable(&model.TeamToolOperation{}))
}
func TestTeamWaitFairCursorResumesAcrossServiceInstances(t *testing.T) {
	s, owner, run := waitFixture(t)
	for i := 0; i < 5; i++ {
		r := run
		r.ID = fmt.Sprintf("wait-run-%03d", i)
		if i > 0 {
			require.NoError(t, s.DB.Create(&r).Error)
		}
		waitTerminal(t, s, r, fmt.Sprintf("dispatch-%d", i), s.now().Unix()-40)
	}
	var after int64
	for i := 0; i < 3; i++ {
		fresh := TeamWaitService{DB: s.DB, Now: s.Now}
		result, err := fresh.Scan(t.Context(), 2)
		require.NoError(t, err)
		assert.LessOrEqual(t, result.Events, 2)
		assert.LessOrEqual(t, result.Runs, 2)
		assert.Greater(t, result.AfterEventID, after)
		after = result.AfterEventID
	}
	var cursor model.TeamWaitScanCursor
	require.NoError(t, s.DB.First(&cursor, "id = ?", teamWaitCursorID).Error)
	assert.Empty(t, cursor.AfterRunID)
	assert.Equal(t, after, cursor.AfterEventID)
	var count int64
	require.NoError(t, s.DB.Model(&model.TeamWaitRecord{}).Where("kind = ?", "dispatch_completion_ack").Count(&count).Error)
	assert.Equal(t, int64(5), count)
	for i := 0; i < 5; i++ {
		snapshot, err := s.List(t.Context(), owner, fmt.Sprintf("wait-run-%03d", i))
		require.NoError(t, err)
		require.Len(t, snapshot.Items, 3)
	}
}
func TestTeamWaitHourlyChecksAreIndependentPendingAndReusePatrol(t *testing.T) {
	s, owner, run := waitFixture(t)
	report := model.TeamGoalPatrolReport{ID: "existing-patrol", OwnerKey: run.OwnerKey, ProjectID: run.ProjectID, RunID: run.ID, PatrolWindowKey: "existing-window", ExpertAdmittedAt: s.now().Unix() - 10, ExpertState: "pending", CreatedAt: s.now().Unix() - 20}
	require.NoError(t, s.DB.Create(&report).Error)
	_, err := s.Scan(t.Context(), 100)
	require.NoError(t, err)
	snapshot, err := s.List(t.Context(), owner, run.ID)
	require.NoError(t, err)
	require.Len(t, snapshot.Items, 1)
	assert.Equal(t, "assistant_hourly_check", snapshot.Items[0].Kind)
	assert.Equal(t, "overdue", snapshot.Items[0].State)
	originalDeadline := snapshot.Items[0].DeadlineAt
	now := s.now().Add(3600 * time.Second)
	s.Now = func() time.Time { return now }
	_, err = s.Scan(t.Context(), 100)
	require.NoError(t, err)
	snapshot, err = s.List(t.Context(), owner, run.ID)
	require.NoError(t, err)
	require.Len(t, snapshot.Items, 2)
	for _, item := range snapshot.Items {
		if item.Kind == "assistant_hourly_check" {
			assert.Equal(t, originalDeadline, item.DeadlineAt)
		} else {
			assert.Equal(t, "existing-patrol", item.PatrolReportID)
			assert.Equal(t, "existing_expert_patrol_unresolved", item.ReasonCode)
			assert.Equal(t, "reconcile_original_patrol_identity", item.NextAction)
		}
	}
	var stored model.TeamGoalPatrolReport
	require.NoError(t, s.DB.First(&stored, "id = ?", report.ID).Error)
	assert.Equal(t, report, stored)
	var count int64
	require.NoError(t, s.DB.Model(&model.TeamGoalPatrolReport{}).Count(&count).Error)
	assert.Equal(t, int64(1), count)
}
func TestTeamWaitHourlyRootBoundaryAndNoProgressShortcut(t *testing.T) {
	s, _, run := waitFixture(t)
	now := s.now()
	require.NoError(t, s.DB.Model(&run).Update("created_at", now.Unix()-3599).Error)
	for i, state := range []string{"paused", "canceled", "completed"} {
		r := run
		r.ID = fmt.Sprintf("excluded-%d", i)
		r.State = state
		r.CreatedAt = now.Unix() - 7200
		require.NoError(t, s.DB.Create(&r).Error)
	}
	side := run
	side.ID = "side-run"
	side.ParentRunID = run.ID
	side.CreatedAt = now.Unix() - 7200
	require.NoError(t, s.DB.Create(&side).Error)
	_, err := s.Scan(t.Context(), 100)
	require.NoError(t, err)
	var count int64
	require.NoError(t, s.DB.Model(&model.TeamWaitRecord{}).Count(&count).Error)
	assert.Zero(t, count)
	now = now.Add(time.Second)
	s.Now = func() time.Time { return now }
	_, err = s.Scan(t.Context(), 100)
	require.NoError(t, err)
	require.NoError(t, s.DB.Model(&model.TeamWaitRecord{}).Count(&count).Error)
	assert.Equal(t, int64(2), count)
	// New report/heartbeat timestamps never extend either fixed due time.
	var before []model.TeamWaitRecord
	require.NoError(t, s.DB.Order("id").Find(&before).Error)
	require.NoError(t, s.DB.Model(&run).Update("updated_at", now.Unix()+999).Error)
	now = now.Add(time.Hour)
	_, err = s.Scan(t.Context(), 100)
	require.NoError(t, err)
	var after []model.TeamWaitRecord
	require.NoError(t, s.DB.Order("id").Find(&after).Error)
	require.Len(t, after, 2)
	for i := range before {
		assert.Equal(t, before[i].StartedAt, after[i].StartedAt)
		assert.Equal(t, before[i].DeadlineAt, after[i].DeadlineAt)
		assert.Equal(t, "overdue", after[i].State)
	}
}
func TestTeamWaitReadOnlyScopeAndTruncation(t *testing.T) {
	s, owner, run := waitFixture(t)
	empty, err := s.List(t.Context(), owner, run.ID)
	require.NoError(t, err)
	assert.Zero(t, empty.ObservedAt)
	assert.Positive(t, empty.AsOf)
	var cursors int64
	require.NoError(t, s.DB.Model(&model.TeamWaitScanCursor{}).Count(&cursors).Error)
	assert.Zero(t, cursors)
	for i := 0; i < 101; i++ {
		row := teamWaitBase(run, "synthetic-observation", fmt.Sprint(i), s.now().Unix())
		require.NoError(t, s.DB.Create(&row).Error)
	}
	var writes int
	require.NoError(t, s.DB.Callback().Update().Before("gorm:update").Register("wait-no-write", func(*gorm.DB) { writes++ }))
	t.Cleanup(func() { require.NoError(t, s.DB.Callback().Update().Remove("wait-no-write")) })
	snapshot, err := s.List(t.Context(), owner, run.ID)
	require.NoError(t, err)
	assert.Len(t, snapshot.Items, 100)
	assert.True(t, snapshot.Truncated)
	assert.Zero(t, writes)
	_, err = s.List(t.Context(), TeamOwner{UserID: owner.UserID + 1, AnswerUserID: owner.AnswerUserID}, run.ID)
	requireTeamContextError(t, err, "team_run_not_found")
	_, err = s.List(t.Context(), TeamOwner{UserID: owner.UserID, AnswerUserID: "other-answer"}, run.ID)
	requireTeamContextError(t, err, "team_run_not_found")
}
func TestTeamWaitLeaseAndCancellationRemainBounded(t *testing.T) {
	s, _, run := waitFixture(t)
	waitTerminal(t, s, run, "leased-dispatch", s.now().Unix()-40)
	cursor := model.TeamWaitScanCursor{ID: teamWaitCursorID, LeaseOwner: "another-instance", LeaseUntil: s.now().Unix() + 10}
	require.NoError(t, s.DB.Create(&cursor).Error)
	result, err := s.Scan(t.Context(), 100)
	require.NoError(t, err)
	assert.True(t, result.Busy)
	assert.Zero(t, result.Events)
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = s.Scan(canceled, 100)
	require.ErrorIs(t, err, context.Canceled)
	require.NoError(t, s.DB.Model(&cursor).Update("lease_until", s.now().Unix()-1).Error)
	result, err = s.Scan(t.Context(), 100)
	require.NoError(t, err)
	assert.False(t, result.Busy)
	assert.Equal(t, 1, result.Events)
}
func TestTeamWaitMissingSourceDoesNotPoisonHighWater(t *testing.T) {
	s, _, run := waitFixture(t)
	orphan := model.TeamDispatchEvent{DispatchID: "missing-dispatch", Sequence: 1, State: TeamDispatchSucceeded, CreatedAt: s.now().Unix() - 60}
	require.NoError(t, s.DB.Create(&orphan).Error)
	_, valid := waitTerminal(t, s, run, "valid-after-orphan", s.now().Unix()-40)
	result, err := s.Scan(t.Context(), 100)
	require.NoError(t, err)
	assert.Equal(t, []int64{orphan.ID}, result.DeferredEventIDs)
	assert.Equal(t, valid.ID, result.AfterEventID)
	var gap model.TeamWaitRecord
	require.NoError(t, s.DB.Where("kind = ? AND source_event_id = ?", "source_gap", orphan.ID).First(&gap).Error)
	assert.Empty(t, gap.OwnerKey)
	assert.Empty(t, gap.RunID)
	assert.Equal(t, "unknown", gap.State)
	var count int64
	require.NoError(t, s.DB.Model(&model.TeamWaitRecord{}).Where("kind = ?", "dispatch_completion_ack").Count(&count).Error)
	assert.Equal(t, int64(1), count)
}
func TestTeamWaitAcknowledgementRequiresOriginalEvent(t *testing.T) {
	s, _, run := waitFixture(t)
	dispatch, event := waitTerminal(t, s, run, "ack-target", s.now().Unix()-40)
	raw, err := common.Marshal(map[string]any{"observed_event_id": event.ID - 1})
	require.NoError(t, err)
	require.NoError(t, s.DB.Create(&model.TeamDispatchEvent{DispatchID: dispatch.ID, Sequence: 2, State: "acknowledged", Payload: model.TeamDocument(raw), CreatedAt: s.now().Unix()}).Error)
	_, err = s.Scan(t.Context(), 100)
	require.NoError(t, err)
	var row model.TeamWaitRecord
	require.NoError(t, s.DB.Where("kind = ?", "dispatch_completion_ack").First(&row).Error)
	assert.Equal(t, "overdue", row.State)
}

func TestTeamWaitDueQueueFairnessAndHistoricalScope(t *testing.T) {
	s, owner, run := waitFixture(t)
	for i := 0; i < 5; i++ {
		waitTerminal(t, s, run, fmt.Sprintf("same-due-%d", i), s.now().Unix()-40)
	}
	_, err := s.Scan(t.Context(), 100)
	require.NoError(t, err)
	require.NoError(t, s.DB.Model(&model.TeamWaitRecord{}).Where("kind = ?", "dispatch_completion_ack").Update("next_check_at", s.now().Unix()).Error)
	for i := 0; i < 3; i++ {
		result, err := s.Scan(t.Context(), 2)
		require.NoError(t, err)
		assert.Equal(t, min(2, 5-i*2), result.Rechecked)
	}
	var count int64
	require.NoError(t, s.DB.Model(&model.TeamWaitRecord{}).Where("kind = ? AND next_check_at <= ?", "dispatch_completion_ack", s.now().Unix()).Count(&count).Error)
	assert.Zero(t, count)
	require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", run.ID).Updates(map[string]any{"version": 2, "worker_epoch": 2, "workspace_epoch": "new-workspace"}).Error)
	snapshot, err := s.List(t.Context(), owner, run.ID)
	require.NoError(t, err)
	for _, item := range snapshot.Items {
		assert.False(t, item.CurrentScope)
		assert.Equal(t, int64(1), item.RunVersion)
		assert.Equal(t, "wait-workspace", item.WorkspaceEpoch)
		assert.NotEqual(t, "resolved", item.State)
	}
}

func TestTeamWaitHourlyLatePatrolAttachesWithoutExtendingDeadline(t *testing.T) {
	s, _, run := waitFixture(t)
	_, err := s.Scan(t.Context(), 100)
	require.NoError(t, err)
	var original model.TeamWaitRecord
	require.NoError(t, s.DB.Where("kind = ?", "expert_hourly_check").First(&original).Error)
	assert.Empty(t, original.PatrolReportID)
	old := model.TeamGoalPatrolReport{ID: "z-older-reservation", OwnerKey: run.OwnerKey, ProjectID: run.ProjectID, RunID: run.ID, PatrolWindowKey: "older-window", ExpertState: "pending", CreatedAt: s.now().Unix() - 10}
	require.NoError(t, s.DB.Create(&old).Error)
	report := old
	report.ID = "a-current-reservation"
	report.PatrolWindowKey = "current-window"
	report.CreatedAt = s.now().Unix()
	require.NoError(t, s.DB.Create(&report).Error)
	_, err = s.Scan(t.Context(), 100)
	require.NoError(t, err)
	var linked model.TeamWaitRecord
	require.NoError(t, s.DB.First(&linked, "id = ?", original.ID).Error)
	assert.Equal(t, report.ID, linked.PatrolReportID)
	assert.Equal(t, "team-goal-patrol:"+report.ID, linked.EvidenceRef)
	assert.Equal(t, original.StartedAt, linked.StartedAt)
	assert.Equal(t, original.DeadlineAt, linked.DeadlineAt)
	assert.NotEqual(t, "resolved", linked.State)
	// Actual existing admission resolves only this wait, never the audit itself.
	require.NoError(t, s.DB.Model(&report).Update("expert_admitted_at", s.now().Unix()).Error)
	_, err = s.Scan(t.Context(), 100)
	require.NoError(t, err)
	require.NoError(t, s.DB.First(&linked, "id = ?", original.ID).Error)
	assert.Equal(t, "resolved", linked.State)
	assert.Equal(t, "original_patrol_admission_observed", linked.ReasonCode)
	assert.Equal(t, "read_original_patrol_result", linked.NextAction)
	assert.Equal(t, original.DeadlineAt, linked.DeadlineAt)
	require.NoError(t, s.DB.First(&report, "id = ?", report.ID).Error)
	assert.Equal(t, "pending", report.ExpertState)
	assert.Empty(t, report.ExpertResultDigest)
}

func TestTeamWaitScanFailureRetainsCheckpointWithoutCompletion(t *testing.T) {
	s, _, run := waitFixture(t)
	_, event := waitTerminal(t, s, run, "partial-checkpoint", s.now().Unix()-40)
	require.NoError(t, s.DB.Migrator().DropTable(&model.TeamGoalPatrolReport{}))
	result, err := s.Scan(t.Context(), 100)
	require.Error(t, err)
	assert.Equal(t, 1, result.Events)
	var cursor model.TeamWaitScanCursor
	require.NoError(t, s.DB.First(&cursor, "id = ?", teamWaitCursorID).Error)
	assert.Equal(t, event.ID, cursor.AfterEventID)
	assert.Zero(t, cursor.LastCompletedAt, "a durable partial checkpoint is not a successful full scan")
	assert.Empty(t, cursor.LeaseOwner)
	require.NoError(t, s.DB.AutoMigrate(&model.TeamGoalPatrolReport{}))
	result, err = s.Scan(t.Context(), 100)
	require.NoError(t, err)
	assert.Zero(t, result.Events, "recovery must retain the completed ingestion checkpoint")
	require.NoError(t, s.DB.First(&cursor, "id = ?", teamWaitCursorID).Error)
	assert.Equal(t, s.now().Unix(), cursor.LastCompletedAt)
}
