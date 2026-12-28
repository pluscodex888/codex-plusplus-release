package service

import (
	"context"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTeamDispatchWatchUsesDurableEventCursorAcrossDispatches(t *testing.T) {
	f := newTeamDispatchFixture(t)
	ctx := context.Background()
	first, err := f.s.Enqueue(ctx, f.owner, f.request)
	require.NoError(t, err)
	initial, err := f.s.Watch(ctx, f.owner, TeamDispatchWatchQuery{RunID: f.run.ID, SessionID: f.run.SessionID, WorkspaceEpoch: f.run.WorkspaceEpoch, RunVersion: f.run.Version, WorkerEpoch: f.run.WorkerEpoch})
	require.NoError(t, err)
	require.Len(t, initial.Items, 1)
	require.Len(t, initial.Items[0].Events, 1)
	require.Greater(t, initial.Cursor, int64(0))

	task2 := model.TeamTask{ID: "task-dispatch-2", RunID: f.run.ID, TaskKey: "test", PlanVersion: f.run.Version, Version: 1, WorkerEpoch: f.run.WorkerEpoch, State: "ready", RoleKey: model.TeamRoleRegressionTesting}
	require.NoError(t, f.s.DB.Create(&task2).Error)
	secondReq := f.request
	secondReq.TaskID = task2.ID
	secondReq.DispatchKey = "dispatch-key-2"
	secondReq.TaskRevision = task2.Version
	second, err := f.s.Enqueue(ctx, f.owner, secondReq)
	require.NoError(t, err)
	require.NotEqual(t, first.ID, second.ID)
	next, err := f.s.Watch(ctx, f.owner, TeamDispatchWatchQuery{RunID: f.run.ID, SessionID: f.run.SessionID, WorkspaceEpoch: f.run.WorkspaceEpoch, RunVersion: f.run.Version, WorkerEpoch: f.run.WorkerEpoch, AfterEventID: initial.Cursor})
	require.NoError(t, err)
	require.Len(t, next.Items, 1)
	assert.Equal(t, second.ID, next.Items[0].Record.ID)
	assert.Greater(t, next.Cursor, initial.Cursor)
}

func TestTeamDispatchWatchPagesGlobalEventsWithoutSkippingDispatches(t *testing.T) {
	f := newTeamDispatchFixture(t)
	ctx := context.Background()
	first, err := f.s.Enqueue(ctx, f.owner, f.request)
	require.NoError(t, err)
	_, err = f.s.Transition(ctx, f.owner, TeamDispatchTransition{
		RecordID: first.ID, RunID: f.run.ID, TaskID: f.task.ID, SessionID: f.run.SessionID,
		WorkspaceEpoch: f.run.WorkspaceEpoch, RunVersion: f.run.Version, WorkerEpoch: f.run.WorkerEpoch,
		TaskRevision: f.task.Version, ExpectedRevision: first.Revision, State: TeamDispatchLeased,
	})
	require.NoError(t, err)
	task2 := model.TeamTask{ID: "task-dispatch-page-2", RunID: f.run.ID, TaskKey: "page-2", PlanVersion: f.run.Version, Version: 1, WorkerEpoch: f.run.WorkerEpoch, State: "ready", RoleKey: model.TeamRoleRegressionTesting}
	require.NoError(t, f.s.DB.Create(&task2).Error)
	secondRequest := f.request
	secondRequest.TaskID = task2.ID
	secondRequest.DispatchKey = "dispatch-page-2"
	secondRequest.TaskRevision = task2.Version
	second, err := f.s.Enqueue(ctx, f.owner, secondRequest)
	require.NoError(t, err)

	page1, err := f.s.Watch(ctx, f.owner, TeamDispatchWatchQuery{RunID: f.run.ID, SessionID: f.run.SessionID, WorkspaceEpoch: f.run.WorkspaceEpoch, RunVersion: f.run.Version, WorkerEpoch: f.run.WorkerEpoch, Limit: 1})
	require.NoError(t, err)
	require.Len(t, page1.Items, 1)
	require.Len(t, page1.Items[0].Events, 1)
	assert.Equal(t, first.ID, page1.Items[0].Record.ID)

	page2, err := f.s.Watch(ctx, f.owner, TeamDispatchWatchQuery{RunID: f.run.ID, SessionID: f.run.SessionID, WorkspaceEpoch: f.run.WorkspaceEpoch, RunVersion: f.run.Version, WorkerEpoch: f.run.WorkerEpoch, AfterEventID: page1.Cursor, Limit: 1})
	require.NoError(t, err)
	require.Len(t, page2.Items, 1)
	require.Len(t, page2.Items[0].Events, 1)
	assert.Equal(t, first.ID, page2.Items[0].Record.ID)
	assert.Greater(t, page2.Cursor, page1.Cursor)

	page3, err := f.s.Watch(ctx, f.owner, TeamDispatchWatchQuery{RunID: f.run.ID, SessionID: f.run.SessionID, WorkspaceEpoch: f.run.WorkspaceEpoch, RunVersion: f.run.Version, WorkerEpoch: f.run.WorkerEpoch, AfterEventID: page2.Cursor, Limit: 1})
	require.NoError(t, err)
	require.Len(t, page3.Items, 1)
	require.Len(t, page3.Items[0].Events, 1)
	assert.Equal(t, second.ID, page3.Items[0].Record.ID)
}

func TestTeamDispatchAcknowledgeIsIdempotentAndStrictlyBound(t *testing.T) {
	f := newTeamDispatchFixture(t)
	ctx := context.Background()
	record, err := f.s.Enqueue(ctx, f.owner, f.request)
	require.NoError(t, err)
	watch, err := f.s.Watch(ctx, f.owner, TeamDispatchWatchQuery{RunID: f.run.ID, SessionID: f.run.SessionID, WorkspaceEpoch: f.run.WorkspaceEpoch, RunVersion: f.run.Version, WorkerEpoch: f.run.WorkerEpoch})
	require.NoError(t, err)
	eventID := watch.Items[0].Events[0].ID
	ack := TeamDispatchAckRequest{RecordID: record.ID, RunID: f.run.ID, TaskID: f.task.ID, SessionID: f.run.SessionID, WorkspaceEpoch: f.run.WorkspaceEpoch, RunVersion: f.run.Version, WorkerEpoch: f.run.WorkerEpoch, TaskRevision: f.task.Version, AckID: "ack-1", ObservedEventID: eventID}
	first, err := f.s.Acknowledge(ctx, f.owner, ack)
	require.NoError(t, err)
	second, err := f.s.Acknowledge(ctx, f.owner, ack)
	require.NoError(t, err)
	assert.Equal(t, first.ID, second.ID)
	var events []model.TeamDispatchEvent
	require.NoError(t, f.s.DB.Where("dispatch_id = ? AND state = ?", record.ID, "acknowledged").Find(&events).Error)
	assert.Len(t, events, 1)
	assert.Equal(t, TeamDispatchPending, second.State, "an inbox receipt is not execution authority")

	missingObserved := ack
	missingObserved.AckID = "missing-observed"
	missingObserved.ObservedEventID = 0
	_, err = f.s.Acknowledge(ctx, f.owner, missingObserved)
	requireTeamDispatchError(t, err, "team_dispatch_invalid")

	// Reusing an ACK identity for a different event is not the same receipt.
	changedObserved := ack
	changedObserved.ObservedEventID = events[0].ID
	_, err = f.s.Acknowledge(ctx, f.owner, changedObserved)
	requireTeamDispatchError(t, err, "team_dispatch_idempotency_conflict")
	require.NoError(t, f.s.DB.Where("dispatch_id = ? AND state = ?", record.ID, "acknowledged").Find(&events).Error)
	assert.Len(t, events, 1, "invalid ACKs must not append or rewrite history")

	wrong := ack
	wrong.SessionID = "other-session"
	_, err = f.s.Acknowledge(ctx, f.owner, wrong)
	requireTeamDispatchError(t, err, "team_dispatch_not_found")
	_, err = f.s.Status(ctx, TeamOwner{UserID: 99, AnswerUserID: "other"}, TeamDispatchReplayQuery{RecordID: record.ID, RunID: f.run.ID, TaskID: f.task.ID, SessionID: f.run.SessionID, WorkspaceEpoch: f.run.WorkspaceEpoch, RunVersion: f.run.Version, WorkerEpoch: f.run.WorkerEpoch, TaskRevision: f.task.Version})
	requireTeamDispatchError(t, err, "team_dispatch_not_found")
}
