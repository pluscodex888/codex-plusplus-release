package service

import (
	"context"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestTeamGrantRequiresDispatchWhenExecutionGateIsEnabled(t *testing.T) {
	f := newTeamDispatchFixture(t)
	t.Setenv("TEAM_EXECUTION_ENABLED", "true")
	require.NoError(t, f.s.DB.AutoMigrate(&model.TeamGrant{}))
	_, err := (TeamRunService{DB: f.s.DB}).IssueGrantWithDispatch(context.Background(), f.owner, f.run.ID, f.task.ID, f.run.ClientInstanceID, "")
	requireTeamDispatchError(t, err, "team_dispatch_required")
	var count int64
	require.NoError(t, f.s.DB.Model(&model.TeamGrant{}).Count(&count).Error)
	assert.Zero(t, count, "missing dispatch must not create a grant")
}

func TestTeamDispatchAdmissionUsesFrozenServerInputsThroughGrantRenewal(t *testing.T) {
	s, contexts, owner, envelope, receipt := teamRunFixture(t)
	require.NoError(t, s.DB.AutoMigrate(model.TeamDispatchModels()...))
	accepted, _ := startTeamRun(t, s, owner, receipt)
	acceptTeamPlan(t, s, contexts, owner, envelope, receipt, accepted)
	var task model.TeamTask
	require.NoError(t, s.DB.Where("run_id = ? AND task_key = ?", accepted.RunID, "code").First(&task).Error)
	ctx := context.Background()
	for _, payload := range [][]byte{[]byte(`null`), []byte(`{"model":"unselected-model"}`)} {
		_, err := s.EnqueueTaskDispatch(ctx, owner, accepted.RunID, task.ID, "client1", "", payload)
		requireTeamDispatchError(t, err, "team_dispatch_binding_conflict")
	}
	var count int64
	require.NoError(t, s.DB.Model(&model.TeamDispatchRecord{}).Count(&count).Error)
	assert.Zero(t, count)
	row, err := s.EnqueueTaskDispatch(ctx, owner, accepted.RunID, task.ID, "client1", "", nil)
	require.NoError(t, err)
	var payload TeamDispatchEnvelope
	require.NoError(t, common.Unmarshal([]byte(row.RequestJSON), &payload))
	assert.Equal(t, task.Model, payload.Model)
	assert.Equal(t, task.RoleKey, payload.RoleKey)
	assert.Equal(t, task.Version, payload.TaskRevision)
	prepared, err := s.ReadRoleBundle(ctx, owner, accepted.RunID, task.ID)
	require.NoError(t, err)
	assert.Equal(t, prepared.Record.ID, payload.BundleID)
	assert.Equal(t, prepared.Record.Digest, payload.BundleDigest)
	replayed, err := s.EnqueueTaskDispatch(ctx, owner, accepted.RunID, task.ID, "client1", "", []byte(row.RequestJSON))
	require.NoError(t, err)
	assert.Equal(t, row.ID, replayed.ID)
	grant, err := s.IssueGrantWithDispatch(ctx, owner, accepted.RunID, task.ID, "client1", row.ID)
	require.NoError(t, err)
	assert.Equal(t, row.ID, grant.DispatchID)
	assert.Equal(t, payload.BundleDigest, grant.BundleDigest)
	renewed, err := s.RenewGrant(ctx, owner, accepted.RunID, grant.GrantID, grant.Token, "client1")
	require.NoError(t, err)
	assert.Equal(t, row.ID, renewed.DispatchID)
	assert.Equal(t, grant.Token, renewed.Token)
	require.NoError(t, s.DB.Model(&model.TeamGrant{}).Count(&count).Error)
	assert.EqualValues(t, 1, count)
}

func TestTeamDispatchGrantRejectsUnboundPayloadBeforeLeasing(t *testing.T) {
	s, contexts, owner, envelope, receipt := teamRunFixture(t)
	require.NoError(t, s.DB.AutoMigrate(model.TeamDispatchModels()...))
	accepted, _ := startTeamRun(t, s, owner, receipt)
	acceptTeamPlan(t, s, contexts, owner, envelope, receipt, accepted)
	var task model.TeamTask
	require.NoError(t, s.DB.Where("run_id = ? AND task_key = ?", accepted.RunID, "code").First(&task).Error)
	ctx := context.Background()
	run, err := s.Read(ctx, owner, accepted.RunID)
	require.NoError(t, err)
	row, err := (TeamDispatchService{DB: s.DB}).Enqueue(ctx, owner, TeamDispatchRequest{RunID: run.ID, TaskID: task.ID, SessionID: run.SessionID, DispatchKey: "unbound", WorkspaceEpoch: run.WorkspaceEpoch, RunVersion: run.Version, WorkerEpoch: run.WorkerEpoch, TaskRevision: task.Version, Payload: []byte(`{"model":"unselected-model"}`)})
	require.NoError(t, err)
	_, err = s.IssueGrantWithDispatch(ctx, owner, run.ID, task.ID, "client1", row.ID)
	requireTeamDispatchError(t, err, "team_dispatch_binding_conflict")
	require.NoError(t, s.DB.First(row, "id = ?", row.ID).Error)
	assert.Equal(t, TeamDispatchPending, row.State)
	assert.EqualValues(t, 1, row.EventSequence)
	require.NoError(t, s.DB.First(&task, "id = ?", task.ID).Error)
	assert.Equal(t, "ready", task.State)
	var count int64
	require.NoError(t, s.DB.Model(&model.TeamGrant{}).Count(&count).Error)
	assert.Zero(t, count)
}

func TestTeamGrantDispatchAdmissionBindsOwnerEpochRevisionAndIsIdempotent(t *testing.T) {
	f := newTeamDispatchFixture(t)
	t.Setenv("TEAM_EXECUTION_ENABLED", "true")
	ctx := context.Background()
	row, err := f.s.Enqueue(ctx, f.owner, f.request)
	require.NoError(t, err)
	require.NoError(t, f.s.DB.Transaction(func(tx *gorm.DB) error {
		return requireTaskDispatchTx(tx, f.owner, f.run, f.task, row.ID)
	}))
	var leased model.TeamDispatchRecord
	require.NoError(t, f.s.DB.First(&leased, "id = ?", row.ID).Error)
	assert.Equal(t, TeamDispatchLeased, leased.State)
	assert.EqualValues(t, 2, leased.Revision)
	var events []model.TeamDispatchEvent
	require.NoError(t, f.s.DB.Where("dispatch_id = ?", row.ID).Order("id").Find(&events).Error)
	assert.Len(t, events, 2)
	// Retrying the same admission does not append another lease event.
	require.NoError(t, f.s.DB.Transaction(func(tx *gorm.DB) error {
		return requireTaskDispatchTx(tx, f.owner, f.run, f.task, row.ID)
	}))
	require.NoError(t, f.s.DB.Where("dispatch_id = ?", row.ID).Find(&events).Error)
	assert.Len(t, events, 2)
	_, err = (TeamDispatchService{DB: f.s.DB}).Status(ctx, TeamOwner{UserID: 99, AnswerUserID: "other"}, TeamDispatchReplayQuery{RecordID: row.ID, RunID: f.run.ID, TaskID: f.task.ID, SessionID: f.run.SessionID, WorkspaceEpoch: f.run.WorkspaceEpoch, RunVersion: f.run.Version, WorkerEpoch: f.run.WorkerEpoch, TaskRevision: f.task.Version})
	requireTeamDispatchError(t, err, "team_dispatch_not_found")
}
