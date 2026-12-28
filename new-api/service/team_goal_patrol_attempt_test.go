package service

import (
	"errors"
	"fmt"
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

// The receipt is actually accepted; the run pointer models the post-sibling-ACK
// boundary. The actual ACK path is covered by TestTeamRolePreparedSiblingSurvivesActualACKButNotAmendment.
func driftPatrolAttemptReceipt(t *testing.T, s TeamRunService, owner TeamOwner, run *model.TeamRun) {
	t.Helper()
	receipt := submitTeamTestTurn(t, TeamContextService{DB: s.DB}, owner, run.InputSnapshotID, "patrol-refresh-"+common.GetUUID())
	require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", run.ID).Update("input_snapshot_id", receipt.SnapshotID).Error)
	run.InputSnapshotID = receipt.SnapshotID
}

func preparePatrolAttempt(t *testing.T, s TeamRunService, owner TeamOwner, run *model.TeamRun, report model.TeamGoalPatrolReport) *model.TeamDispatchRecord {
	t.Helper()
	_, err := s.AdmitTeamPatrolReservation(t.Context(), owner, run.ID, report.ExpertScheduledTaskID, run.ClientInstanceID, func(string) error { return nil })
	require.NoError(t, err)
	_, err = s.PrepareRoleBundleFromPlan(t.Context(), owner, run.ID, report.ExpertScheduledTaskID, "attempt-quote-"+report.ExpertScheduledTaskID, time.Now().Unix()+600)
	require.NoError(t, err)
	require.NoError(t, s.BindTeamGoalPatrolExpertTask(t.Context(), owner, run.ID, report.ID, report.ExpertScheduledTaskID))
	dispatch, err := s.EnqueueTaskDispatch(t.Context(), owner, run.ID, report.ExpertScheduledTaskID, run.ClientInstanceID, "attempt-"+report.ExpertScheduledTaskID, nil)
	require.NoError(t, err)
	return dispatch
}

func TestTeamPatrolAttemptReplacesOnlyUnissuedFrozenAssignment(t *testing.T) {
	for _, admitted := range []bool{false, true} {
		t.Run(fmt.Sprint(admitted), func(t *testing.T) {
			t.Setenv("TEAM_EXECUTION_ENABLED", "true")
			s, _, owner, run := newPatrolProducerFixture(t, nil)
			_, err := s.PatrolTeamGoals(t.Context(), 16)
			require.NoError(t, err)
			var original model.TeamGoalPatrolReport
			require.NoError(t, s.DB.Where("run_id = ?", run.ID).First(&original).Error)
			var oldDispatch *model.TeamDispatchRecord
			if admitted {
				oldDispatch = preparePatrolAttempt(t, s, owner, run, original)
			}
			require.NoError(t, s.DB.First(&original, "id = ?", original.ID).Error)
			originalAdmittedAt := original.ExpertAdmittedAt
			var latest model.TeamGoalPatrolReport
			var dispatch *model.TeamDispatchRecord
			for generation := int64(1); generation <= 2; generation++ {
				driftPatrolAttemptReceipt(t, s, owner, run)
				require.NoError(t, s.RefreshTeamPatrolReservation(t.Context(), owner, run.ID, run.ClientInstanceID, func(string) error { return nil }))
				reports, err := s.ListTeamPatrolReports(t.Context(), owner, run.ID, 16)
				require.NoError(t, err)
				require.Len(t, reports, 1)
				latest = reports[0]
				assert.Equal(t, generation, latest.ActiveAttemptGeneration)
				assert.Equal(t, run.InputSnapshotID, latest.InputSnapshotID)
				assert.NotEqual(t, original.ExpertScheduledTaskID, latest.ExpertScheduledTaskID)
				require.NoError(t, s.RefreshTeamPatrolReservation(t.Context(), owner, run.ID, run.ClientInstanceID, func(string) error { return nil }))
				var count int64
				require.NoError(t, s.DB.Model(&model.TeamGoalPatrolAttempt{}).Count(&count).Error)
				assert.Equal(t, generation, count)
				pending, err := s.PendingTeamPatrolTasks(t.Context(), owner, run.ID)
				require.NoError(t, err)
				require.Len(t, pending, 1)
				assert.Equal(t, latest.ExpertScheduledTaskID, pending[0].ID)
				dispatch = preparePatrolAttempt(t, s, owner, run, latest)
				var stored model.TeamGoalPatrolReport
				require.NoError(t, s.DB.First(&stored, "id = ?", original.ID).Error)
				if originalAdmittedAt == 0 {
					originalAdmittedAt = stored.ExpertAdmittedAt
				}
				assert.Equal(t, originalAdmittedAt, stored.ExpertAdmittedAt)
				stored.ActiveAttemptID = ""
				stored.UpdatedAt = original.UpdatedAt
				stored.ExpertAdmittedAt = original.ExpertAdmittedAt
				assert.Equal(t, original, stored, "the original audit, coverage, window and all raw frozen identities stay immutable")
				if oldDispatch != nil {
					var old model.TeamDispatchRecord
					require.NoError(t, s.DB.First(&old, "id = ?", oldDispatch.ID).Error)
					assert.Equal(t, "canceled", old.State)
					assert.Equal(t, oldDispatch.RequestJSON, old.RequestJSON)
					assert.Equal(t, oldDispatch.RequestDigest, old.RequestDigest)
				}
				oldDispatch = dispatch
			}
			grant, err := s.IssueGrantWithDispatchToken(t.Context(), owner, run.ID, latest.ExpertScheduledTaskID, run.ClientInstanceID, dispatch.ID, strings.Repeat("b7", 32))
			require.NoError(t, err)
			replay, err := s.IssueGrantWithDispatchToken(t.Context(), owner, run.ID, latest.ExpertScheduledTaskID, run.ClientInstanceID, dispatch.ID, strings.Repeat("b7", 32))
			require.NoError(t, err)
			assert.Equal(t, grant, replay)
			var task model.TeamTask
			require.NoError(t, s.DB.First(&task, "id = ?", grant.TaskID).Error)
			var frozen teamPatrolCompleteInput
			require.NoError(t, common.DecodeJsonStrict([]byte(latest.ExpertInputJSON), &frozen))
			evaluation := teamPatrolRoleEvaluation{Schema: teamPatrolEvaluationV2, ReportID: latest.ID, InputDigest: latest.ExpertInputDigest, Quality: "needs_attention", Findings: []string{"ordinary work is still pending in this fixture"}, NextActions: []string{"assistant continues the recorded ordinary work"}, EvidenceRefs: []string{"goal-patrol:" + latest.ID}, RequirementsDigest: frozen.RequirementsDigest}
			for _, item := range frozen.Requirements {
				evaluation.RequirementReviews = append(evaluation.RequirementReviews, dto.TeamPatrolRequirementReview{RequirementID: item.RequirementID, InputSHA256: item.InputSHA256, HandlingDigest: item.HandlingDigest, AssistantJudgment: "correct", Resolution: "pending", Reason: "fixture records remaining ordinary work without claiming completion", EvidenceRefs: []string{item.EvidenceRefs[0]}})
			}
			body, err := common.Marshal(evaluation)
			require.NoError(t, err)
			bundle, err := s.ReadRoleBundle(t.Context(), owner, run.ID, task.ID)
			require.NoError(t, err)
			result := dto.TeamRoleResult{SchemaVersion: 1, TaskID: task.ID, RoleKey: task.RoleKey, ContractVersion: model.TeamRoleContractVersion, InputSnapshotID: bundle.Bundle.InputSnapshotID, ActivityKind: bundle.Bundle.ActivityKind, Outcome: "delivered", Summary: "complete replacement evaluation", Decisions: []string{string(body)}, NextRecipient: model.TeamRoleAssistant, Evidence: []dto.TeamRoleEvidence{{Source: "context_receipt", Version: latest.ExpertInputDigest, ActualResultRef: "goal-patrol:" + latest.ID}}}
			f := patrolRoleResultState{patrolExpertFixture: patrolExpertFixture{s: s, owner: owner, run: *run, report: latest, task: task}, grant: grant}
			request := finishPatrolRoleResult(t, f, result)
			candidate, err := s.SubmitRoleResult(t.Context(), owner, run.ID, request)
			require.NoError(t, err)
			committed := commitTeamRoleCandidate(t, s, TeamContextService{DB: s.DB}, owner, candidate)
			reports, err := s.ListTeamPatrolReports(t.Context(), owner, run.ID, 16)
			require.NoError(t, err)
			assert.Equal(t, "completed", reports[0].ExpertState)
			assert.Equal(t, committed.SnapshotID, reports[0].GoalReceiptID)
			previous, err := readTeamPatrolPreviousReviews(s.DB, *run, model.TeamGoalPatrolReport{ID: common.GetUUID()})
			require.NoError(t, err)
			assert.Len(t, previous, len(frozen.Requirements))
			for _, review := range previous {
				assert.Equal(t, "pending", review.Review.Resolution, "reading a previous review must not turn pending coverage into closed coverage")
			}
			current, err := s.Read(t.Context(), owner, run.ID)
			require.NoError(t, err)
			assert.Equal(t, "running", current.State)
			var root model.TeamGoalPatrolReport
			require.NoError(t, s.DB.First(&root, "id = ?", original.ID).Error)
			assert.Equal(t, "pending", root.ExpertState)
			assert.Equal(t, original.ExpertInputJSON, root.ExpertInputJSON)
			assert.Empty(t, root.GoalReceiptID)
		})
	}
}

func TestTeamPatrolAttemptNeverTreatsExecutionEvidenceAsQuiescence(t *testing.T) {
	for _, kind := range []string{"grant_active", "grant_expired", "grant_revoked", "step_completed", "step_unknown", "tool_completed", "tool_unknown", "ordinary_running"} {
		t.Run(kind, func(t *testing.T) {
			s, owner, run, report, dispatch := unissuedPatrolDispatch(t)
			// Historical rows with a ready task deliberately exercise the fence
			// independent of the ordinary running-task idle check.
			id := common.GetUUID()
			switch kind {
			case "grant_active", "grant_expired", "grant_revoked":
				state := "active"
				expires := time.Now().Unix() + 120
				if kind == "grant_expired" {
					expires = 1
				}
				if kind == "grant_revoked" {
					state = "revoked"
				}
				require.NoError(t, s.DB.Create(&model.TeamGrant{ID: id, RunID: run.ID, TaskID: report.ExpertScheduledTaskID, State: state, ExpiresAt: expires}).Error)
			case "step_completed", "step_unknown":
				require.NoError(t, s.DB.Create(&model.TeamModelStep{ID: id, RunID: run.ID, TaskID: report.ExpertScheduledTaskID, State: strings.TrimPrefix(kind, "step_")}).Error)
			case "tool_completed", "tool_unknown":
				require.NoError(t, s.DB.Create(&model.TeamToolOperation{ID: id, RunID: run.ID, TaskID: report.ExpertScheduledTaskID, State: strings.TrimPrefix(kind, "tool_")}).Error)
			case "ordinary_running":
				require.NoError(t, s.DB.Create(&model.TeamTask{ID: id, RunID: run.ID, PlanVersion: run.Version, WorkerEpoch: run.WorkerEpoch, TaskKey: "active-finalizer", RoleKey: model.TeamRoleAssistant, State: "running"}).Error)
			}
			driftPatrolAttemptReceipt(t, s, owner, run)
			require.NoError(t, s.RefreshTeamPatrolReservation(t.Context(), owner, run.ID, run.ClientInstanceID, func(string) error { return nil }))
			var count int64
			require.NoError(t, s.DB.Model(&model.TeamGoalPatrolAttempt{}).Count(&count).Error)
			assert.Zero(t, count)
			var stored model.TeamGoalPatrolReport
			require.NoError(t, s.DB.First(&stored, "id = ?", report.ID).Error)
			assert.Empty(t, stored.ActiveAttemptID)
			var actual model.TeamDispatchRecord
			require.NoError(t, s.DB.First(&actual, "id = ?", dispatch.ID).Error)
			assert.Equal(t, *dispatch, actual)
		})
	}
}

func TestTeamPatrolAttemptAuthorizationAndRollback(t *testing.T) {
	for _, mode := range []string{"model_denied", "foreign_client", "foreign_owner", "attempt_create_failure", "pointer_write_failure"} {
		t.Run(mode, func(t *testing.T) {
			s, owner, run, report, dispatch := unissuedPatrolDispatch(t)
			driftPatrolAttemptReceipt(t, s, owner, run)
			var before model.TeamGoalPatrolReport
			require.NoError(t, s.DB.First(&before, "id = ?", report.ID).Error)
			client := run.ClientInstanceID
			authorize := func(string) error { return nil }
			switch mode {
			case "model_denied":
				authorize = func(string) error { return errors.New("fixture token model deny") }
			case "foreign_client":
				client = "other-client"
			case "foreign_owner":
				owner.UserID++
			case "attempt_create_failure":
				require.NoError(t, s.DB.Callback().Create().Before("gorm:create").Register("reject_attempt", func(tx *gorm.DB) {
					if tx.Statement.Table == "team_goal_patrol_attempts" {
						tx.AddError(errors.New("fixture attempt insert failed"))
					}
				}))
			case "pointer_write_failure":
				require.NoError(t, s.DB.Callback().Update().Before("gorm:update").Register("reject_pointer", func(tx *gorm.DB) {
					if tx.Statement.Table == "team_goal_patrol_reports" {
						tx.AddError(errors.New("fixture pointer failed"))
					}
				}))
			}
			err := s.RefreshTeamPatrolReservation(t.Context(), owner, run.ID, client, authorize)
			require.Error(t, err)
			if mode == "model_denied" {
				requireTeamContextError(t, err, "team_model_access_denied")
			}
			var stored model.TeamGoalPatrolReport
			require.NoError(t, s.DB.First(&stored, "id = ?", report.ID).Error)
			assert.Equal(t, before, stored)
			var count int64
			require.NoError(t, s.DB.Model(&model.TeamGoalPatrolAttempt{}).Count(&count).Error)
			assert.Zero(t, count)
			var actual model.TeamDispatchRecord
			require.NoError(t, s.DB.First(&actual, "id = ?", dispatch.ID).Error)
			assert.Equal(t, *dispatch, actual)
			var task model.TeamTask
			require.NoError(t, s.DB.First(&task, "id = ?", report.ExpertScheduledTaskID).Error)
			assert.Equal(t, "ready", task.State)
		})
	}
}

func TestTeamPatrolAttemptMissingInputRegistersGapWithoutChangingReservation(t *testing.T) {
	s, owner, run, report, dispatch := unissuedPatrolDispatch(t)
	driftPatrolAttemptReceipt(t, s, owner, run)
	require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", run.ID).Update("latest_turn_id", common.GetUUID()).Error)
	for i := 0; i < 2; i++ {
		require.NoError(t, s.RefreshTeamPatrolReservation(t.Context(), owner, run.ID, run.ClientInstanceID, func(string) error { return nil }))
	}
	var count int64
	require.NoError(t, s.DB.Model(&model.TeamGoalPatrolAttempt{}).Count(&count).Error)
	assert.Zero(t, count)
	require.NoError(t, s.DB.Model(&model.TeamGap{}).Where("run_id = ? AND kind = ?", run.ID, "input_missing").Count(&count).Error)
	assert.EqualValues(t, 1, count)
	var stored model.TeamGoalPatrolReport
	require.NoError(t, s.DB.First(&stored, "id = ?", report.ID).Error)
	assert.Empty(t, stored.ActiveAttemptID)
	assert.Equal(t, report.ExpertInputJSON, stored.ExpertInputJSON)
	var actual model.TeamDispatchRecord
	require.NoError(t, s.DB.First(&actual, "id = ?", dispatch.ID).Error)
	assert.Equal(t, *dispatch, actual)
}

func TestTeamPatrolAttemptExecutionUpdateRequiresCurrentScope(t *testing.T) {
	s, owner, run, report, _ := unissuedPatrolDispatch(t)
	// Execute real SQLite updates but simulate MySQL's unchanged-row count.
	// This verifies the fallback; it is not a MySQL integration test.
	require.NoError(t, s.DB.Callback().Update().After("gorm:update").Register("report_changed_rows", func(tx *gorm.DB) {
		if tx.Statement.Table == "team_goal_patrol_reports" || tx.Statement.Table == "team_goal_patrol_attempts" {
			tx.RowsAffected = 0
		}
	}))
	require.NoError(t, s.DB.First(&report, "id = ?", report.ID).Error)
	values := map[string]any{"expert_queue_state": report.ExpertQueueState, "updated_at": report.UpdatedAt}
	for i := 0; i < 2; i++ {
		require.NoError(t, updateTeamPatrolExecution(s.DB, report, values))
	}
	driftPatrolAttemptReceipt(t, s, owner, run)
	require.NoError(t, s.RefreshTeamPatrolReservation(t.Context(), owner, run.ID, run.ClientInstanceID, func(string) error { return nil }))
	requireTeamContextError(t, updateTeamPatrolExecution(s.DB, report, values), "team_patrol_claim_conflict")
	reports, err := s.ListTeamPatrolReports(t.Context(), owner, run.ID, 16)
	require.NoError(t, err)
	active := reports[0]
	values = map[string]any{"expert_queue_state": active.ExpertQueueState, "updated_at": active.UpdatedAt}
	for i := 0; i < 2; i++ {
		require.NoError(t, updateTeamPatrolExecution(s.DB, active, values))
	}
	require.NoError(t, s.DB.Delete(&model.TeamGoalPatrolAttempt{}, "id = ?", active.ActiveAttemptID).Error)
	requireTeamContextError(t, updateTeamPatrolExecution(s.DB, active, values), "team_patrol_claim_conflict")
}

func TestTeamPatrolAttemptLateDispositionPreservesCompletedAudit(t *testing.T) {
	f, result := patrolRoleResultFixture(t, "needs_attention")
	request := finishPatrolRoleResult(t, f, result)
	_, err := f.s.SubmitRoleResult(t.Context(), f.owner, f.run.ID, request)
	require.NoError(t, err)
	var before model.TeamGoalPatrolReport
	require.NoError(t, f.s.DB.First(&before, "id = ?", f.report.ID).Error)
	require.Equal(t, "completed", before.ExpertState)
	// Exercise only the terminal writer's late-disposition boundary after a
	// real relay result/submission. This is not a new send or a claimed ACK.
	err = teamLifecycleTransaction(t.Context(), f.s.DB, f.run.ID, func(tx *gorm.DB) error {
		run, e := lockTeamPatrolResultRun(tx, f.owner, f.run.ID)
		if e != nil {
			return e
		}
		_, e = finishTeamPatrolControlStep(tx, run, model.TeamModelStep{ID: request.ModelStepID, RunID: run.ID, TaskID: f.task.ID, GrantID: f.grant.GrantID, State: "discarded"})
		return e
	})
	require.NoError(t, err)
	var after model.TeamGoalPatrolReport
	require.NoError(t, f.s.DB.First(&after, "id = ?", f.report.ID).Error)
	assert.Equal(t, before, after, "closing execution cannot rewrite an already accepted evaluation")
}
