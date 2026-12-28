package service

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func admittedPatrolFixture(t *testing.T, dispatch ...bool) (TeamRunService, TeamOwner, *model.TeamRun, model.TeamGoalPatrolReport, *dto.TeamExecutionGrant) {
	t.Helper()
	s, _, owner, run := newPatrolProducerFixture(t, nil)
	_, err := s.PatrolTeamGoals(context.Background(), 16)
	require.NoError(t, err)
	var report model.TeamGoalPatrolReport
	require.NoError(t, s.DB.Where("run_id = ?", run.ID).First(&report).Error)
	_, err = s.AdmitTeamPatrolReservation(context.Background(), owner, run.ID, report.ExpertScheduledTaskID, run.ClientInstanceID, func(name string) error { require.Equal(t, report.ExpertModel, name); return nil })
	require.NoError(t, err)
	_, err = s.PrepareRoleBundleFromPlan(context.Background(), owner, run.ID, report.ExpertScheduledTaskID, "fixture-quote", time.Now().Unix()+600)
	require.NoError(t, err)
	require.NoError(t, s.BindTeamGoalPatrolExpertTask(context.Background(), owner, run.ID, report.ID, report.ExpertScheduledTaskID))
	var grant *dto.TeamExecutionGrant
	if len(dispatch) > 0 && dispatch[0] {
		t.Setenv("TEAM_EXECUTION_ENABLED", "true")
		admission, e := s.EnqueueTaskDispatch(t.Context(), owner, run.ID, report.ExpertScheduledTaskID, run.ClientInstanceID, "patrol-dispatch", nil)
		require.NoError(t, e)
		grant, err = s.IssueGrantWithDispatchToken(t.Context(), owner, run.ID, report.ExpertScheduledTaskID, run.ClientInstanceID, admission.ID, TeamBytesDigest([]byte("synthetic-patrol-token")))
	} else {
		grant, err = s.IssueGrant(context.Background(), owner, run.ID, report.ExpertScheduledTaskID, run.ClientInstanceID)
	}
	require.NoError(t, err)
	require.NoError(t, s.DB.First(&report, "id = ?", report.ID).Error)
	return s, owner, run, report, grant
}

func TestTeamPatrolAdmissionProjectionAndAuthorization(t *testing.T) {
	s, _, owner, run := newPatrolProducerFixture(t, nil)
	_, err := s.PatrolTeamGoals(context.Background(), 16)
	require.NoError(t, err)
	var originalTasks int64
	require.NoError(t, s.DB.Model(&model.TeamTask{}).Count(&originalTasks).Error)
	projection, err := s.PendingTeamPatrolTasks(context.Background(), owner, run.ID)
	require.NoError(t, err)
	require.Len(t, projection, 1)
	assert.Equal(t, "ready", projection[0].State)
	assert.Equal(t, "gpt-6-astra", projection[0].Model)
	assert.Equal(t, run.Version, projection[0].PlanVersion)
	assert.NotEmpty(t, projection[0].Specification)
	_, err = s.AdmitTeamPatrolReservation(context.Background(), owner, run.ID, projection[0].ID, run.ClientInstanceID, func(string) error { return errors.New("actual token forbids model") })
	require.EqualError(t, err, "actual token forbids model")
	var tasks int64
	require.NoError(t, s.DB.Model(&model.TeamTask{}).Count(&tasks).Error)
	assert.Equal(t, originalTasks, tasks)
	for i := 0; i < 2; i++ {
		report, e := s.AdmitTeamPatrolReservation(context.Background(), owner, run.ID, projection[0].ID, run.ClientInstanceID, func(string) error { return nil })
		require.NoError(t, e)
		assert.Equal(t, teamPatrolAdmitted, report.ExpertQueueState)
	}
	require.NoError(t, s.DB.Model(&model.TeamTask{}).Count(&tasks).Error)
	assert.Equal(t, originalTasks+1, tasks)
	projection, err = s.PendingTeamPatrolTasks(context.Background(), owner, run.ID)
	require.NoError(t, err)
	assert.Empty(t, projection, "admitted task must not also appear as a virtual task")
	var ordinary model.TeamTask
	require.NoError(t, s.DB.Where("run_id = ? AND task_key = ?", run.ID, "code").First(&ordinary).Error)
	result, err := s.AdmitTeamPatrolReservation(context.Background(), owner, run.ID, ordinary.ID, run.ClientInstanceID, func(string) error { t.Fatal("ordinary path must not ask patrol authorization"); return nil })
	require.NoError(t, err)
	assert.Nil(t, result)
}

