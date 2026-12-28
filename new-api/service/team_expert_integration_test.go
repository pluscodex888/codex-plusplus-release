package service

import (
	"context"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func expertIntegrationPlan(f expertRuntimeFixture) dto.TeamPlan {
	ref := "issue:" + f.issue.ID
	return dto.TeamPlan{Version: 1, Action: "replan", Summary: "Diagnose the persisted fault; subsequent implementation still needs independent verification", Tasks: []dto.TeamPlannedTask{{
		TaskKey: "diagnose", RoleKey: model.TeamRoleTechnicalExpert, Goal: "Explain the actual failure", ActivityKind: "discovery", EscalationIssueID: f.issue.ID, EscalationReason: "repeated_failure",
		InputRefs: []string{ref}, InputBindings: []dto.TeamPlannedInputBinding{{Key: "escalation_evidence", Ref: ref}}, AcceptanceCriteria: []string{"Distinguish proven cause from remaining unknowns"}, MaxModelSteps: 1,
	}}}
}

func TestTeamExpertIntegrationPlanAndBundleLoadOwnedEvidence(t *testing.T) {
	f := newExpertRuntimeFixture(t, "请定位这个 BUG")
	ctx := context.Background()
	plan := expertIntegrationPlan(f)
	refs, err := f.s.validatedExpertPlanRefs(ctx, f.owner, f.run, plan)
	require.NoError(t, err)
	require.True(t, refs["issue:"+f.issue.ID])
	config := model.TeamExecutionConfig{Roles: []model.TeamExecutionRole{{RoleKey: model.TeamRoleTechnicalExpert, EffectiveModel: "gpt-6-astra", ActivationMode: "on_escalation"}}}
	envelope := dto.TeamContextEnvelope{ToolsCapabilities: []byte(`{"tools":[]}`)}
	requireTeamContextError(t, ValidateTeamPlan(plan, config, envelope, f.run.InputSnapshotID, 3), "team_plan_invalid")
	require.NoError(t, validateTeamPlanWithIssueRefs(plan, config, envelope, f.run.InputSnapshotID, 3, refs))
	_, err = f.s.validatedExpertPlanRefs(ctx, TeamOwner{UserID: 2, AnswerUserID: "other"}, f.run, plan)
	require.Error(t, err)
	otherProject := f.run
	otherProject.ProjectID = "other-project"
	_, err = f.s.validatedExpertPlanRefs(ctx, f.owner, otherProject, plan)
	requireTeamContextError(t, err, "team_issue_conflict")
	spec, err := common.Marshal(plan.Tasks[0])
	require.NoError(t, err)
	task := model.TeamTask{ID: common.GetUUID(), RunID: f.run.ID, TaskKey: "diagnose", PlanVersion: f.run.Version, RoleKey: model.TeamRoleTechnicalExpert, Model: "gpt-6-astra", ReasoningEffort: "xhigh", Specification: model.TeamDocument(spec), State: "ready", Version: 1, WorkerEpoch: f.run.WorkerEpoch, MaxModelSteps: 1, NextAction: "read_only_diagnosis"}
	require.NoError(t, f.s.DB.Create(&task).Error)
	bundle, err := f.s.PrepareRoleBundleFromPlan(ctx, f.owner, f.run.ID, task.ID, f.quote.ID, time.Now().Unix()+300)
	require.NoError(t, err)
	require.True(t, bundle.Ready)
	require.Len(t, bundle.Inputs, 1)
	expected, err := f.s.ReadExpertIssueInput(ctx, f.owner, f.issue.ID)
	require.NoError(t, err)
	require.Equal(t, *expected, bundle.Inputs[0], "factory must copy the complete immutable operation evidence, not an assistant summary")
	require.Contains(t, bundle.Inputs[0].Body, f.issue.InitialEvidenceID)
	require.NoError(t, f.s.DB.Model(&model.TeamIssue{}).Where("id = ?", f.issue.ID).Update("project_id", "foreign-project").Error)
	_, err = f.s.PrepareRoleBundleFromPlan(ctx, f.owner, f.run.ID, task.ID, f.quote.ID, time.Now().Unix()+300)
	requireTeamContextError(t, err, "team_issue_conflict")
}

func TestTeamExpertIntegrationRejectsWrongIssueBindingAndFeedbackTurn(t *testing.T) {
	f := newExpertRuntimeFixture(t, "这个问题一直没修好，请专家解决")
	for name, mutate := range map[string]func(*dto.TeamPlannedTask){
		"write escalation":     func(task *dto.TeamPlannedTask) { task.WritePaths = []string{"src"} },
		"missing issue":        func(task *dto.TeamPlannedTask) { task.EscalationIssueID = "" },
		"wrong semantic input": func(task *dto.TeamPlannedTask) { task.InputBindings[0].Key = "source_code" },
		"foreign issue ref": func(task *dto.TeamPlannedTask) {
			task.InputRefs[0] = "issue:foreign"
			task.InputBindings[0].Ref = "issue:foreign"
		},
		"other role": func(task *dto.TeamPlannedTask) { task.RoleKey = model.TeamRoleMainProgram },
		"stale user feedback": func(task *dto.TeamPlannedTask) {
			task.EscalationFeedback = []dto.TeamEscalationFeedback{{TurnID: "stale-turn", TargetIssueID: f.issue.ID}}
		},
	} {
		t.Run(name, func(t *testing.T) {
			plan := expertIntegrationPlan(f)
			mutate(&plan.Tasks[0])
			_, err := f.s.validatedExpertPlanRefs(context.Background(), f.owner, f.run, plan)
			require.Error(t, err)
		})
	}
}

func TestTeamExpertIntegrationPlannerCarriesActualIssueAndCurrentUserText(t *testing.T) {
	f := newExpertRuntimeFixture(t, "用户当前的要求，请专家解决")
	f.attempt(t, 1, "repair", nil, false)
	require.NoError(t, f.s.DB.AutoMigrate(&model.TeamPlannerAttempt{}))
	// Fixture for the coordinator's planning state after an actual tool failure.
	require.NoError(t, f.s.DB.Model(&model.TeamRun{}).Where("id = ?", f.run.ID).Update("state", "planning").Error)
	attempt, _, err := (TeamPlannerService{DB: f.s.DB}).Prepare(context.Background(), f.owner, f.run.ID, "actual-issue-plan")
	require.NoError(t, err)
	var request struct {
		Instructions string `json:"instructions"`
		Input        []struct {
			Content string `json:"content"`
		} `json:"input"`
	}
	require.NoError(t, common.Unmarshal([]byte(attempt.RequestJSON), &request))
	var view struct {
		Issues []TeamProjectIssueProjection `json:"project_issues"`
		TurnID string                       `json:"current_turn_id"`
		Text   string                       `json:"current_user_text"`
	}
	require.Len(t, request.Input, 1)
	require.NoError(t, common.Unmarshal([]byte(request.Input[0].Content), &view))
	require.Len(t, view.Issues, 1)
	require.Equal(t, f.issue.ID, view.Issues[0].IssueID)
	require.Equal(t, 1, view.Issues[0].ValidFailedAttempts)
	require.Equal(t, f.run.LatestTurnID, view.TurnID)
	require.Equal(t, "用户当前的要求，请专家解决", view.Text)
	require.Contains(t, request.Instructions, "escalation_feedback")
}
