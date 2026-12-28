package service

import (
	"context"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A surviving dispatch row is not sufficient authority to append an event.
// Both writers must first resolve the owned run that serializes its stream.
// SQLite verifies this transactional boundary, not concurrent SQL row locks.
func TestTeamDispatchEventWritersRequireOwnedRun(t *testing.T) {
	for _, writer := range []string{"transition", "acknowledge"} {
		for _, removedScope := range []string{"missing_run", "changed_owner"} {
			t.Run(writer+"/"+removedScope, func(t *testing.T) {
				f := newTeamDispatchFixture(t)
				ctx := context.Background()
				row, err := f.s.Enqueue(ctx, f.owner, f.request)
				require.NoError(t, err)
				var originalEvent model.TeamDispatchEvent
				require.NoError(t, f.s.DB.Where("dispatch_id = ?", row.ID).First(&originalEvent).Error)
				if removedScope == "missing_run" {
					require.NoError(t, f.s.DB.Delete(&model.TeamRun{}, "id = ?", f.run.ID).Error)
				} else {
					require.NoError(t, f.s.DB.Model(&model.TeamRun{}).Where("id = ?", f.run.ID).Update("owner_key", teamScopeKey(99, "different-owner")).Error)
				}
				if writer == "transition" {
					_, err = f.s.Transition(ctx, f.owner, TeamDispatchTransition{
						RecordID: row.ID, RunID: f.run.ID, TaskID: f.task.ID, SessionID: f.run.SessionID,
						WorkspaceEpoch: f.run.WorkspaceEpoch, RunVersion: f.run.Version, WorkerEpoch: f.run.WorkerEpoch,
						TaskRevision: f.task.Version, ExpectedRevision: row.Revision, State: TeamDispatchLeased,
					})
				} else {
					_, err = f.s.Acknowledge(ctx, f.owner, TeamDispatchAckRequest{
						RecordID: row.ID, RunID: f.run.ID, TaskID: f.task.ID, SessionID: f.run.SessionID,
						WorkspaceEpoch: f.run.WorkspaceEpoch, RunVersion: f.run.Version, WorkerEpoch: f.run.WorkerEpoch,
						TaskRevision: f.task.Version, AckID: "inbox-receipt", ObservedEventID: originalEvent.ID,
					})
				}
				requireTeamDispatchError(t, err, "team_dispatch_not_found")
				var stored model.TeamDispatchRecord
				require.NoError(t, f.s.DB.Where("id = ?", row.ID).First(&stored).Error)
				assert.Equal(t, row.State, stored.State)
				assert.Equal(t, row.Revision, stored.Revision)
				assert.Equal(t, row.EventSequence, stored.EventSequence)
				var events []model.TeamDispatchEvent
				require.NoError(t, f.s.DB.Where("dispatch_id = ?", row.ID).Find(&events).Error)
				require.Len(t, events, 1)
				assert.Equal(t, originalEvent, events[0])
			})
		}
	}
}

func TestTeamDispatchStatusDoesNotRequireEventHistory(t *testing.T) {
	f := newTeamDispatchFixture(t)
	ctx := context.Background()
	row, err := f.s.Enqueue(ctx, f.owner, f.request)
	require.NoError(t, err)
	query := TeamDispatchReplayQuery{
		RecordID: row.ID, RunID: f.run.ID, TaskID: f.task.ID, SessionID: f.run.SessionID,
		WorkspaceEpoch: f.run.WorkspaceEpoch, RunVersion: f.run.Version, WorkerEpoch: f.run.WorkerEpoch, TaskRevision: f.task.Version,
	}
	// Current status must remain independent of event-history reads. The
	// fixture removes only its own in-memory table to make that boundary fail.
	require.NoError(t, f.s.DB.Migrator().DropTable(&model.TeamDispatchEvent{}))
	status, err := f.s.Status(ctx, f.owner, query)
	require.NoError(t, err)
	assert.Equal(t, row.ID, status.ID)
	assert.Equal(t, row.State, status.State)
	assert.Equal(t, row.RequestDigest, status.RequestDigest)
	_, err = f.s.Replay(ctx, f.owner, query)
	require.Error(t, err)
}

func TestTeamDispatchStaleRunCannotReplayAdmissionOrTransition(t *testing.T) {
	for _, changed := range []struct {
		name  string
		field string
		value any
	}{
		{"session", "session_id", "next-session"},
		{"workspace_epoch", "workspace_epoch", "next-workspace-epoch"},
		{"run_version", "version", int64(99)},
		{"worker_epoch", "worker_epoch", int64(99)},
	} {
		t.Run(changed.name, func(t *testing.T) {
			f := newTeamDispatchFixture(t)
			ctx := context.Background()
			row, err := f.s.Enqueue(ctx, f.owner, f.request)
			require.NoError(t, err)
			require.NoError(t, f.s.DB.Model(&model.TeamRun{}).Where("id = ?", f.run.ID).Update(changed.field, changed.value).Error)
			_, err = f.s.Enqueue(ctx, f.owner, f.request)
			requireTeamDispatchError(t, err, "team_dispatch_binding_conflict")
			_, err = f.s.Transition(ctx, f.owner, TeamDispatchTransition{
				RecordID: row.ID, RunID: f.run.ID, TaskID: f.task.ID, SessionID: f.run.SessionID,
				WorkspaceEpoch: f.run.WorkspaceEpoch, RunVersion: f.run.Version, WorkerEpoch: f.run.WorkerEpoch,
				TaskRevision: f.task.Version, ExpectedRevision: row.Revision, State: TeamDispatchLeased,
			})
			requireTeamDispatchError(t, err, "team_dispatch_binding_conflict")
			query := TeamDispatchReplayQuery{
				RecordID: row.ID, RunID: f.run.ID, TaskID: f.task.ID, SessionID: f.run.SessionID,
				WorkspaceEpoch: f.run.WorkspaceEpoch, RunVersion: f.run.Version, WorkerEpoch: f.run.WorkerEpoch, TaskRevision: f.task.Version,
			}
			status, err := f.s.Status(ctx, f.owner, query)
			require.NoError(t, err, "historical status is still readable")
			assert.Equal(t, row.State, status.State)
			assert.Equal(t, row.Revision, status.Revision)
			replay, err := f.s.Replay(ctx, f.owner, query)
			require.NoError(t, err, "historical evidence is still readable")
			require.Len(t, replay.Events, 1)
			assert.Equal(t, TeamDispatchPending, replay.Events[0].State)
		})
	}
}

func TestTeamDispatchTaskRevisionCannotReplayAdmission(t *testing.T) {
	f := newTeamDispatchFixture(t)
	ctx := context.Background()
	row, err := f.s.Enqueue(ctx, f.owner, f.request)
	require.NoError(t, err)
	require.NoError(t, f.s.DB.Model(&model.TeamTask{}).Where("id = ?", f.task.ID).Update("version", f.task.Version+1).Error)
	_, err = f.s.Enqueue(ctx, f.owner, f.request)
	requireTeamDispatchError(t, err, "team_dispatch_binding_conflict")
	// Execution itself advances task.Version. The original admission revision
	// remains its immutable identity when reporting a current-run transition.
	next, err := f.s.Transition(ctx, f.owner, TeamDispatchTransition{
		RecordID: row.ID, RunID: f.run.ID, TaskID: f.task.ID, SessionID: f.run.SessionID,
		WorkspaceEpoch: f.run.WorkspaceEpoch, RunVersion: f.run.Version, WorkerEpoch: f.run.WorkerEpoch,
		TaskRevision: f.task.Version, ExpectedRevision: row.Revision, State: TeamDispatchLeased,
	})
	require.NoError(t, err)
	assert.Equal(t, TeamDispatchLeased, next.State)
}