func TestTeamPatrolAdmissionCannotCrossBusyOwnerOrEpoch(t *testing.T) {
	for _, kind := range []string{"owner", "client", "epoch", "receipt", "model_pending", "tool_pending", "active_role", "quiescence"} {
		t.Run(kind, func(t *testing.T) {
			s, _, owner, run := newPatrolProducerFixture(t, nil)
			_, err := s.PatrolTeamGoals(context.Background(), 16)
			require.NoError(t, err)
			var report model.TeamGoalPatrolReport
			require.NoError(t, s.DB.Where("run_id = ?", run.ID).First(&report).Error)
			client := run.ClientInstanceID
			switch kind {
			case "owner":
				owner.AnswerUserID = "another"
			case "client":
				client = "another"
			case "epoch":
				require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", run.ID).Update("worker_epoch", run.WorkerEpoch+1).Error)
			case "receipt":
				require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", run.ID).Update("input_snapshot_id", "changed").Error)
			case "model_pending":
				require.NoError(t, s.DB.Create(&model.TeamModelStep{ID: common.GetUUID(), RunID: run.ID, State: "unknown"}).Error)
			case "tool_pending":
				require.NoError(t, s.DB.Create(&model.TeamToolOperation{ID: common.GetUUID(), RunID: run.ID, State: "admitted"}).Error)
			case "active_role":
				require.NoError(t, s.DB.Model(&model.TeamTask{}).Where("run_id = ? AND task_key = ?", run.ID, "code").Update("state", "running").Error)
			case "quiescence":
				require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", run.ID).Update("state", "awaiting_quiescence").Error)
			}
			_, err = s.AdmitTeamPatrolReservation(context.Background(), owner, run.ID, report.ExpertScheduledTaskID, client, func(string) error { return nil })
			require.Error(t, err)
			var count int64
			require.NoError(t, s.DB.Model(&model.TeamTask{}).Where("id = ?", report.ExpertScheduledTaskID).Count(&count).Error)
			assert.Zero(t, count)
		})
	}
}

func TestTeamPatrolAdmissionFailureAndUnknownKeepDifferentFences(t *testing.T) {
	for _, kind := range []string{"known_pre_send_failure", "unknown_sent", "completed_without_terminal"} {
		t.Run(kind, func(t *testing.T) {
			s, owner, run, report, grant := admittedPatrolFixture(t)
			meta := TeamRoleRelayMetadata{Protocol: "team-context/v1", RunID: run.ID, TaskID: grant.TaskID, GrantID: grant.GrantID, GrantToken: grant.Token, ClientInstanceID: run.ClientInstanceID, ModelStepIdempotencyKey: "patrol-relay", BundleDigest: grant.BundleDigest}
			body, err := common.Marshal(map[string]any{"model": grant.Model, "reasoning": map[string]string{"effort": grant.ReasoningEffort}, "input": "perform the frozen patrol"})
			require.NoError(t, err)
			a, err := s.AuthorizeRoleRelay(context.Background(), owner, meta, body)
			require.NoError(t, err)
			o := &TeamRoleRelay{Service: s, Authorization: a}
			info := &relaycommon.RelayInfo{UserId: owner.UserID, AnswerUserID: owner.AnswerUserID, OriginModelName: grant.Model, ReasoningEffort: grant.ReasoningEffort, PriceData: types.PriceData{UsePrice: true, ModelPrice: 0.001, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}}}
			_, err = o.Reserve(context.Background(), info)
			require.NoError(t, err)
			if kind != "known_pre_send_failure" {
				require.NoError(t, o.BeginWireSend(context.Background(), "responses", o.Authorization.Request))
			}
			o.Billing.recordBilling(0, nil)
			if kind == "completed_without_terminal" {
				require.NoError(t, s.FinishModelStep(context.Background(), owner, o.Step.ID, []byte(`{"status":"completed","output":[]}`), false, "completed", 0))
			} else {
				require.NoError(t, o.Finish(context.Background()))
			}
			current, err := s.Read(context.Background(), owner, run.ID)
			require.NoError(t, err)
			var task model.TeamTask
			require.NoError(t, s.DB.First(&task, "id = ?", grant.TaskID).Error)
			if kind == "known_pre_send_failure" {
				assert.Equal(t, "running", current.State)
				assert.Equal(t, "failed", task.State)
				require.NoError(t, s.DB.First(&report, "id = ?", report.ID).Error)
				assert.Equal(t, "failed", report.ExpertState)
			} else {
				assert.Equal(t, "paused", current.State)
				assert.Equal(t, "running", task.State)
			}
			var helps int64
			require.NoError(t, s.DB.Model(&model.TeamExpertEscalation{}).Count(&helps).Error)
			assert.Zero(t, helps)
		})
	}
}

