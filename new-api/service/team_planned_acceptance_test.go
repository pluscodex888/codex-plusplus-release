package service

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTeamPlannedAcceptanceKeepsOriginalReportAndRunsExistingReviewer(t *testing.T) {
	for _, verdict := range []string{"accept", "needs_revision"} {
		t.Run(verdict, func(t *testing.T) {
			s, contexts, owner, envelope, receipt := teamRunFixture(t)
			require.NoError(t, s.DB.AutoMigrate(&model.TeamPlannerAttempt{}))
			accepted, _ := startTeamRun(t, s, owner, receipt)
			acceptTeamPlan(t, s, contexts, owner, envelope, receipt, accepted)
			var source, review model.TeamTask
			require.NoError(t, s.DB.Where("run_id = ? AND task_key = ?", accepted.RunID, "code").First(&source).Error)
			require.NoError(t, s.DB.Where("run_id = ? AND task_key = ?", accepted.RunID, "test").First(&review).Error)
			grant, err := s.IssueGrant(t.Context(), owner, accepted.RunID, source.ID, "client1")
			require.NoError(t, err)
			op, err := s.AdmitToolOperation(t.Context(), owner, grant.GrantID, grant.Token, "client1", "read-only-evidence", "exec", []byte(`{"cmd":"fixture read content"}`))
			require.NoError(t, err)
			require.NoError(t, s.RecordToolResult(t.Context(), owner, op.ID, "client1", []byte(`{"stdout":"actual content read","exit_code":0}`), "completed"))
			require.NoError(t, s.DB.First(op, "id = ?", op.ID).Error)
			prepared, err := s.ReadRoleBundle(t.Context(), owner, accepted.RunID, source.ID)
			require.NoError(t, err)
			result := dto.TeamRoleResult{SchemaVersion: 1, TaskID: source.ID, RoleKey: source.RoleKey, ContractVersion: model.TeamRoleContractVersion, InputSnapshotID: prepared.Bundle.InputSnapshotID, ActivityKind: prepared.Bundle.ActivityKind, Outcome: "delivered", Summary: "Delivery read; independent acceptance is the existing next task", Evidence: []dto.TeamRoleEvidence{{Source: "tool_journal", Version: op.ResultDigest, ActualResultRef: "operation:" + op.ID}}, TestResults: []dto.TeamRoleTestResult{{AcceptanceID: "accept1", Status: "not_run", Reason: "Read evidence contains no test outcome"}}, NextRecipient: model.TeamRoleRegressionTesting, RemainingWork: []dto.TeamRoleRemainingWork{{Description: "Independent verification of the delivery and review of this source submission", ResponsibilityKind: "independent_regression_verification", NextAction: "The already assigned reviewer executes its checks and records a real TeamReviewDecision"}}}
			body, err := common.Marshal(result)
			require.NoError(t, err)
			step := teamCompletedJSONStep(t, s, owner, grant, "source-report", body)
			candidate, err := s.SubmitRoleResult(t.Context(), owner, accepted.RunID, TeamRoleSubmitRequest{GrantID: grant.GrantID, GrantToken: grant.Token, ClientInstanceID: "client1", ModelStepID: step.ID, Result: body})
			require.NoError(t, err)
			commitTeamRoleCandidate(t, s, contexts, owner, candidate)
			require.NoError(t, s.DB.First(&source, "id = ?", source.ID).Error)
			require.NoError(t, s.DB.First(&review, "id = ?", review.ID).Error)
			assert.Equal(t, "handed_off", source.State)
			assert.Equal(t, "ready", review.State)
			coordination, err := s.ReplanForOpenGaps(t.Context(), owner, accepted.RunID)
			require.NoError(t, err)
			assert.Equal(t, "resolution_in_progress", coordination.Reason)
			current, err := s.Read(t.Context(), owner, accepted.RunID)
			require.NoError(t, err)
			assert.EqualValues(t, 1, current.Version)
			assert.EqualValues(t, 1, current.WorkerEpoch)
			assert.Equal(t, "running", current.State)
			var gap model.TeamGap
			require.NoError(t, s.DB.Where("task_id = ? AND gap_key = ?", source.ID, "remaining:0").First(&gap).Error)
			assert.Equal(t, "open", gap.State)
			assert.Equal(t, teamPlannedAcceptanceGap, gap.Kind)
			assert.Equal(t, review.ID, gap.ResolutionTaskID)
			var transitions, planners int64
			require.NoError(t, s.DB.Model(&model.TeamCoordinatorTransition{}).Where("run_id = ?", current.ID).Count(&transitions).Error)
			require.NoError(t, s.DB.Model(&model.TeamPlannerAttempt{}).Where("run_id = ?", current.ID).Count(&planners).Error)
			assert.Zero(t, transitions)
			assert.Zero(t, planners)
			var submission model.TeamRoleSubmission
			require.NoError(t, s.DB.Where("task_id = ?", source.ID).First(&submission).Error)
			assert.Equal(t, string(body), string(submission.ResultJSON), "not_run and remaining_work stay byte-identical")
			assert.Equal(t, "locally_committed", submission.State)
			freezeTeamTestBundle(t, s, owner, review)
			reviewer, err := s.IssueGrant(t.Context(), owner, current.ID, review.ID, "client1")
			require.NoError(t, err)
			independent := teamRecordedTestOperation(t, s, owner, reviewer, "independent-check")
			decision, err := common.Marshal(TeamReviewDecision{SubmissionID: submission.ID, ResultDigest: submission.ResultDigest, Decision: verdict, EvidenceRefs: []string{"operation:" + independent.ID}, Reason: "Actual independent verification decision"})
			require.NoError(t, err)
			reviewStep := teamCompletedJSONStep(t, s, owner, reviewer, "review", decision)
			err = s.AcceptRoleReview(t.Context(), TeamOwner{UserID: 99, AnswerUserID: "other"}, current.ID, review.ID, reviewStep.ID, decision)
			require.Error(t, err)
			require.NoError(t, s.AcceptRoleReview(t.Context(), owner, current.ID, review.ID, reviewStep.ID, decision))
			require.NoError(t, s.AcceptRoleReview(t.Context(), owner, current.ID, review.ID, reviewStep.ID, decision))
			require.NoError(t, s.DB.First(&gap, "id = ?", gap.ID).Error)
			assert.Equal(t, "resolved", gap.State)
			assert.NotEmpty(t, gap.ResolutionAcceptanceID)
			var acceptance model.TeamSemanticAcceptance
			require.NoError(t, s.DB.First(&acceptance, "id = ?", gap.ResolutionAcceptanceID).Error)
			assert.Equal(t, verdict, acceptance.Decision, "review performed is not a fabricated pass")
			require.NoError(t, s.DB.First(&source, "id = ?", source.ID).Error)
			if verdict == "needs_revision" {
				assert.Equal(t, "blocked", source.State)
				var repair model.TeamGap
				require.NoError(t, s.DB.Where("task_id = ? AND kind = ? AND state = ?", source.ID, "acceptance_failed", "open").First(&repair).Error)
				assert.Equal(t, model.TeamRoleMainProgram, repair.ResolutionOwner)
			} else {
				assert.Equal(t, "succeeded", source.State)
			}
			current, err = s.Read(t.Context(), owner, current.ID)
			require.NoError(t, err)
			assert.Equal(t, "running", current.State, "reviewer and final assistant still owe their original deliveries")
		})
	}
}

