package service

import (
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func dispatchGrantRecoveryBinding(t *testing.T, s TeamRunService, owner TeamOwner, task model.TeamTask, admission *model.TeamDispatchRecord) dto.TeamGrantRecoveryBinding {
	t.Helper()
	prepared, err := s.ReadRoleBundle(t.Context(), owner, task.RunID, task.ID)
	require.NoError(t, err)
	return dto.TeamGrantRecoveryBinding{SessionID: admission.SessionID, WorkspaceEpoch: admission.WorkspaceEpoch, RunVersion: admission.RunVersion, WorkerEpoch: admission.WorkerEpoch, TaskRevision: admission.TaskRevision, BundleDigest: prepared.Bundle.Digest}
}

func dispatchGrantRecoveryState(t *testing.T, s TeamRunService, runID string) map[string][]map[string]interface{} {
	t.Helper()
	state := make(map[string][]map[string]interface{})
	for _, table := range []string{"team_runs", "team_tasks", "team_grants", "team_dispatch_records", "team_dispatch_events", "team_run_events", "team_model_steps", "team_tool_operations", "team_role_bundle_records"} {
		column := "run_id"
		if table == "team_runs" {
			column = "id"
		}
		var rows []map[string]interface{}
		query := s.DB.Table(table).Where(column+" = ?", runID)
		if table == "team_dispatch_events" {
			query = s.DB.Table(table).Where("dispatch_id IN (?)", s.DB.Model(&model.TeamDispatchRecord{}).Select("id").Where("run_id = ?", runID))
		}
		require.NoError(t, query.Order("id").Find(&rows).Error, table)
		state[table] = rows
	}
	return state
}

func TestTeamDispatchGrantExpiredRecoveryRequiresExplicitRenewal(t *testing.T) {
	s, owner, task, admission, token := newDispatchGrantReplayFixture(t)
	binding := dispatchGrantRecoveryBinding(t, s, owner, task, admission)
	grant, err := s.IssueGrantWithDispatchToken(t.Context(), owner, task.RunID, task.ID, "client1", admission.ID, token)
	require.NoError(t, err)
	_, err = s.ReserveModelStep(t.Context(), owner, grant.GrantID, token, "client1", "before-offline", []byte(`{"model":"gemini-3.1-pro","reasoning":{"effort":"high"},"input":"before offline"}`), 125)
	require.NoError(t, err)
	operation, err := s.AdmitToolOperation(t.Context(), owner, grant.GrantID, token, "client1", "unknown-tool", "exec", []byte(`{"cmd":"fixture only"}`))
	require.NoError(t, err)
	expiredAt := time.Now().Unix() - 180
	require.NoError(t, s.DB.Model(&model.TeamGrant{}).Where("id = ?", grant.GrantID).Update("expires_at", expiredAt).Error)
	before := dispatchGrantRecoveryState(t, s, task.RunID)
	// Preserve the original failure: retrying the first grant request cannot
	// recover its ID after the lease expires, and may not silently renew it.
	_, err = s.ReplayDispatchGrant(t.Context(), owner, task.RunID, task.ID, "client1", "", token)
	requireTeamDispatchError(t, err, "team_grant_denied")
	t.Log("original lost-response replay remains denied after expiry; explicit observation follows")

	restarted := TeamRunService{DB: s.DB.Session(&gorm.Session{NewDB: true})}
	for _, gate := range []string{"true", "false"} {
		t.Setenv("TEAM_EXECUTION_ENABLED", gate)
		for _, dispatchID := range []string{"", admission.ID} {
			descriptor, err := restarted.RecoverDispatchGrant(t.Context(), owner, task.RunID, task.ID, "client1", dispatchID, token, binding)
			require.NoError(t, err)
			assert.Equal(t, "team-grant-recovery/v1", descriptor.Schema)
			assert.Equal(t, grant.GrantID, descriptor.GrantID)
			assert.Equal(t, admission.ID, descriptor.DispatchID)
			assert.Equal(t, binding, descriptor.TeamGrantRecoveryBinding)
			assert.Equal(t, expiredAt, descriptor.ExpiresAt)
			assert.False(t, descriptor.ExecutionAuthorized)
			assert.True(t, descriptor.RenewalRequired)
			body, err := common.Marshal(descriptor)
			require.NoError(t, err)
			assert.NotContains(t, string(body), token)
			assert.NotContains(t, string(body), "allowed_tools")
			assert.NotContains(t, string(body), "quiesced")
			assert.Equal(t, before, dispatchGrantRecoveryState(t, s, task.RunID), "observation must perform no persistent writes")
		}
	}
	_, err = restarted.AdmitToolOperation(t.Context(), owner, grant.GrantID, token, "client1", "must-not-execute", "exec", []byte(`{"cmd":"not authorized"}`))
	requireTeamDispatchError(t, err, "team_grant_denied")
	assert.Equal(t, before, dispatchGrantRecoveryState(t, s, task.RunID))

	descriptor, err := restarted.RecoverDispatchGrant(t.Context(), owner, task.RunID, task.ID, "client1", "", token, binding)
	require.NoError(t, err)
	renewed, err := restarted.RenewGrant(t.Context(), owner, task.RunID, descriptor.GrantID, token, "client1")
	require.NoError(t, err)
	assert.Equal(t, grant.GrantID, renewed.GrantID)
	assert.Equal(t, admission.ID, renewed.DispatchID)
	assert.Greater(t, renewed.ExpiresAt, expiredAt)
	after := dispatchGrantRecoveryState(t, s, task.RunID)
	before["team_grants"][0]["expires_at"] = after["team_grants"][0]["expires_at"]
	assert.Equal(t, before, after, "explicit renewal only extends the original lease")
	var storedOperation model.TeamToolOperation
	require.NoError(t, s.DB.First(&storedOperation, "id = ?", operation.ID).Error)
	assert.Equal(t, operation.State, storedOperation.State, "lease expiry is not tool completion or quiescence")
}

func TestTeamDispatchGrantRecoveryRejectsChangedJournalOrAuthority(t *testing.T) {
	for _, name := range []string{"owner", "client", "token", "task", "dispatch", "session", "workspace", "run_version", "worker_epoch", "revision", "digest", "revoked", "canceled", "current_epoch", "frozen_bundle"} {
		t.Run(name, func(t *testing.T) {
			s, owner, task, admission, token := newDispatchGrantReplayFixture(t)
			binding := dispatchGrantRecoveryBinding(t, s, owner, task, admission)
			grant, err := s.IssueGrantWithDispatchToken(t.Context(), owner, task.RunID, task.ID, "client1", admission.ID, token)
			require.NoError(t, err)
			require.NoError(t, s.DB.Model(&model.TeamGrant{}).Where("id = ?", grant.GrantID).Update("expires_at", time.Now().Unix()-180).Error)
			client, taskID, dispatchID := "client1", task.ID, admission.ID
			code := "team_grant_idempotency_conflict"
			switch name {
			case "owner":
				owner.UserID++
				code = "team_run_not_found"
			case "client":
				client = "other-client"
				code = "team_grant_denied"
			case "token":
				token = strings.Repeat("b2", 32)
			case "task":
				var sibling model.TeamTask
				require.NoError(t, s.DB.Where("run_id = ? AND task_key = ?", task.RunID, "test").First(&sibling).Error)
				taskID = sibling.ID
			case "dispatch":
				dispatchID = "other-dispatch"
			case "session":
				binding.SessionID = "other-session"
			case "workspace":
				binding.WorkspaceEpoch = "other-workspace"
			case "run_version":
				binding.RunVersion++
			case "worker_epoch":
				binding.WorkerEpoch++
			case "revision":
				binding.TaskRevision++
			case "digest":
				binding.BundleDigest = strings.Repeat("f", 64)
			case "revoked":
				require.NoError(t, s.DB.Model(&model.TeamGrant{}).Where("id = ?", grant.GrantID).Update("state", "revoked").Error)
				code = "team_grant_denied"
			case "canceled":
				require.NoError(t, s.Cancel(t.Context(), owner, task.RunID))
				code = "team_grant_denied"
			case "current_epoch":
				require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", task.RunID).Update("worker_epoch", binding.WorkerEpoch+1).Error)
				code = "team_grant_denied"
			case "frozen_bundle":
				require.NoError(t, s.DB.Model(&model.TeamRoleBundleRecord{}).Where("task_id = ?", task.ID).Update("digest", strings.Repeat("f", 64)).Error)
				code = "team_role_bundle_conflict"
			}
			before := dispatchGrantRecoveryState(t, s, task.RunID)
			descriptor, err := s.RecoverDispatchGrant(t.Context(), owner, task.RunID, taskID, client, dispatchID, token, binding)
			requireTeamDispatchError(t, err, code)
			assert.Nil(t, descriptor)
			assert.Equal(t, before, dispatchGrantRecoveryState(t, s, task.RunID))
		})
	}
}

func TestTeamDispatchGrantRecoveryCannotCreateGrant(t *testing.T) {
	s, owner, task, admission, token := newDispatchGrantReplayFixture(t)
	binding := dispatchGrantRecoveryBinding(t, s, owner, task, admission)
	before := dispatchGrantRecoveryState(t, s, task.RunID)
	_, err := s.RecoverDispatchGrant(t.Context(), owner, task.RunID, task.ID, "client1", "", token, binding)
	requireTeamDispatchError(t, err, "team_grant_recovery_unavailable")
	_, err = s.RecoverDispatchGrant(t.Context(), owner, task.RunID, task.ID, "client1", "", token, dto.TeamGrantRecoveryBinding{})
	requireTeamDispatchError(t, err, "team_grant_recovery_invalid")
	assert.Equal(t, before, dispatchGrantRecoveryState(t, s, task.RunID))
}