func TestTeamPatrolAbandonUnsentAdmissionDoesNotCancelIssuedGrant(t *testing.T) {
	s, owner, run, report, grant := admittedPatrolFixture(t)
	require.NoError(t, s.AbandonUnsentTeamPatrolAdmission(context.Background(), owner, run.ID, grant.TaskID))
	var task model.TeamTask
	require.NoError(t, s.DB.First(&task, "id = ?", grant.TaskID).Error)
	assert.Equal(t, "running", task.State)
	assert.NoError(t, ValidateExpertTaskClaimLocked(s.DB, *run, task))
	assert.NotEmpty(t, report.ExpertBundleDigest)
}

func TestTeamPatrolControlTasksDoNotBypassRespondCompletion(t *testing.T) {
	for _, state := range []string{"ready", "running", "awaiting_client_commit", "failed", "canceled", "succeeded"} {
		t.Run(state, func(t *testing.T) {
			ctx := context.Background()
			s, contexts, owner, e, receipt := teamRunFixture(t)
			run, _ := startTeamRun(t, s, owner, receipt)
			task := model.TeamTask{ID: common.GetUUID(), RunID: run.RunID, TaskKey: "patrol-completion", RoleKey: model.TeamRoleTechnicalExpert, Purpose: teamGoalPatrolTask, State: state, PlanVersion: run.Version}
			require.NoError(t, s.DB.Create(&task).Error)
			candidate, err := s.ProposePlan(ctx, owner, run.RunID, run.Version, dto.TeamPlan{Version: 1, Action: "respond", Summary: "bounded status reply", Tasks: []dto.TeamPlannedTask{}})
			require.NoError(t, err)
			e.BaseContextReceiptID, e.BaseDigest, e.IdempotencyKey = receipt.SnapshotID, receipt.Digest, "respond-patrol-commit"
			e.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: receipt.SnapshotID}
			e.Handoff = dto.TeamContextHandoff{Epoch: e.Handoff.Epoch, Revision: e.Handoff.Revision + 1, Content: string(candidate.Content), FileDigest: candidate.FileDigest, PayloadDigest: candidate.PayloadDigest}
			committed, err := contexts.Submit(ctx, owner, encodeTeamContext(t, e))
			require.NoError(t, err)
			require.NoError(t, s.AcceptPlan(ctx, owner, run.RunID, candidate.ID, candidate.CommitID, committed.SnapshotID))
			current, err := s.Read(ctx, owner, run.RunID)
			require.NoError(t, err)
			if state == "failed" || state == "canceled" || state == "succeeded" {
				assert.Equal(t, "completed", current.State)
			} else {
				assert.Equal(t, "awaiting_user", current.State)
			}
		})
	}
}

func TestTeamPatrolAdmissionRollingWindowUsesClaimTime(t *testing.T) {
	s, _, owner, run := newPatrolProducerFixture(t, nil)
	now := time.Now().Unix()
	require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", run.ID).Update("created_at", now-10801).Error)
	_, err := s.patrolTeamGoalsAt(context.Background(), 16, now-7200)
	require.NoError(t, err)
	var old model.TeamGoalPatrolReport
	require.NoError(t, s.DB.Where("run_id = ?", run.ID).First(&old).Error)
	_, err = s.AdmitTeamPatrolReservation(context.Background(), owner, run.ID, old.ExpertScheduledTaskID, run.ClientInstanceID, func(string) error { return nil })
	require.NoError(t, err)
	require.NoError(t, s.AbandonUnsentTeamPatrolAdmission(context.Background(), owner, run.ID, old.ExpertScheduledTaskID))
	_, err = s.patrolTeamGoalsAt(context.Background(), 16, now)
	require.NoError(t, err)
	var next model.TeamGoalPatrolReport
	require.NoError(t, s.DB.Where("run_id = ? AND id <> ?", run.ID, old.ID).First(&next).Error)
	require.NotEmpty(t, next.ExpertScheduledTaskID)
	projection, err := s.PendingTeamPatrolTasks(context.Background(), owner, run.ID)
	require.NoError(t, err)
	assert.Empty(t, projection, "read-only catalog does not repeatedly offer a rate-limited patrol")
	_, err = s.AdmitTeamPatrolReservation(context.Background(), owner, run.ID, next.ExpertScheduledTaskID, run.ClientInstanceID, func(string) error { return nil })
	requireTeamContextError(t, err, "team_patrol_rate_limited")
	var count int64
	require.NoError(t, s.DB.Model(&model.TeamTask{}).Where("id = ?", next.ExpertScheduledTaskID).Count(&count).Error)
	assert.Zero(t, count)
	require.NoError(t, s.DB.Model(&model.TeamGoalPatrolReport{}).Where("id = ?", old.ID).Update("expert_admitted_at", time.Now().Unix()-3600).Error)
	_, err = s.AdmitTeamPatrolReservation(context.Background(), owner, run.ID, next.ExpertScheduledTaskID, run.ClientInstanceID, func(string) error { return nil })
	require.NoError(t, err)
	var helps int64
	require.NoError(t, s.DB.Model(&model.TeamExpertEscalation{}).Count(&helps).Error)
	assert.Zero(t, helps)
}

