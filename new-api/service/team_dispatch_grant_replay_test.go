package service

import (
	"context"
	"github.com/QuantumNous/new-api/dto"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type dispatchGrantReplayOptions struct {
	Context  func(*dto.TeamContextEnvelope)
	Deadline int64
}

func newDispatchGrantReplayFixture(t *testing.T, options ...dispatchGrantReplayOptions) (TeamRunService, TeamOwner, model.TeamTask, *model.TeamDispatchRecord, string) {
	t.Helper()
	t.Setenv("TEAM_EXECUTION_ENABLED", "true")
	var configure []func(*dto.TeamContextEnvelope)
	var deadline []int64
	if len(options) > 0 {
		if options[0].Context != nil {
			configure = append(configure, options[0].Context)
		}
		deadline = append(deadline, options[0].Deadline)
	}
	s, contexts, owner, envelope, receipt := teamRunFixture(t, configure...)
	require.NoError(t, s.DB.AutoMigrate(model.TeamDispatchModels()...))
	accepted, _ := startTeamRun(t, s, owner, receipt)
	acceptTeamPlan(t, s, contexts, owner, envelope, receipt, accepted, deadline...)
	var task model.TeamTask
	require.NoError(t, s.DB.Where("run_id = ? AND task_key = ?", accepted.RunID, "code").First(&task).Error)
	admission, err := s.EnqueueTaskDispatch(t.Context(), owner, task.RunID, task.ID, "client1", "journaled-dispatch", nil)
	require.NoError(t, err)
	return s, owner, task, admission, strings.Repeat("a1", 32)
}

func TestTeamDispatchGrantLostResponseReplaysOriginalWithoutMutation(t *testing.T) {
	s, owner, task, admission, token := newDispatchGrantReplayFixture(t)
	ctx := context.Background()
	grant, err := s.IssueGrantWithDispatchToken(ctx, owner, task.RunID, task.ID, "client1", admission.ID, token)
	require.NoError(t, err)
	assert.Equal(t, token, grant.Token)
	_, err = s.ReserveModelStep(ctx, owner, grant.GrantID, token, "client1", "original-step", []byte(`{"model":"gemini-3.1-pro","reasoning":{"effort":"high"},"input":"original task"}`), 125)
	require.NoError(t, err)
	operation, err := s.AdmitToolOperation(ctx, owner, grant.GrantID, token, "client1", "journaled-tool", "exec", []byte(`{"cmd":"fixture regression"}`))
	require.NoError(t, err)
	pendingReplay, err := s.IssueGrantWithDispatchToken(ctx, owner, task.RunID, task.ID, "client1", admission.ID, token)
	require.NoError(t, err)
	assert.Equal(t, grant, pendingReplay, "an admitted tool does not require another grant")
	require.NoError(t, s.RecordToolResult(ctx, owner, operation.ID, "client1", []byte(`{"stdout":"fixture result","exit_code":0}`), "completed"))
	var beforeGrant model.TeamGrant
	var beforeTask model.TeamTask
	var beforeRun model.TeamRun
	var beforeDispatch model.TeamDispatchRecord
	var beforeEvents []model.TeamRunEvent
	var beforeDispatchEvents []model.TeamDispatchEvent
	require.NoError(t, s.DB.First(&beforeGrant, "id = ?", grant.GrantID).Error)
	require.NoError(t, s.DB.First(&beforeTask, "id = ?", task.ID).Error)
	require.NoError(t, s.DB.First(&beforeRun, "id = ?", task.RunID).Error)
	require.NoError(t, s.DB.First(&beforeDispatch, "id = ?", admission.ID).Error)
	require.NoError(t, s.DB.Where("run_id = ?", task.RunID).Order("sequence").Find(&beforeEvents).Error)
	require.NoError(t, s.DB.Where("dispatch_id = ?", admission.ID).Order("sequence").Find(&beforeDispatchEvents).Error)
	require.EqualValues(t, 125, beforeRun.ReservedQuota)
	assert.Equal(t, admission.TaskRevision+1, beforeTask.Version, "tool admission and result do not advance assignment revision")
	assert.NotEqual(t, token, beforeGrant.TokenHash)
	assert.NotContains(t, string(beforeDispatch.RequestJSON), token)

	// A fresh service instance has no token cache. Losing the entire first
	// response, including its dispatch ID, still recovers the original grant.
	restarted := TeamRunService{DB: s.DB.Session(&gorm.Session{NewDB: true})}
	recovered, err := restarted.ReplayDispatchGrant(ctx, owner, task.RunID, task.ID, "client1", "", token)
	require.NoError(t, err)
	require.Equal(t, grant, recovered)
	retried, err := restarted.IssueGrantWithDispatchToken(ctx, owner, task.RunID, task.ID, "client1", admission.ID, token)
	require.NoError(t, err)
	assert.Equal(t, grant, retried)
	var afterGrant model.TeamGrant
	var afterTask model.TeamTask
	var afterRun model.TeamRun
	var afterDispatch model.TeamDispatchRecord
	var afterEvents []model.TeamRunEvent
	var afterDispatchEvents []model.TeamDispatchEvent
	require.NoError(t, s.DB.First(&afterGrant, "id = ?", grant.GrantID).Error)
	require.NoError(t, s.DB.First(&afterTask, "id = ?", task.ID).Error)
	require.NoError(t, s.DB.First(&afterRun, "id = ?", task.RunID).Error)
	require.NoError(t, s.DB.First(&afterDispatch, "id = ?", admission.ID).Error)
	require.NoError(t, s.DB.Where("run_id = ?", task.RunID).Order("sequence").Find(&afterEvents).Error)
	require.NoError(t, s.DB.Where("dispatch_id = ?", admission.ID).Order("sequence").Find(&afterDispatchEvents).Error)
	assert.Equal(t, beforeGrant, afterGrant, "replay must not extend or replace the grant")
	assert.Equal(t, beforeTask, afterTask)
	assert.Equal(t, beforeRun, afterRun, "replay must preserve quota and task lifecycle")
	assert.Equal(t, beforeDispatch, afterDispatch)
	assert.Equal(t, beforeEvents, afterEvents)
	assert.Equal(t, beforeDispatchEvents, afterDispatchEvents)
	var count int64
	require.NoError(t, s.DB.Model(&model.TeamGrant{}).Where("run_id = ?", task.RunID).Count(&count).Error)
	assert.EqualValues(t, 1, count)
}

func TestTeamDispatchGrantReplayRejectsDifferentAuthorityAndStaleGrant(t *testing.T) {
	for _, name := range []string{"owner", "client", "token", "dispatch", "epoch", "canceled", "expired", "bundle", "task_revision"} {
		t.Run(name, func(t *testing.T) {
			s, owner, task, admission, token := newDispatchGrantReplayFixture(t)
			grant, err := s.IssueGrantWithDispatchToken(t.Context(), owner, task.RunID, task.ID, "client1", admission.ID, token)
			require.NoError(t, err)
			requestOwner, client, dispatchID, suppliedToken := owner, "client1", admission.ID, token
			code := "team_grant_denied"
			switch name {
			case "owner":
				requestOwner.AnswerUserID = "another-owner"
				code = "team_run_not_found"
			case "client":
				client = "different-client"
			case "token":
				suppliedToken = strings.Repeat("b2", 32)
				code = "team_grant_idempotency_conflict"
			case "dispatch":
				dispatchID = "different-dispatch"
				code = "team_grant_idempotency_conflict"
			case "epoch":
				require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", task.RunID).Update("worker_epoch", admission.WorkerEpoch+1).Error)
			case "canceled":
				require.NoError(t, s.Cancel(t.Context(), owner, task.RunID))
			case "expired":
				require.NoError(t, s.DB.Model(&model.TeamGrant{}).Where("id = ?", grant.GrantID).Update("expires_at", time.Now().Unix()-1).Error)
			case "bundle":
				require.NoError(t, s.DB.Model(&model.TeamRoleBundleRecord{}).Where("task_id = ?", task.ID).Update("digest", strings.Repeat("f", 64)).Error)
				code = "team_role_bundle_conflict"
			case "task_revision":
				require.NoError(t, s.DB.Model(&model.TeamTask{}).Where("id = ?", task.ID).Update("version", task.Version+2).Error)
				code = "team_dispatch_binding_conflict"
			}
			var before model.TeamGrant
			require.NoError(t, s.DB.First(&before, "id = ?", grant.GrantID).Error)
			_, err = s.IssueGrantWithDispatchToken(t.Context(), requestOwner, task.RunID, task.ID, client, dispatchID, suppliedToken)
			requireTeamDispatchError(t, err, code)
			var after model.TeamGrant
			require.NoError(t, s.DB.First(&after, "id = ?", grant.GrantID).Error)
			assert.Equal(t, before, after)
			var count int64
			require.NoError(t, s.DB.Model(&model.TeamGrant{}).Where("run_id = ?", task.RunID).Count(&count).Error)
			assert.EqualValues(t, 1, count)
		})
	}
}

func TestTeamDispatchGrantRequiresJournaledTokenBeforeLease(t *testing.T) {
	s, owner, task, admission, _ := newDispatchGrantReplayFixture(t)
	for _, token := range []string{"", "short", strings.Repeat("g", 64), strings.Repeat("AB", 32), strings.Repeat("a", 65)} {
		_, err := s.IssueGrantWithDispatchToken(t.Context(), owner, task.RunID, task.ID, "client1", admission.ID, token)
		requireTeamDispatchError(t, err, "team_grant_token_required")
	}
	_, err := s.IssueGrantWithDispatch(t.Context(), owner, task.RunID, task.ID, "client1", admission.ID)
	requireTeamDispatchError(t, err, "team_grant_token_required")
	var stored model.TeamDispatchRecord
	require.NoError(t, s.DB.First(&stored, "id = ?", admission.ID).Error)
	assert.Equal(t, TeamDispatchPending, stored.State)
	assert.EqualValues(t, 1, stored.EventSequence)
	var count int64
	require.NoError(t, s.DB.Model(&model.TeamGrant{}).Count(&count).Error)
	assert.Zero(t, count)
}
