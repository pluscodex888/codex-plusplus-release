package service

import (
	"context"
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

type patrolExpertFixture struct {
	s      TeamRunService
	owner  TeamOwner
	run    model.TeamRun
	task   model.TeamTask
	report model.TeamGoalPatrolReport
	input  TeamGoalPatrolExpertResult
}

func newPatrolExpertFixture(t *testing.T) patrolExpertFixture {
	t.Helper()
	s, contexts, owner, envelope, receipt := teamRunFixture(t)
	accepted, _ := startTeamRun(t, s, owner, receipt)
	acceptTeamPlan(t, s, contexts, owner, envelope, receipt, accepted)
	run, err := s.Read(context.Background(), owner, accepted.RunID)
	require.NoError(t, err)
	// Seed a server-owned pending report and prospective task. Automatic task
	// production and its grant policy are intentionally not implemented here.
	report := model.TeamGoalPatrolReport{ID: common.GetUUID(), OwnerKey: run.OwnerKey, ProjectID: run.ProjectID, RunID: run.ID, SessionID: run.SessionID, PatrolWindowKey: common.GetUUID(), InputSnapshotID: run.InputSnapshotID, RunVersion: run.Version, WorkerEpoch: run.WorkerEpoch, WorkspaceEpoch: run.WorkspaceEpoch, GoalAnchorDigest: run.GoalAnchorDigest, ExpertState: "pending", ObjectiveAuditJSON: model.TeamDocument(`{"objectives":"frozen fixture objectives","quality":"needs_attention"}`)}
	require.NoError(t, s.DB.Create(&report).Error)
	spec, err := common.Marshal(dto.TeamPlannedTask{TaskKey: "patrol-expert", RoleKey: model.TeamRoleTechnicalExpert, Purpose: teamGoalPatrolTask, Goal: "audit the frozen report", ActivityKind: "discovery", AcceptanceCriteria: []string{"evaluate the frozen report"}, MaxModelSteps: 1})
	require.NoError(t, err)
	task := model.TeamTask{ID: common.GetUUID(), RunID: run.ID, TaskKey: "patrol-expert", PlanVersion: run.Version, RoleKey: model.TeamRoleTechnicalExpert, Purpose: teamGoalPatrolTask, GoalAnchorDigest: run.GoalAnchorDigest, Model: "gpt-6-astra", ReasoningEffort: "xhigh", Specification: model.TeamDocument(spec), State: "ready", Version: 1, WorkerEpoch: run.WorkerEpoch, MaxModelSteps: 1}
	require.NoError(t, s.DB.Create(&task).Error)
	body := string(report.ObjectiveAuditJSON)
	bundle, err := s.FreezeRoleBundle(context.Background(), owner, TeamRoleBundleInput{Run: *run, Task: task, ActivityKind: "discovery", AcceptanceIDs: []string{"patrol-evaluation"}, Inputs: []TeamRoleInput{{Key: "escalation_evidence", Source: "goal-patrol:" + report.ID, Version: report.ID, State: "loaded", Body: body, Digest: TeamBytesDigest([]byte(body))}}, NextAction: "evaluate frozen patrol", QuoteRef: "fixture-patrol-quote", Deadline: time.Now().Unix() + 120})
	require.NoError(t, err)
	require.True(t, bundle.Ready)
	input := TeamGoalPatrolExpertResult{RunID: run.ID, ReportID: report.ID, Model: task.Model, Quality: "needs_attention", Summary: "the original objective remains relevant; a design gap requires assistant action", Findings: []string{"design gap"}, NextActions: []string{"assistant completes the design"}, EvidenceRefs: []string{"goal-patrol:" + report.ID}}
	return patrolExpertFixture{s: s, owner: owner, run: *run, task: task, report: report, input: input}
}

// This fixture uses the actual relay terminal observer/settlement, with seeded
// trusted execution records. It is not a live model call or patrol grant test.
func (f patrolExpertFixture) finish(t *testing.T, status string) *TeamRoleRelay {
	t.Helper()
	ctx := context.Background()
	require.NoError(t, f.s.BindTeamGoalPatrolExpertTask(ctx, f.owner, f.run.ID, f.report.ID, f.task.ID))
	f.task.State = "running"
	require.NoError(t, f.s.DB.Save(&f.task).Error)
	grant := model.TeamGrant{ID: common.GetUUID(), RunID: f.run.ID, TaskID: f.task.ID, TokenHash: common.GetUUID(), RunVersion: f.run.Version, WorkerEpoch: f.run.WorkerEpoch, State: "active", ExpiresAt: time.Now().Unix() + 120}
	require.NoError(t, f.s.DB.Create(&grant).Error)
	request, err := common.Marshal(map[string]any{"model": f.task.Model, "reasoning": map[string]any{"effort": f.task.ReasoningEffort}})
	require.NoError(t, err)
	digest, err := TeamJSONDigest(request)
	require.NoError(t, err)
	step := model.TeamModelStep{ID: common.GetUUID(), RunID: f.run.ID, TaskID: f.task.ID, GrantID: grant.ID, Sequence: 1, IdempotencyKey: "patrol-step", State: "sent", RequestJSON: model.TeamDocument(request), RequestDigest: digest, ReservedQuota: 10}
	attempt := model.TeamRoleRelayAttempt{ID: step.ID, RunID: f.run.ID, ClaimID: common.GetUUID(), WireProtocol: "responses", WireDigest: digest}
	require.NoError(t, f.s.DB.Create(&step).Error)
	require.NoError(t, f.s.DB.Create(&attempt).Error)
	require.NoError(t, f.s.DB.Model(&model.TeamRun{}).Where("id = ?", f.run.ID).Update("reserved_quota", 10).Error)
	o := &TeamRoleRelay{Service: f.s, Authorization: &TeamRoleRelayAuthorization{Owner: f.owner, Run: f.run, Task: f.task}, Step: step, Attempt: attempt}
	o.Billing.recordBilling(1, nil)
	text, err := common.Marshal(f.input)
	require.NoError(t, err)
	response, err := common.Marshal(map[string]any{"status": status, "output": []any{map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": string(text)}}}}, "usage": map[string]int{"input_tokens": 1, "output_tokens": 1, "total_tokens": 2}})
	require.NoError(t, err)
	o.ObserveResponse(response)
	require.NoError(t, o.Finish(ctx))
	return o
}

func TestTeamPatrolExpertRejectsUnboundSelfReport(t *testing.T) {
	f := newPatrolExpertFixture(t)
	_, err := f.s.RecordTeamGoalPatrolExpertResult(context.Background(), f.owner, f.input)
	requireTeamContextError(t, err, "team_patrol_execution_required")
	require.NoError(t, f.s.DB.First(&f.report, "id = ?", f.report.ID).Error)
	assert.Equal(t, "pending", f.report.ExpertState)
	assert.Empty(t, f.report.ExpertResultJSON)
}

func TestTeamPatrolExpertBoundRelayTerminalIsIdempotent(t *testing.T) {
	f := newPatrolExpertFixture(t)
	ctx := context.Background()
	require.NoError(t, f.s.BindTeamGoalPatrolExpertTask(ctx, f.owner, f.run.ID, f.report.ID, f.task.ID))
	require.NoError(t, f.s.BindTeamGoalPatrolExpertTask(ctx, f.owner, f.run.ID, f.report.ID, f.task.ID))
	o := f.finish(t, "completed")
	actual, err := f.s.RecordTeamGoalPatrolExpertResult(ctx, f.owner, f.input)
	require.NoError(t, err)
	assert.Equal(t, "completed", actual.ExpertState)
	assert.Equal(t, o.Step.ID, actual.ExpertModelStepID)
	assert.NotEmpty(t, actual.ExpertResponseDigest)
	replay, err := f.s.RecordTeamGoalPatrolExpertResult(ctx, f.owner, f.input)
	require.NoError(t, err)
	assert.Equal(t, actual.ExpertResultDigest, replay.ExpertResultDigest)
	var count int64
	require.NoError(t, f.s.DB.Model(&model.TeamRunEvent{}).Where("run_id = ? AND kind = ?", f.run.ID, "goal.patrol_expert_result").Count(&count).Error)
	assert.EqualValues(t, 1, count)
	require.NoError(t, f.s.DB.Model(&model.TeamExpertEscalation{}).Count(&count).Error)
	assert.Zero(t, count)
	f.input.Summary = "different unobserved result"
	_, err = f.s.RecordTeamGoalPatrolExpertResult(ctx, f.owner, f.input)
	requireTeamContextError(t, err, "team_patrol_result_conflict")
}

func TestTeamPatrolExpertBindingCannotReassignOrBindAfterSend(t *testing.T) {
	f := newPatrolExpertFixture(t)
	ctx := context.Background()
	require.NoError(t, f.s.BindTeamGoalPatrolExpertTask(ctx, f.owner, f.run.ID, f.report.ID, f.task.ID))
	other := f.report
	other.ID, other.PatrolWindowKey = common.GetUUID(), common.GetUUID()
	require.NoError(t, f.s.DB.Create(&other).Error)
	// Even when a malicious/stale bundle is repointed at the other report, the
	// serialized report binding still prevents sharing one task across reports.
	var row model.TeamRoleBundleRecord
	require.NoError(t, f.s.DB.Where("task_id = ?", f.task.ID).First(&row).Error)
	bundle, err := decodeTeamRoleBundle(row)
	require.NoError(t, err)
	bundle.Inputs[0].Source = "goal-patrol:" + other.ID
	bundle.Digest = ""
	body, err := common.Marshal(bundle)
	require.NoError(t, err)
	bundle.Digest, err = TeamJSONDigest(body)
	require.NoError(t, err)
	body, err = common.Marshal(bundle)
	require.NoError(t, err)
	require.NoError(t, f.s.DB.Model(&row).Updates(map[string]any{"digest": bundle.Digest, "content": string(body)}).Error)
	err = f.s.BindTeamGoalPatrolExpertTask(ctx, f.owner, f.run.ID, other.ID, f.task.ID)
	requireTeamContextError(t, err, "team_patrol_result_conflict")
	f = newPatrolExpertFixture(t)
	require.NoError(t, f.s.DB.Create(&model.TeamModelStep{ID: common.GetUUID(), RunID: f.run.ID, TaskID: f.task.ID, IdempotencyKey: "before-binding", State: "unknown"}).Error)
	err = f.s.BindTeamGoalPatrolExpertTask(ctx, f.owner, f.run.ID, f.report.ID, f.task.ID)
	requireTeamContextError(t, err, "team_patrol_result_conflict")
}

func TestTeamPatrolExpertAcceptedEvidenceSurvivesEpochButNotCorruption(t *testing.T) {
	f := newPatrolExpertFixture(t)
	f.finish(t, "completed")
	ctx := context.Background()
	accepted, err := f.s.RecordTeamGoalPatrolExpertResult(ctx, f.owner, f.input)
	require.NoError(t, err)
	require.NoError(t, f.s.DB.Model(&model.TeamRun{}).Where("id = ?", f.run.ID).Updates(map[string]any{"version": f.run.Version + 1, "worker_epoch": f.run.WorkerEpoch + 1, "state": "canceled"}).Error)
	replay, err := f.s.RecordTeamGoalPatrolExpertResult(ctx, f.owner, f.input)
	require.NoError(t, err)
	assert.Equal(t, accepted.ExpertResultDigest, replay.ExpertResultDigest)
	for _, corrupted := range []string{`{"summary":"damaged"}`, `{`} {
		require.NoError(t, f.s.DB.Model(&model.TeamGoalPatrolReport{}).Where("id = ?", f.report.ID).Update("expert_result_json", corrupted).Error)
		_, err = f.s.RecordTeamGoalPatrolExpertResult(ctx, f.owner, f.input)
		requireTeamContextError(t, err, "team_patrol_result_conflict")
	}
	var events int64
	require.NoError(t, f.s.DB.Model(&model.TeamRunEvent{}).Where("run_id = ? AND kind = ?", f.run.ID, "goal.patrol_expert_result").Count(&events).Error)
	assert.EqualValues(t, 1, events)
}

func TestTeamPatrolExpertRejectsIncompleteAndChangedEvidence(t *testing.T) {
	for _, kind := range []string{"unknown", "failed", "partial", "response_digest", "wrong_model", "wrong_output", "owner", "project", "session", "snapshot", "version", "epoch", "workspace_epoch", "canceled", "bundle", "grant", "wire", "invalid_wire_hex", "pending_tool", "newer_failed_step", "report_goal", "run_goal", "task_goal", "task_ready"} {
		t.Run(kind, func(t *testing.T) {
			f := newPatrolExpertFixture(t)
			status := "completed"
			if kind == "partial" {
				status = "incomplete"
			}
			o := f.finish(t, status)
			owner := f.owner
			var err error
			switch kind {
			case "unknown", "failed":
				err = f.s.DB.Model(&model.TeamModelStep{}).Where("id = ?", o.Step.ID).Update("state", kind).Error
			case "response_digest":
				err = f.s.DB.Model(&model.TeamModelStep{}).Where("id = ?", o.Step.ID).Update("response_digest", TeamBytesDigest([]byte("wrong"))).Error
			case "wrong_model":
				f.input.Model = "another-model"
			case "wrong_output":
				f.input.Summary = "not emitted by model"
			case "owner":
				owner.AnswerUserID = "other"
			case "project":
				err = f.s.DB.Model(&model.TeamRun{}).Where("id = ?", f.run.ID).Update("project_id", "other").Error
			case "session":
				err = f.s.DB.Model(&model.TeamRun{}).Where("id = ?", f.run.ID).Update("session_id", "other").Error
			case "snapshot":
				err = f.s.DB.Model(&model.TeamRun{}).Where("id = ?", f.run.ID).Update("input_snapshot_id", "other").Error
			case "version":
				err = f.s.DB.Model(&model.TeamRun{}).Where("id = ?", f.run.ID).Update("version", f.run.Version+1).Error
			case "epoch":
				err = f.s.DB.Model(&model.TeamRun{}).Where("id = ?", f.run.ID).Update("worker_epoch", f.run.WorkerEpoch+1).Error
			case "workspace_epoch":
				err = f.s.DB.Model(&model.TeamRun{}).Where("id = ?", f.run.ID).Update("workspace_epoch", "other").Error
			case "canceled":
				err = f.s.DB.Model(&model.TeamRun{}).Where("id = ?", f.run.ID).Update("state", "canceled").Error
			case "bundle":
				err = f.s.DB.Model(&model.TeamRoleBundleRecord{}).Where("task_id = ?", f.task.ID).Update("id", common.GetUUID()).Error
			case "grant":
				err = f.s.DB.Model(&model.TeamGrant{}).Where("id = ?", o.Step.GrantID).Update("worker_epoch", f.run.WorkerEpoch+1).Error
			case "wire":
				err = f.s.DB.Model(&model.TeamRoleRelayAttempt{}).Where("id = ?", o.Step.ID).Update("wire_digest", "").Error
			case "invalid_wire_hex":
				err = f.s.DB.Model(&model.TeamRoleRelayAttempt{}).Where("id = ?", o.Step.ID).Update("wire_digest", strings.Repeat("z", 64)).Error
			case "report_goal":
				err = f.s.DB.Model(&model.TeamGoalPatrolReport{}).Where("id = ?", f.report.ID).Update("goal_anchor_digest", TeamBytesDigest([]byte("another goal"))).Error
			case "run_goal":
				err = f.s.DB.Model(&model.TeamRun{}).Where("id = ?", f.run.ID).Update("goal_anchor_digest", TeamBytesDigest([]byte("another goal"))).Error
			case "task_goal":
				err = f.s.DB.Model(&model.TeamTask{}).Where("id = ?", f.task.ID).Update("goal_anchor_digest", TeamBytesDigest([]byte("another goal"))).Error
			case "task_ready":
				err = f.s.DB.Model(&model.TeamTask{}).Where("id = ?", f.task.ID).Update("state", "ready").Error
			case "pending_tool":
				err = f.s.DB.Create(&model.TeamToolOperation{ID: common.GetUUID(), RunID: f.run.ID, TaskID: f.task.ID, OperationKey: "unknown-tool", State: "unknown"}).Error
			case "newer_failed_step":
				err = f.s.DB.Create(&model.TeamModelStep{ID: common.GetUUID(), RunID: f.run.ID, TaskID: f.task.ID, Sequence: 2, IdempotencyKey: "newer", State: "failed"}).Error
			}
			require.NoError(t, err)
			_, err = f.s.RecordTeamGoalPatrolExpertResult(context.Background(), owner, f.input)
			require.Error(t, err)
			require.NoError(t, f.s.DB.First(&f.report, "id = ?", f.report.ID).Error)
			assert.Equal(t, "pending", f.report.ExpertState)
			assert.Empty(t, f.report.ExpertResultDigest)
		})
	}
}

func TestTeamPatrolExpertResultAndEventRollbackTogether(t *testing.T) {
	f := newPatrolExpertFixture(t)
	f.finish(t, "completed")
	require.NoError(t, f.s.DB.Callback().Create().Before("gorm:create").Register("fail_patrol_expert_event", func(tx *gorm.DB) {
		if event, ok := tx.Statement.Dest.(*model.TeamRunEvent); ok && event.Kind == "goal.patrol_expert_result" {
			tx.AddError(context.Canceled)
		}
	}))
	_, err := f.s.RecordTeamGoalPatrolExpertResult(context.Background(), f.owner, f.input)
	require.ErrorIs(t, err, context.Canceled)
	require.NoError(t, f.s.DB.First(&f.report, "id = ?", f.report.ID).Error)
	assert.Equal(t, "pending", f.report.ExpertState)
	assert.Empty(t, f.report.ExpertModelStepID)
}
