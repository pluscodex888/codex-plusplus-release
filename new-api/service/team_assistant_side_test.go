package service

import (
	"context"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func startAssistantSideTask(t *testing.T, f teamWorkstreamFixture, suffix string, work *dto.TeamAssistantWork) (model.TeamRun, model.TeamTask, *model.TeamPlannerAttempt) {
	t.Helper()
	ctx := context.Background()
	accepted, err := f.runs.Start(ctx, f.owner, f.request(t, suffix))
	require.NoError(t, err)
	planner := TeamPlannerService{DB: f.runs.DB}
	attempt, _, err := planner.Prepare(ctx, f.owner, accepted.RunID, "assistant-"+suffix)
	require.NoError(t, err)
	claimed, err := planner.Claim(ctx, attempt)
	require.NoError(t, err)
	require.True(t, claimed)
	require.NoError(t, planner.Reserve(ctx, *attempt, 100))
	require.NoError(t, planner.BeginSend(ctx, *attempt))
	plan := dto.TeamPlan{Version: 1, Action: "continue", Summary: "The assistant will inspect the requested report.", AssistantWork: work,
		Intent: &dto.TeamPlanIntent{Kind: "side_task", Confidence: "medium", Summary: "Inspect the side report", EvidenceRefs: []string{"turn:" + accepted.TurnID}}}
	require.NoError(t, planner.Finish(ctx, *attempt, teamIntakeResponseForPlan(t, plan), true, true, 25))
	require.NoError(t, planner.ProposeStored(ctx, f.owner, *attempt))
	run, err := f.runs.Read(ctx, f.owner, accepted.RunID)
	require.NoError(t, err)
	require.Equal(t, "running", run.State)
	var task model.TeamTask
	require.NoError(t, f.runs.DB.Where("run_id = ?", run.ID).First(&task).Error)
	return *run, task, attempt
}

func grantAssistantSideTask(t *testing.T, f teamWorkstreamFixture, run model.TeamRun, task model.TeamTask) *dto.TeamExecutionGrant {
	t.Helper()
	bundle, err := f.runs.PrepareRoleBundleFromPlan(context.Background(), f.owner, run.ID, task.ID, "fixture-quote", time.Now().Unix()+120)
	require.NoError(t, err)
	require.True(t, bundle.Ready)
	require.Empty(t, bundle.Contract.Admission)
	grant, err := f.runs.IssueGrant(context.Background(), f.owner, run.ID, task.ID, run.ClientInstanceID)
	require.NoError(t, err)
	return grant
}

func TestTeamAssistantSideToolResultCompletesOnlyTurn(t *testing.T) {
	f := newTeamWorkstreamFixture(t)
	ctx := context.Background()
	run, task, attempt := startAssistantSideTask(t, f, "tool-completion", &dto.TeamAssistantWork{AllowedTools: []string{"exec"}})
	assert.Equal(t, "assistant", task.RoleKey)
	assert.Equal(t, "glm-5.3-flash", task.Model)
	assert.Equal(t, "assistant", task.AcceptanceOwner)
	grant := grantAssistantSideTask(t, f, run, task)
	op := teamRecordedTestOperation(t, f.runs, f.owner, grant, "side-inspect")
	result := dto.TeamRoleResult{SchemaVersion: 1, TaskID: task.ID, RoleKey: "assistant", ContractVersion: model.TeamRoleContractVersion, InputSnapshotID: run.InputSnapshotID, ActivityKind: "discovery", Outcome: "delivered", Summary: "已读取报告，测试结果为通过。", NextRecipient: "assistant", Evidence: []dto.TeamRoleEvidence{{Source: "tool_journal", Version: op.ResultDigest, ActualResultRef: "operation:" + op.ID}}}
	raw, err := common.Marshal(result)
	require.NoError(t, err)
	step := teamCompletedJSONStep(t, f.runs, f.owner, grant, "side-answer", raw)
	request := TeamRoleSubmitRequest{GrantID: grant.GrantID, GrantToken: grant.Token, ClientInstanceID: run.ClientInstanceID, ModelStepID: step.ID, Result: raw}
	answer, err := f.runs.SubmitRoleResult(ctx, f.owner, run.ID, request)
	require.NoError(t, err)
	assert.Equal(t, "assistant_reply", answer.Kind)
	assert.Empty(t, answer.CommitID)
	assert.Equal(t, result.Summary, string(answer.Content))
	current, err := f.runs.Read(ctx, f.owner, run.ID)
	require.NoError(t, err)
	assert.Equal(t, "completed", current.State)
	assert.Equal(t, "respond", current.AssistantAction)
	assert.Equal(t, TeamBytesDigest([]byte(result.Summary)), current.AssistantReplyDigest)
	replay, err := f.runs.SubmitRoleResult(ctx, f.owner, run.ID, request)
	require.NoError(t, err)
	assert.Equal(t, answer.ID, replay.ID)
	require.NoError(t, (TeamPlannerService{DB: f.runs.DB}).ProposeStored(ctx, f.owner, *attempt))
	var count int64
	require.NoError(t, f.runs.DB.Model(&model.TeamTask{}).Where("run_id = ?", run.ID).Count(&count).Error)
	assert.EqualValues(t, 1, count)
	requireTeamContextError(t, f.runs.AcceptHandoff(ctx, f.owner, run.ID, answer.ID, "", run.InputSnapshotID), "team_handoff_conflict")
	f.assertPrimaryUnchanged(t)
}

func TestTeamAssistantSideIncompleteModelCannotPublish(t *testing.T) {
	f := newTeamWorkstreamFixture(t)
	run, task, _ := startAssistantSideTask(t, f, "incomplete", nil)
	grant := grantAssistantSideTask(t, f, run, task)
	modelRequest, err := common.Marshal(map[string]any{"model": grant.Model, "reasoning": map[string]string{"effort": grant.ReasoningEffort}, "input": "test"})
	require.NoError(t, err)
	step, err := f.runs.ReserveModelStep(context.Background(), f.owner, grant.GrantID, grant.Token, grant.ClientInstanceID, "unfinished", modelRequest, 100)
	require.NoError(t, err)
	require.NoError(t, f.runs.BeginModelSend(context.Background(), f.owner, grant.GrantID, grant.Token, grant.ClientInstanceID, step.ID))
	require.NoError(t, f.runs.FinishModelStep(context.Background(), f.owner, step.ID, []byte(`{"status":"completed","output":[]}`), false, "completed", 10))
	raw, err := common.Marshal(dto.TeamRoleResult{SchemaVersion: 1, TaskID: task.ID, RoleKey: "assistant", ContractVersion: model.TeamRoleContractVersion, InputSnapshotID: run.InputSnapshotID, ActivityKind: "discovery", Outcome: "delivered", Summary: "must not publish"})
	require.NoError(t, err)
	_, err = f.runs.SubmitRoleResult(context.Background(), f.owner, run.ID, TeamRoleSubmitRequest{GrantID: grant.GrantID, GrantToken: grant.Token, ClientInstanceID: run.ClientInstanceID, ModelStepID: step.ID, Result: raw})
	requireTeamContextError(t, err, "team_role_terminal_required")
	current, err := f.runs.Read(context.Background(), f.owner, run.ID)
	require.NoError(t, err)
	assert.Equal(t, "paused", current.State)
	assert.Equal(t, run.AssistantReply, current.AssistantReply)
	f.assertPrimaryUnchanged(t)
}

func TestTeamAssistantSideWriteOverlapWaitsWithoutBlockingReads(t *testing.T) {
	f := newTeamWorkstreamFixture(t)
	ctx := context.Background()
	run, task, _ := startAssistantSideTask(t, f, "conflicting-write", &dto.TeamAssistantWork{AllowedTools: []string{"apply_patch"}, WritePaths: []string{"src/file.go"}})
	_, err := f.runs.PrepareRoleBundleFromPlan(ctx, f.owner, run.ID, task.ID, "fixture-quote", time.Now().Unix()+120)
	require.NoError(t, err)
	_, err = f.runs.IssueGrant(ctx, f.owner, run.ID, task.ID, run.ClientInstanceID)
	requireTeamContextError(t, err, "team_workspace_write_busy")
	readRun, readTask, _ := startAssistantSideTask(t, f, "read-while-writing", nil)
	grantAssistantSideTask(t, f, readRun, readTask)
	f.assertPrimaryUnchanged(t)
}

func TestTeamAssistantSidePartialIterationKeepsOriginalRequestAndResumes(t *testing.T) {
	for _, reason := range []string{"remaining_work", "test_not_run", "source_stopped"} {
		t.Run(reason, func(t *testing.T) {
			f := newTeamWorkstreamFixture(t)
			ctx := context.Background()
			run, task, _ := startAssistantSideTask(t, f, "partial", nil)
			grant := grantAssistantSideTask(t, f, run, task)
			result := dto.TeamRoleResult{SchemaVersion: 1, TaskID: task.ID, RoleKey: "assistant", ContractVersion: model.TeamRoleContractVersion, InputSnapshotID: run.InputSnapshotID, ActivityKind: "discovery", Outcome: "delivered", Summary: "Part of the report is ready; inspect the remaining section.", NextRecipient: "assistant"}
			if reason == "remaining_work" {
				result.RemainingWork = []dto.TeamRoleRemainingWork{{Description: "inspect remaining section", ResponsibilityKind: "input_missing", NextAction: "read missing section"}}
			}
			if reason == "test_not_run" {
				result.TestResults = []dto.TeamRoleTestResult{{AcceptanceID: "assistant-side:complete", Status: "not_run", Reason: "verification pending"}}
			}
			raw, err := common.Marshal(result)
			require.NoError(t, err)
			step := teamCompletedJSONStep(t, f.runs, f.owner, grant, "partial-reply", raw)
			if reason == "source_stopped" {
				require.NoError(t, f.runs.Cancel(ctx, f.owner, f.parent.ID))
			}
			request := TeamRoleSubmitRequest{GrantID: grant.GrantID, GrantToken: grant.Token, ClientInstanceID: run.ClientInstanceID, ModelStepID: step.ID, Result: raw}
			_, err = f.runs.SubmitRoleResult(ctx, f.owner, run.ID, request)
			require.NoError(t, err)
			current, err := f.runs.Read(ctx, f.owner, run.ID)
			require.NoError(t, err)
			assert.Equal(t, result.Summary, string(current.AssistantReply))
			if reason == "source_stopped" {
				assert.Equal(t, "needs_rebase", current.State)
				return
			}
			assert.Equal(t, "running", current.State)
			var previous model.TeamTask
			require.NoError(t, f.runs.DB.Where("id = ?", task.ID).First(&previous).Error)
			assert.Equal(t, "handed_off", previous.State)
			var next model.TeamTask
			require.NoError(t, f.runs.DB.Where("run_id = ? AND state = ?", run.ID, "ready").First(&next).Error)
			bundle, err := f.runs.PrepareRoleBundleFromPlan(ctx, f.owner, run.ID, next.ID, "next-quote", time.Now().Unix()+120)
			require.NoError(t, err)
			var original, prior string
			for _, input := range bundle.Inputs {
				if input.Key == "requirements" {
					original = input.Body
				}
				if input.Key == "previous_assistant_result" {
					prior = input.Body
				}
			}
			assert.Contains(t, original, "write a short release note")
			assert.Contains(t, prior, result.Summary)
			_, err = f.runs.IssueGrant(ctx, f.owner, run.ID, next.ID, run.ClientInstanceID)
			require.NoError(t, err)
			_, err = f.runs.SubmitRoleResult(ctx, f.owner, run.ID, request)
			require.NoError(t, err)
			var count int64
			require.NoError(t, f.runs.DB.Model(&model.TeamTask{}).Where("run_id = ?", run.ID).Count(&count).Error)
			assert.EqualValues(t, 2, count)
			f.assertPrimaryUnchanged(t)
		})
	}
}
