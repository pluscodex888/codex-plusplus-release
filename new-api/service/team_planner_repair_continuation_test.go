package service

import (
	"context"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func rejectedContinuationPlannerFixture(t *testing.T) (TeamPlannerService, contextOutputFixture, model.TeamContextContinuation, *model.TeamPlannerAttempt) {
	t.Helper()
	f, _, _, row := committedContinuationFixture(t)
	ctx := context.Background()
	require.NoError(t, f.s.ReconcileQuiescence(ctx, f.owner, row.RunID, "client1"))
	run, err := f.s.Read(ctx, f.owner, row.RunID)
	require.NoError(t, err)
	var source model.TeamTask
	require.NoError(t, f.s.DB.First(&source, "id = ?", f.task.ID).Error)
	dispatch := model.TeamDispatchRecord{ID: "historical-delivery", RunID: row.RunID, TaskID: source.ID, OwnerKey: run.OwnerKey, UserID: run.UserID, AnswerUserID: run.AnswerUserID, SessionID: run.SessionID, WorkspaceEpoch: run.WorkspaceEpoch, RunVersion: source.PlanVersion, WorkerEpoch: source.WorkerEpoch, TaskRevision: source.Version - 1, State: TeamDispatchSent}
	require.NoError(t, f.s.DB.Create(&dispatch).Error)
	require.NoError(t, f.s.DB.Model(&model.TeamGrant{}).Where("run_id = ? AND task_id = ?", row.RunID, source.ID).Update("dispatch_id", dispatch.ID).Error)
	// R66 froze its obligation while blocked; the committed registry ACK then
	// closed that gap before Prepare recorded the handed_off progress.
	obligations, err := readTeamContinuationObligations(row)
	require.NoError(t, err)
	for i := range obligations {
		if obligations[i].TaskID == source.ID {
			obligations[i].TaskState = "blocked"
		}
	}
	obligationJSON, err := common.Marshal(obligations)
	require.NoError(t, err)
	row.ObligationsJSON = model.TeamDocument(obligationJSON)
	require.NoError(t, f.s.DB.Model(&model.TeamContextContinuation{}).Where("id = ?", row.ID).Update("obligations_json", row.ObligationsJSON).Error)
	require.NoError(t, f.s.DB.AutoMigrate(&model.TeamPlannerAttempt{}))
	s := TeamPlannerService{DB: f.s.DB}
	parent, _, err := s.Prepare(ctx, f.owner, row.RunID, "continuation-repair-test")
	require.NoError(t, err)
	claimed, err := s.Claim(ctx, parent)
	require.NoError(t, err)
	require.True(t, claimed)
	require.NoError(t, s.Reserve(ctx, *parent, 500))
	require.NoError(t, s.BeginSend(ctx, *parent, "responses", "continuation-repair-wire"))
	plan := continuationTestPlan(t, f, row)
	plan.Tasks[0].AcceptanceCriteria = append(plan.Tasks[0].AcceptanceCriteria, "extra criterion without its ID")
	body, err := common.Marshal(plan)
	require.NoError(t, err)
	require.NoError(t, s.Finish(ctx, *parent, plannerSchemaResponse(t, string(body)), true, true, 120))
	cause := s.ProposeStored(ctx, f.owner, *parent)
	// This legacy continuation fixture also lacks the planner's newer closure
	// contract, so that earlier validation reports plan_incomplete first.
	requireTeamContextError(t, cause, "team_plan_incomplete")
	require.NoError(t, s.Reject(ctx, *parent, cause))
	return s, f, row, parent
}

func TestTeamPlannerContinuationRepairPreservesCommittedWork(t *testing.T) {
	s, f, row, parent := rejectedContinuationPlannerFixture(t)
	ctx := context.Background()
	history := func() map[string]string {
		result := map[string]string{}
		for _, table := range []string{"team_tasks", "team_grants", "team_tool_operations", "team_handoff_candidates", "team_dispatch_records", "team_role_submissions", "team_role_bundle_records", "team_context_continuations"} {
			var rows []map[string]any
			require.NoError(t, s.DB.Table(table).Where("run_id = ?", row.RunID).Order("id").Find(&rows).Error)
			body, err := common.Marshal(rows)
			require.NoError(t, err)
			result[table] = string(body)
		}
		return result
	}
	before := history()
	var original model.TeamModelStep
	require.NoError(t, s.DB.First(&original, "id = ?", parent.ID).Error)
	repair, step, err := s.PrepareRepair(ctx, f.owner, *parent)
	require.NoError(t, err)
	require.Equal(t, "prepared", step.State)
	require.Equal(t, row.RunID, repair.RunID)
	require.Equal(t, parent.ID, repair.ParentAttemptID)
	require.Equal(t, 1, repair.RepairGeneration)
	require.Contains(t, string(repair.RequestJSON), "acceptance_id_count_must_match_criteria")
	require.Contains(t, string(repair.RequestJSON), row.ID)
	again, _, err := s.PrepareRepair(ctx, f.owner, *parent)
	require.NoError(t, err)
	require.Equal(t, repair.ID, again.ID)
	require.Equal(t, before, history())
	var unchanged model.TeamModelStep
	require.NoError(t, s.DB.First(&unchanged, "id = ?", parent.ID).Error)
	require.Equal(t, original, unchanged)
	_, _, err = s.PrepareRepair(ctx, f.owner, *repair)
	requireTeamContextError(t, err, "team_planner_repair_denied")
}

func TestTeamPlannerContinuationRepairRejectsChangedHistory(t *testing.T) {
	for _, change := range []string{"continuation_accepted", "registry", "source_spec", "source_state", "source_result", "submission_state", "submission_body", "bundle", "grant", "unknown_tool", "dispatch", "dispatch_owner", "dispatch_lease", "dispatch_grant", "turn_input", "pending_handoff", "new_task", "budget", "cancel"} {
		t.Run(change, func(t *testing.T) {
			s, f, row, parent := rejectedContinuationPlannerFixture(t)
			db := s.DB
			var err error
			switch change {
			case "continuation_accepted":
				err = db.Model(&model.TeamContextContinuation{}).Where("id = ?", row.ID).Update("state", "accepted").Error
			case "registry":
				err = db.Model(&model.TeamContextContinuation{}).Where("id = ?", row.ID).Update("registry_digest", TeamBytesDigest([]byte("changed"))).Error
			case "source_spec":
				err = db.Model(&model.TeamTask{}).Where("id = ?", f.task.ID).Update("specification", `{}`).Error
			case "source_state":
				err = db.Model(&model.TeamTask{}).Where("id = ?", f.task.ID).Update("state", "succeeded").Error
			case "source_result":
				err = db.Model(&model.TeamTask{}).Where("id = ?", f.task.ID).Update("result_digest", "changed").Error
			case "submission_state":
				err = db.Model(&model.TeamRoleSubmission{}).Where("task_id = ?", f.task.ID).Update("state", "accepted").Error
			case "submission_body":
				err = db.Model(&model.TeamRoleSubmission{}).Where("task_id = ?", f.task.ID).Update("result_json", `{}`).Error
			case "bundle":
				err = db.Model(&model.TeamRoleBundleRecord{}).Where("task_id = ?", f.task.ID).Update("content", `{}`).Error
			case "grant":
				err = db.Create(&model.TeamGrant{ID: "new-active", RunID: row.RunID, TokenHash: "new-active", State: "active"}).Error
			case "unknown_tool":
				err = db.Create(&model.TeamToolOperation{ID: "new-tool", RunID: row.RunID, OperationKey: "new-tool", State: "unknown"}).Error
			case "dispatch":
				err = db.Create(&model.TeamDispatchRecord{ID: "new-dispatch", RunID: row.RunID, State: TeamDispatchSent}).Error
			case "dispatch_owner":
				err = db.Model(&model.TeamDispatchRecord{}).Where("id = ?", "historical-delivery").Update("owner_key", "another-owner").Error
			case "dispatch_lease":
				err = db.Model(&model.TeamDispatchRecord{}).Where("id = ?", "historical-delivery").Update("state", TeamDispatchLeased).Error
			case "dispatch_grant":
				err = db.Model(&model.TeamGrant{}).Where("run_id = ?", row.RunID).Update("dispatch_id", "missing").Error
			case "turn_input":
				err = db.Model(&model.TeamRunTurn{}).Where("id = ?", parent.TurnID).Update("input_json", `"changed user intent"`).Error
			case "pending_handoff":
				err = db.Create(&model.TeamHandoffCandidate{ID: "new-handoff", RunID: row.RunID, State: "pending"}).Error
			case "new_task":
				err = db.Create(&model.TeamTask{ID: "new-task", RunID: row.RunID, TaskKey: "new-task", PlanVersion: parent.RunVersion, State: "pending"}).Error
			case "budget":
				err = db.Model(&model.TeamRun{}).Where("id = ?", row.RunID).Update("max_cost_quota", 120).Error
			case "cancel":
				err = db.Model(&model.TeamRun{}).Where("id = ?", row.RunID).Update("state", "cancel_requested").Error
			}
			require.NoError(t, err)
			_, _, err = s.PrepareRepair(context.Background(), f.owner, *parent)
			require.Error(t, err)
			var count int64
			require.NoError(t, db.Model(&model.TeamPlannerAttempt{}).Where("parent_attempt_id = ?", parent.ID).Count(&count).Error)
			require.Zero(t, count)
		})
	}
}