func TestTeamPatrolStaleReservationRetirementRetainsUnknown(t *testing.T) {
	for _, unknown := range []bool{false, true} {
		t.Run(map[bool]string{false: "unsent", true: "unknown"}[unknown], func(t *testing.T) {
			s, _, _, run := newPatrolProducerFixture(t, nil)
			now := time.Now().Unix()
			_, err := s.patrolTeamGoalsAt(context.Background(), 16, now)
			require.NoError(t, err)
			var old model.TeamGoalPatrolReport
			require.NoError(t, s.DB.Where("run_id = ?", run.ID).First(&old).Error)
			originalBody := old.ExpertInputJSON
			if unknown {
				require.NoError(t, s.DB.Create(&model.TeamModelStep{ID: common.GetUUID(), RunID: run.ID, TaskID: old.ExpertScheduledTaskID, State: "unknown"}).Error)
			}
			require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", run.ID).Update("worker_epoch", run.WorkerEpoch+1).Error)
			_, err = s.patrolTeamGoalsAt(context.Background(), 16, now+3600)
			require.NoError(t, err)
			require.NoError(t, s.DB.First(&old, "id = ?", old.ID).Error)
			assert.Equal(t, originalBody, old.ExpertInputJSON)
			var next model.TeamGoalPatrolReport
			require.NoError(t, s.DB.Where("run_id = ? AND id <> ?", run.ID, old.ID).First(&next).Error)
			if unknown {
				assert.Equal(t, "pending", old.ExpertState)
				assert.Equal(t, "prior_patrol_pending", next.ExpertQueueState)
				assert.Empty(t, next.ExpertScheduledTaskID)
			} else {
				assert.Equal(t, "canceled", old.ExpertState)
				assert.Equal(t, "stale_before_send", old.ExpertQueueState)
				assert.NotEmpty(t, next.ExpertScheduledTaskID)
			}
		})
	}
}

func TestTeamPatrolConcurrentAdmissionKeepsOneTaskAndClaim(t *testing.T) {
	s, _, owner, run := newPatrolProducerFixture(t, nil)
	_, err := s.PatrolTeamGoals(context.Background(), 16)
	require.NoError(t, err)
	var report model.TeamGoalPatrolReport
	require.NoError(t, s.DB.Where("run_id = ?", run.ID).First(&report).Error)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	start := make(chan struct{})
	results := make(chan error, 2)
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, e := s.AdmitTeamPatrolReservation(ctx, owner, run.ID, report.ExpertScheduledTaskID, run.ClientInstanceID, func(string) error { return nil })
			results <- e
		}()
	}
	close(start)
	wg.Wait()
	close(results)
	for err := range results {
		require.NoError(t, err)
	}
	var tasks, events int64
	require.NoError(t, s.DB.Model(&model.TeamTask{}).Where("id = ?", report.ExpertScheduledTaskID).Count(&tasks).Error)
	require.NoError(t, s.DB.Model(&model.TeamRunEvent{}).Where("run_id = ? AND kind = ?", run.ID, "goal.patrol_admitted").Count(&events).Error)
	assert.EqualValues(t, 1, tasks)
	assert.EqualValues(t, 1, events)
	require.NoError(t, s.DB.First(&report, "id = ?", report.ID).Error)
	assert.Positive(t, report.ExpertAdmittedAt)
}
