package service

import (
	"context"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func teamArtAcceptancePlan(staged bool) dto.TeamPlan {
	plan := dto.TeamPlan{Version: 1, Action: "create", Summary: "visual specification, image generation, slicing and integration"}
	for _, task := range []struct {
		key, role string
		deps      []string
	}{
		{"spec", model.TeamRoleLeadArt, nil},
		{"image", model.TeamRoleArt, []string{"spec"}},
		{"slices", model.TeamRoleLeadArt, []string{"spec", "image"}},
		{"code", model.TeamRoleMainProgram, []string{"slices"}},
	} {
		plan.Tasks = append(plan.Tasks, dto.TeamPlannedTask{TaskKey: task.key, RoleKey: task.role, Dependencies: task.deps})
	}
	if staged {
		for _, source := range []string{"spec", "image", "slices", "code"} {
			plan.Tasks = append(plan.Tasks, dto.TeamPlannedTask{TaskKey: "review-" + source, RoleKey: model.TeamRoleRegressionTesting, Dependencies: []string{source}})
		}
		plan.Tasks = append(plan.Tasks, dto.TeamPlannedTask{TaskKey: "final", RoleKey: model.TeamRoleAssistant, ActivityKind: "handoff", Dependencies: []string{"review-spec", "review-image", "review-slices", "review-code"}})
	} else {
		plan.Tasks = append(plan.Tasks,
			dto.TeamPlannedTask{TaskKey: "review-all", RoleKey: model.TeamRoleRegressionTesting, Dependencies: []string{"spec", "image", "slices", "code"}},
			dto.TeamPlannedTask{TaskKey: "final", RoleKey: model.TeamRoleAssistant, ActivityKind: "handoff", Dependencies: []string{"review-all"}})
	}
	return plan
}

func TestTeamPlanAcceptanceRejectsReviewThatWaitsForItsOwnConsumer(t *testing.T) {
	for _, kind := range []string{"lead-art-image-slices", "ordinary-code-chain"} {
		t.Run(kind, func(t *testing.T) {
			plan := teamArtAcceptancePlan(false)
			if kind == "ordinary-code-chain" {
				for i := 0; i < 4; i++ {
					plan.Tasks[i].RoleKey = model.TeamRoleMainProgram
				}
			}
			requireTeamContextError(t, ValidateTeamPlanClosure(plan), "team_plan_acceptance_deadlock")
		})
	}
}

func TestTeamPlanAcceptanceAllowsStagedAndParallelReviews(t *testing.T) {
	t.Run("separate review before each consumer", func(t *testing.T) {
		plan := teamArtAcceptancePlan(true)
		require.NoError(t, ValidateTeamPlanClosure(plan))
		for i, j := 0, len(plan.Tasks)-1; i < j; i, j = i+1, j-1 {
			plan.Tasks[i], plan.Tasks[j] = plan.Tasks[j], plan.Tasks[i]
		}
		require.NoError(t, ValidateTeamPlanClosure(plan), "wire order must not change graph reachability")
	})
	t.Run("independent producers may share a reviewer", func(t *testing.T) {
		plan := teamArtAcceptancePlan(false)
		for i := 0; i < 4; i++ {
			plan.Tasks[i].Dependencies = nil
		}
		require.NoError(t, ValidateTeamPlanClosure(plan))
	})
}

func TestTeamPlannerStoredAcceptanceDeadlockDoesNotCreateTasksOrHandoff(t *testing.T) {
	s, runs, owner, attempt := plannerFixture(t)
	ctx := context.Background()
	claimed, err := s.Claim(ctx, attempt)
	require.NoError(t, err)
	require.True(t, claimed)
	require.NoError(t, s.Reserve(ctx, *attempt, 500))
	require.NoError(t, s.BeginSend(ctx, *attempt, "responses", "acceptance-test-wire"))
	plan := teamArtAcceptancePlan(false)
	run, err := runs.Read(ctx, owner, attempt.RunID)
	require.NoError(t, err)
	for i := range plan.Tasks {
		task := &plan.Tasks[i]
		if i < 4 {
			task.RoleKey = model.TeamRoleMainProgram
		}
		task.Goal, task.MaxModelSteps = "implement or independently verify the assigned output", 1
		task.AcceptanceCriteria = []string{"record the actual assigned output"}
		task.InputRefs = []string{"context:" + run.InputSnapshotID}
	}
	var snapshot model.TeamExecutionSnapshot
	require.NoError(t, s.DB.First(&snapshot, run.ConfigSnapshotID).Error)
	var config model.TeamExecutionConfig
	require.NoError(t, common.UnmarshalJsonStr(snapshot.ConfigJSON, &config))
	receipt, err := (TeamContextService{DB: s.DB}).Read(ctx, owner, run.InputSnapshotID)
	require.NoError(t, err)
	var envelope dto.TeamContextEnvelope
	require.NoError(t, common.Unmarshal([]byte(receipt.EnvelopeJSON), &envelope))
	require.NoError(t, ValidateTeamPlan(plan, config, envelope, receipt.ID, 7), "the plan has valid roles, context, DAG and budget; only its acceptance waits are invalid")
	body, err := common.Marshal(plan)
	require.NoError(t, err)
	response, err := common.Marshal(map[string]any{"status": "completed", "output": []any{map[string]any{"type": "message", "role": "assistant", "status": "completed", "content": []any{map[string]any{"type": "output_text", "text": string(body)}}}}})
	require.NoError(t, err)
	require.NoError(t, s.Finish(ctx, *attempt, response, true, true, 120))
	requireTeamContextError(t, s.ProposeStored(ctx, owner, *attempt), "team_plan_acceptance_deadlock")
	var tasks, candidates int64
	require.NoError(t, s.DB.Model(&model.TeamTask{}).Where("run_id = ?", attempt.RunID).Count(&tasks).Error)
	require.NoError(t, s.DB.Model(&model.TeamHandoffCandidate{}).Where("run_id = ?", attempt.RunID).Count(&candidates).Error)
	require.Zero(t, tasks)
	require.Zero(t, candidates)
	run, err = runs.Read(ctx, owner, attempt.RunID)
	require.NoError(t, err)
	require.EqualValues(t, 120, run.SettledQuota, "rejecting a plan must not erase the planner's actual charge")
}

func TestTeamReviewWakeupAfterOtherDependencyAcceptance(t *testing.T) {
	s, _, owner, _, receipt := teamRunFixture(t)
	acceptedRun, _ := startTeamRun(t, s, owner, receipt)
	run, err := s.Read(context.Background(), owner, acceptedRun.RunID)
	require.NoError(t, err)
	// P was delivered first. A separate reviewer has just accepted T0. T1
	// must now be able to review P; it must not wait for P to be accepted by
	// itself. This event order exercises the semantic-acceptance wakeup.
	rows := []model.TeamTask{
		{ID: "source-p", RoleKey: model.TeamRoleMainProgram, AcceptanceOwner: model.TeamRoleRegressionTesting, State: "handed_off"},
		{ID: "source-t0", RoleKey: model.TeamRoleRegressionTesting, AcceptanceOwner: model.TeamRoleAssistant, State: "succeeded"},
		{ID: "review-t1", RoleKey: model.TeamRoleRegressionTesting, State: "pending"},
		{ID: "normal-consumer", RoleKey: model.TeamRoleLeadArt, State: "pending"},
		{ID: "foreign-reviewer", RoleKey: model.TeamRoleAssistant, State: "pending"},
	}
	for i := range rows {
		rows[i].RunID, rows[i].PlanVersion, rows[i].TaskKey = run.ID, run.Version, rows[i].ID
	}
	require.NoError(t, s.DB.Create(&rows).Error)
	for _, id := range []string{"review-t1", "normal-consumer", "foreign-reviewer"} {
		require.NoError(t, s.DB.Create(&[]model.TeamTaskDependency{{RunID: run.ID, TaskID: id, DependsOnID: "source-p"}, {RunID: run.ID, TaskID: id, DependsOnID: "source-t0"}}).Error)
	}
	require.NoError(t, readyTeamAcceptedDependents(s.DB, *run))
	for _, expected := range []struct{ id, state string }{{"review-t1", "ready"}, {"normal-consumer", "pending"}, {"foreign-reviewer", "pending"}, {"source-p", "handed_off"}} {
		var row model.TeamTask
		require.NoError(t, s.DB.First(&row, "id = ?", expected.id).Error)
		require.Equal(t, expected.state, row.State, expected.id)
	}
	// A known failed source still blocks every consumer, including its reviewer.
	require.NoError(t, s.DB.Model(&model.TeamTask{}).Where("id = ?", "review-t1").Update("state", "pending").Error)
	require.NoError(t, s.DB.Model(&model.TeamTask{}).Where("id = ?", "source-t0").Update("state", "failed").Error)
	require.NoError(t, readyTeamAcceptedDependents(s.DB, *run))
	var review model.TeamTask
	require.NoError(t, s.DB.First(&review, "id = ?", "review-t1").Error)
	require.Equal(t, "pending", review.State)
}
