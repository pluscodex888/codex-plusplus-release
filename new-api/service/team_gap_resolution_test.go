package service

import (
	"context"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func openTeamGapFixture(t *testing.T) (TeamRunService, TeamContextService, TeamOwner, string, model.TeamGap) {
	t.Helper()
	s, contexts, owner, e, receipt := teamRunFixture(t)
	run, _ := startTeamRun(t, s, owner, receipt)
	acceptTeamPlan(t, s, contexts, owner, e, receipt, run)
	var task model.TeamTask
	require.NoError(t, s.DB.Where("run_id = ? AND task_key = ?", run.RunID, "code").First(&task).Error)
	current, err := s.Read(context.Background(), owner, run.RunID)
	require.NoError(t, err)
	require.NoError(t, registerTeamGap(s.DB, *current, task, TeamRegisteredGap{GapKey: "input:source_code", Kind: "input_missing", MissingItem: "source_code", Impact: "implementation needs source", ResolutionOwner: task.RoleKey, NextAction: "load the actual source", ResumeCondition: "source loaded and independent repair accepted"}, time.Now().Unix()))
	require.NoError(t, s.DB.Model(&task).Updates(map[string]any{"state": "blocked", "next_action": "obtain_role_inputs"}).Error)
	var gap model.TeamGap
	require.NoError(t, s.DB.Where("task_id = ?", task.ID).First(&gap).Error)
	return s, contexts, owner, run.RunID, gap
}

func TestTeamGapRepairRequiresIndependentAcceptanceAndCannotCrossOwner(t *testing.T) {
	ctx := context.Background()
	s, contexts, owner, runID, gap := openTeamGapFixture(t)
	_, err := s.ReplanForOpenGaps(ctx, TeamOwner{UserID: 99, AnswerUserID: "foreign"}, runID)
	require.Error(t, err)
	transition, err := s.ReplanForOpenGaps(ctx, owner, runID)
	require.NoError(t, err)
	require.Equal(t, "awaiting_quiescence", transition.State)
	require.NoError(t, s.ReconcileQuiescence(ctx, owner, runID, "client1"))
	run, err := s.Read(ctx, owner, runID)
	require.NoError(t, err)
	plan := simpleTeamPlan(run.InputSnapshotID)
	_, err = s.ProposePlan(ctx, owner, runID, run.Version, plan)
	requireTeamContextError(t, err, "team_gap_assignment_missing")
	plan.Tasks[1].ResolvesGapIDs = []string{gap.ID}
	_, err = s.ProposePlan(ctx, owner, runID, run.Version, plan)
	requireTeamContextError(t, err, "team_gap_assignment_invalid")
	plan.Tasks[1].ResolvesGapIDs = nil
	plan.Tasks[0].ResolvesGapIDs = []string{gap.ID}
	candidate, err := s.ProposePlan(ctx, owner, runID, run.Version, plan)
	require.NoError(t, err)
	commitTeamRoleCandidate(t, s, contexts, owner, candidate)
	var code, test model.TeamTask
	require.NoError(t, s.DB.Where("run_id = ? AND plan_version = ? AND task_key = ?", runID, run.Version, "code").First(&code).Error)
	require.NoError(t, s.DB.Where("run_id = ? AND plan_version = ? AND task_key = ?", runID, run.Version, "test").First(&test).Error)
	freezeTeamTestBundle(t, s, owner, code)
	grant, err := s.IssueGrant(ctx, owner, runID, code.ID, "client1")
	require.NoError(t, err)
	op := teamRecordedTestOperation(t, s, owner, grant, "repair-self-test")
	commitTeamRoleCandidate(t, s, contexts, owner, completeTeamRoleFixture(t, s, owner, grant, op, "repair-report"))
	require.NoError(t, s.DB.First(&gap, "id = ?", gap.ID).Error)
	require.Equal(t, "open", gap.State, "client ACK cannot close the gap")
	require.Equal(t, code.ID, gap.ResolutionTaskID)
	freezeTeamTestBundle(t, s, owner, test)
	reviewer, err := s.IssueGrant(ctx, owner, runID, test.ID, "client1")
	require.NoError(t, err)
	independent := teamRecordedTestOperation(t, s, owner, reviewer, "repair-independent-test")
	reviewTeamRoleFixture(t, s, owner, reviewer, code.ID, independent.ID, "repair-review")
	require.NoError(t, s.DB.First(&gap, "id = ?", gap.ID).Error)
	require.Equal(t, "resolved", gap.State)
	require.NotEmpty(t, gap.ResolutionAcceptanceID)
	require.Positive(t, gap.ResolvedAt)
}

func TestTeamGapRepeatedUnchangedCauseDoesNotLoopOrAbandonProject(t *testing.T) {
	ctx := context.Background()
	s, contexts, owner, runID, gap := openTeamGapFixture(t)
	_, err := s.ReplanForOpenGaps(ctx, owner, runID)
	require.NoError(t, err)
	require.NoError(t, s.ReconcileQuiescence(ctx, owner, runID, "client1"))
	run, err := s.Read(ctx, owner, runID)
	require.NoError(t, err)
	plan := simpleTeamPlan(run.InputSnapshotID)
	plan.Tasks[0].ResolvesGapIDs = []string{gap.ID}
	plan.Tasks[0].Goal = "renamed goal cannot reset the unchanged cause"
	candidate, err := s.ProposePlan(ctx, owner, runID, run.Version, plan)
	require.NoError(t, err)
	commitTeamRoleCandidate(t, s, contexts, owner, candidate)
	active, err := s.ReplanForOpenGaps(ctx, owner, runID)
	require.NoError(t, err)
	require.Equal(t, "resolution_in_progress", active.Reason)
	require.NoError(t, s.DB.Model(&model.TeamTask{}).Where("run_id = ? AND plan_version = ? AND task_key = ?", runID, run.Version, "code").Update("state", "blocked").Error)
	paused, err := s.ReplanForOpenGaps(ctx, owner, runID)
	require.NoError(t, err)
	require.Equal(t, "awaiting_user", paused.State)
	require.Equal(t, "gap_requires_new_evidence_or_budget", paused.Reason)
	var n int64
	require.NoError(t, s.DB.Model(&model.TeamCoordinatorTransition{}).Where("run_id = ?", runID).Count(&n).Error)
	require.EqualValues(t, 1, n)
	var project model.TeamProject
	require.NoError(t, s.DB.First(&project, "id = ?", run.ProjectID).Error)
	require.Equal(t, runID, project.ActiveRunID)
}

func TestTeamGapFailedReviewCreatesAssignedObligation(t *testing.T) {
	ctx := context.Background()
	s, contexts, owner, e, r := teamRunFixture(t)
	run, _ := startTeamRun(t, s, owner, r)
	acceptTeamPlan(t, s, contexts, owner, e, r, run)
	var code, test model.TeamTask
	require.NoError(t, s.DB.Where("run_id = ? AND task_key = ?", run.RunID, "code").First(&code).Error)
	require.NoError(t, s.DB.Where("run_id = ? AND task_key = ?", run.RunID, "test").First(&test).Error)
	grant, err := s.IssueGrant(ctx, owner, run.RunID, code.ID, "client1")
	require.NoError(t, err)
	self := teamRecordedTestOperation(t, s, owner, grant, "code-self-test")
	commitTeamRoleCandidate(t, s, contexts, owner, completeTeamRoleFixture(t, s, owner, grant, self, "code-delivery"))
	freezeTeamTestBundle(t, s, owner, test)
	reviewer, err := s.IssueGrant(ctx, owner, run.RunID, test.ID, "client1")
	require.NoError(t, err)
	op, err := s.AdmitToolOperation(ctx, owner, reviewer.GrantID, reviewer.Token, "client1", "test-failed", "exec", []byte(`{"command":"actual test"}`))
	require.NoError(t, err)
	require.NoError(t, s.RecordToolResult(ctx, owner, op.ID, "client1", []byte(`{"exit_code":1,"test_outcome":"fail","acceptance_ids":["accept1"],"stdout":"regression failure"}`), "failed"))
	var submission model.TeamRoleSubmission
	require.NoError(t, s.DB.Where("task_id = ?", code.ID).First(&submission).Error)
	body, err := common.Marshal(TeamReviewDecision{SubmissionID: submission.ID, ResultDigest: submission.ResultDigest, Decision: "needs_revision", EvidenceRefs: []string{"operation:" + op.ID}, Reason: "actual regression failed"})
	require.NoError(t, err)
	step := teamCompletedJSONStep(t, s, owner, reviewer, "failure-review", body)
	require.NoError(t, s.AcceptRoleReview(ctx, owner, run.RunID, test.ID, step.ID, body))
	var gap model.TeamGap
	require.NoError(t, s.DB.Where("task_id = ?", code.ID).First(&gap).Error)
	require.Equal(t, "acceptance_failed", gap.Kind)
	require.Equal(t, "main_program", gap.ResolutionOwner)
	require.Equal(t, "assistant", gap.CoordinatorRole)
	require.Equal(t, "open", gap.State)
	_, err = s.ReplanForOpenGaps(ctx, owner, run.RunID)
	require.NoError(t, err)
}