func TestTeamPlannedAcceptanceCannotHideUnassignedOrDefectiveWork(t *testing.T) {
	for _, mode := range []string{"known-implementation", "unknown", "missing-edge", "ambiguous-review", "wrong-recipient", "not-delivered", "real-gap"} {
		t.Run(mode, func(t *testing.T) {
			s, contexts, owner, envelope, receipt := teamRunFixture(t)
			accepted, _ := startTeamRun(t, s, owner, receipt)
			acceptTeamPlan(t, s, contexts, owner, envelope, receipt, accepted)
			var source, review model.TeamTask
			require.NoError(t, s.DB.Where("run_id = ? AND task_key = ?", accepted.RunID, "code").First(&source).Error)
			require.NoError(t, s.DB.Where("run_id = ? AND task_key = ?", accepted.RunID, "test").First(&review).Error)
			run, err := s.Read(t.Context(), owner, accepted.RunID)
			require.NoError(t, err)
			result := dto.TeamRoleResult{Outcome: "delivered", NextRecipient: review.RoleKey, RemainingWork: []dto.TeamRoleRemainingWork{{Description: "recorded outstanding work", ResponsibilityKind: teamPlannedAcceptanceGap, NextAction: "perform the recorded work"}}}
			if mode == "known-implementation" || mode == "unknown" {
				result.RemainingWork[0].ResponsibilityKind = map[string]string{"known-implementation": "implementation", "unknown": "new_unclassified_kind"}[mode]
			}
			if mode == "missing-edge" {
				require.NoError(t, s.DB.Where("run_id = ? AND task_id = ? AND depends_on_id = ?", run.ID, review.ID, source.ID).Delete(&model.TeamTaskDependency{}).Error)
			}
			if mode == "ambiguous-review" {
				duplicate := review
				duplicate.ID, duplicate.TaskKey = common.GetUUID(), "other-review"
				require.NoError(t, s.DB.Create(&duplicate).Error)
				require.NoError(t, s.DB.Create(&model.TeamTaskDependency{RunID: run.ID, TaskID: duplicate.ID, DependsOnID: source.ID}).Error)
			}
			if mode == "wrong-recipient" {
				result.NextRecipient = model.TeamRoleAssistant
			}
			if mode == "not-delivered" {
				result.Outcome = "needs_input"
			}
			responsibility, err := ResolveTeamResponsibility(model.TeamExecutionConfig{Roles: []model.TeamExecutionRole{{RoleKey: model.TeamRoleAssistant}, {RoleKey: model.TeamRoleMainProgram}, {RoleKey: model.TeamRoleRegressionTesting}}}, result.RemainingWork[0].ResponsibilityKind, result.RemainingWork[0].NextAction)
			require.NoError(t, err)
			validation := &TeamRoleResultValidation{RemainingWork: []TeamRoleResponsibility{responsibility}}
			require.NoError(t, registerTeamRemainingWork(s.DB, *run, source, result, validation, run.UpdatedAt))
			if mode == "real-gap" {
				require.NoError(t, registerTeamGap(s.DB, *run, source, TeamRegisteredGap{GapKey: "actual-defect", Kind: "implementation", MissingItem: "broken output", ResolutionOwner: source.RoleKey, NextAction: "fix broken output", ResumeCondition: "independent acceptance"}, run.UpdatedAt))
			}
			blocking, err := blockingTeamDeliveryGaps(s.DB, *run, source, "")
			require.NoError(t, err)
			assert.EqualValues(t, 1, blocking)
			var gap model.TeamGap
			require.NoError(t, s.DB.Where("task_id = ? AND gap_key = ?", source.ID, "remaining:0").First(&gap).Error)
			if mode != "real-gap" {
				assert.Empty(t, gap.ResolutionTaskID)
				expected := model.TeamRoleAssistant
				if mode == "known-implementation" {
					expected = model.TeamRoleMainProgram
				}
				assert.Equal(t, expected, gap.ResolutionOwner)
			} else {
				coordinator, err := s.ReplanForOpenGaps(t.Context(), owner, run.ID)
				require.NoError(t, err)
				assert.NotEqual(t, "resolution_in_progress", coordinator.Reason, "a pending reviewer must not hide an independent real gap")
			}
		})
	}
}
