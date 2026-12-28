package service

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func committedContinuationFixture(t *testing.T) (contextOutputFixture, *model.TeamHandoffCandidate, *dto.TeamContextReceipt, model.TeamContextContinuation) {
	t.Helper()
	f, candidate, _ := registryHandoffFixture(t, true)
	// Copy the already exercised source lifecycle, then perform the real
	// context submit and ACK against disk and reopen before reading the row.
	path := filepath.Join(t.TempDir(), "continuation.db")
	require.NoError(t, f.s.DB.Exec("VACUUM INTO ?", path).Error)
	open := func() *gorm.DB {
		db, err := gorm.Open(sqlite.Open(path), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
		require.NoError(t, err)
		sqlDB, err := db.DB()
		require.NoError(t, err)
		sqlDB.SetMaxOpenConns(1)
		t.Cleanup(func() { sqlDB.Close() })
		return db
	}
	f.s.DB = open()
	f.contexts.DB = f.s.DB
	e := registryCandidateEnvelope(t, f, candidate)
	receipt, err := f.contexts.Submit(context.Background(), f.owner, encodeTeamContext(t, e))
	require.NoError(t, err)
	require.NoError(t, f.s.AcceptHandoff(context.Background(), f.owner, f.task.RunID, candidate.ID, candidate.CommitID, receipt.SnapshotID))
	sqlDB, err := f.s.DB.DB()
	require.NoError(t, err)
	require.NoError(t, sqlDB.Close())
	f.s.DB = open()
	f.contexts.DB = f.s.DB
	var continuation model.TeamContextContinuation
	require.NoError(t, f.s.DB.Where("run_id = ? AND trigger_candidate_id = ?", f.task.RunID, candidate.ID).First(&continuation).Error)
	return f, candidate, receipt, continuation
}

func continuationTestPlan(t *testing.T, f contextOutputFixture, row model.TeamContextContinuation) dto.TeamPlan {
	t.Helper()
	obligations, err := readTeamContinuationObligations(row)
	require.NoError(t, err)
	plan := dto.TeamPlan{Version: 1, Action: "continue", Summary: "Continue registered documents while preserving independent acceptance", ContextContinuation: &dto.TeamContextContinuationPlan{ID: row.ID, Reviews: []dto.TeamContextContinuationReview{}, Reassignments: []dto.TeamContextContinuationReassignment{}}}
	for _, obligation := range obligations {
		if obligation.SubmissionID != "" {
			continue
		}
		var source model.TeamTask
		require.NoError(t, f.s.DB.First(&source, "id = ?", obligation.TaskID).Error)
		var task dto.TeamPlannedTask
		require.NoError(t, common.Unmarshal([]byte(source.Specification), &task))
		task.AcceptanceIDs = obligation.AcceptanceIDs
		task.MaxModelSteps = 1
		for i, ref := range task.InputRefs {
			if len(ref) > 8 && ref[:8] == "context:" {
				task.InputRefs[i] = "context:" + row.CommittedReceiptID
			}
		}
		plan.Tasks = append(plan.Tasks, task)
		plan.ContextContinuation.Reassignments = append(plan.ContextContinuation.Reassignments, dto.TeamContextContinuationReassignment{SourceTaskID: source.ID, TaskKey: task.TaskKey})
	}
	for _, obligation := range obligations {
		if obligation.SubmissionID == "" {
			continue
		}
		for i := range plan.Tasks {
			if plan.Tasks[i].RoleKey != obligation.AcceptanceOwner {
				continue
			}
			plan.Tasks[i].InputRefs = []string{"continuation:" + obligation.TaskID}
			plan.Tasks[i].InputBindings = []dto.TeamPlannedInputBinding{{Key: "candidate_artifacts", Ref: "continuation:" + obligation.TaskID}}
			plan.Tasks[i].Dependencies = nil
			plan.ContextContinuation.Reviews = append(plan.ContextContinuation.Reviews, dto.TeamContextContinuationReview{SourceTaskID: obligation.TaskID, ReviewTaskKey: plan.Tasks[i].TaskKey})
			break
		}
	}
	return plan
}

func TestTeamContextContinuationACKReplayPreservesOriginalSources(t *testing.T) {
	f, candidate, receipt, row := committedContinuationFixture(t)
	ctx := context.Background()
	run, err := f.s.Read(ctx, f.owner, f.task.RunID)
	require.NoError(t, err)
	require.Equal(t, "awaiting_quiescence", run.State)
	require.Equal(t, f.task.PlanVersion, run.Version)
	require.Equal(t, "pending_quiescence", row.State)
	require.Equal(t, row.ID, run.ContextContinuationID)
	require.Equal(t, row.SourcePlanVersion+1, row.TargetPlanVersion)
	obligations, err := readTeamContinuationObligations(row)
	require.NoError(t, err)
	require.Len(t, obligations, 3, "pending reviewer and coordinator remain explicit obligations")
	var source model.TeamTask
	var submission model.TeamRoleSubmission
	var bundle model.TeamRoleBundleRecord
	require.NoError(t, f.s.DB.First(&source, "id = ?", f.task.ID).Error)
	require.NoError(t, f.s.DB.First(&submission, "task_id = ?", source.ID).Error)
	require.NoError(t, f.s.DB.First(&bundle, "task_id = ?", source.ID).Error)
	require.Equal(t, "handed_off", source.State)
	require.Equal(t, "locally_committed", submission.State)
	for _, o := range obligations {
		if o.TaskID == source.ID {
			require.Equal(t, submission.ID, o.SubmissionID)
			require.Equal(t, bundle.ID, o.SourceBundleID)
			require.Equal(t, bundle.Digest, o.SourceBundleDigest)
			require.Equal(t, []string{"spec-draft"}, o.AcceptanceIDs)
		}
	}
	require.NoError(t, f.s.AcceptHandoff(ctx, f.owner, run.ID, candidate.ID, candidate.CommitID, receipt.SnapshotID))
	var count int64
	require.NoError(t, f.s.DB.Model(&model.TeamContextContinuation{}).Where("run_id = ?", run.ID).Count(&count).Error)
	require.EqualValues(t, 1, count)
	require.NoError(t, f.s.DB.Model(&model.TeamRunEvent{}).Where("run_id = ? AND kind = ?", run.ID, "context.document_registered").Count(&count).Error)
	require.EqualValues(t, 1, count)
	require.NoError(t, f.s.DB.Model(&model.TeamRunTurn{}).Where("run_id = ?", run.ID).Count(&count).Error)
	require.EqualValues(t, 1, count)
	require.NoError(t, f.s.ReconcileQuiescence(ctx, f.owner, run.ID, "client1"))
	current, err := f.s.Read(ctx, f.owner, run.ID)
	require.NoError(t, err)
	require.Equal(t, "planning", current.State)
	require.Equal(t, row.TargetPlanVersion, current.Version)
	require.Equal(t, run.WorkerEpoch+1, current.WorkerEpoch)
	require.Equal(t, run.GoalAnchorDigest, current.GoalAnchorDigest)
	var after model.TeamTask
	require.NoError(t, f.s.DB.First(&after, "id = ?", source.ID).Error)
	require.Equal(t, source, after)
	var afterSubmission model.TeamRoleSubmission
	require.NoError(t, f.s.DB.First(&afterSubmission, "id = ?", submission.ID).Error)
	require.Equal(t, submission, afterSubmission)
	var afterBundle model.TeamRoleBundleRecord
	require.NoError(t, f.s.DB.First(&afterBundle, "id = ?", bundle.ID).Error)
	require.Equal(t, bundle, afterBundle)
}

func TestTeamContextContinuationUnknownWaitsAndCancelCannotResume(t *testing.T) {
	for _, operation := range []string{"tool", "model"} {
		t.Run(operation, func(t *testing.T) {
			f, _, _, row := committedContinuationFixture(t)
			ctx := context.Background()
			if operation == "tool" {
				require.NoError(t, f.s.DB.Model(&model.TeamToolOperation{}).Where("run_id = ?", row.RunID).Update("state", "unknown").Error)
			} else {
				require.NoError(t, f.s.DB.Model(&model.TeamModelStep{}).Where("run_id = ?", row.RunID).Update("state", "unknown").Error)
			}
			requireTeamContextError(t, f.s.ReconcileQuiescence(ctx, f.owner, row.RunID, "client1"), "team_operations_unresolved")
			run, err := f.s.Read(ctx, f.owner, row.RunID)
			require.NoError(t, err)
			require.Equal(t, row.SourcePlanVersion, run.Version)
			require.Equal(t, "awaiting_quiescence", run.State)
			require.NoError(t, f.s.DB.First(&row, "id = ?", row.ID).Error)
			require.Equal(t, "pending_quiescence", row.State)
			require.NoError(t, f.s.Cancel(ctx, f.owner, row.RunID))
			require.NoError(t, f.s.DB.First(&row, "id = ?", row.ID).Error)
			require.Equal(t, "canceled", row.State)
			if operation == "tool" {
				require.NoError(t, f.s.DB.Model(&model.TeamToolOperation{}).Where("run_id = ?", row.RunID).Update("state", "completed").Error)
			} else {
				require.NoError(t, f.s.DB.Model(&model.TeamModelStep{}).Where("run_id = ?", row.RunID).Update("state", "completed").Error)
			}
			require.NoError(t, f.s.ReconcileQuiescence(ctx, f.owner, row.RunID, "client1"))
			run, err = f.s.Read(ctx, f.owner, row.RunID)
			require.NoError(t, err)
			require.Equal(t, "canceled", run.State)
			require.Empty(t, run.ContextContinuationID)
		})
	}
}

func TestTeamContextContinuationExplicitNextPlanAcceptsOriginalReview(t *testing.T) {
	f, _, _, row := committedContinuationFixture(t)
	ctx := context.Background()
	require.NoError(t, f.s.ReconcileQuiescence(ctx, f.owner, row.RunID, "client1"))
	plan := continuationTestPlan(t, f, row)
	omitted := plan
	omitted.ContextContinuation = nil
	_, err := f.s.ProposePlan(ctx, f.owner, row.RunID, row.TargetPlanVersion, omitted)
	require.Error(t, err)
	for _, mutation := range []string{"missing_review", "wrong_owner", "weakened_acceptance"} {
		t.Run(mutation, func(t *testing.T) {
			raw := registryTestJSON(t, plan)
			var changed dto.TeamPlan
			require.NoError(t, common.Unmarshal(raw, &changed))
			switch mutation {
			case "missing_review":
				changed.ContextContinuation.Reviews = nil
			case "wrong_owner":
				changed.ContextContinuation.Reviews[0].ReviewTaskKey = "close"
			case "weakened_acceptance":
				changed.Tasks[0].AcceptanceCriteria = []string{"trust report"}
			}
			_, err := f.s.ProposePlan(ctx, f.owner, row.RunID, row.TargetPlanVersion, changed)
			require.Error(t, err)
		})
	}
	candidate, err := f.s.ProposePlan(ctx, f.owner, row.RunID, row.TargetPlanVersion, plan)
	require.NoError(t, err)
	commitTeamRoleCandidate(t, f.s, f.contexts, f.owner, candidate)
	require.NoError(t, f.s.DB.First(&row, "id = ?", row.ID).Error)
	require.Equal(t, "accepted", row.State)
	require.Equal(t, candidate.ID, row.AcceptedCandidateID)
	var bindings []model.TeamContextContinuationReviewBinding
	require.NoError(t, common.Unmarshal([]byte(row.ReviewBindingsJSON), &bindings))
	require.Len(t, bindings, 3)
	run, err := f.s.Read(ctx, f.owner, row.RunID)
	require.NoError(t, err)
	require.Empty(t, run.NextAction)
	require.Zero(t, run.NextCheckAt)
	for _, binding := range bindings {
		if binding.ReviewTaskID != "" {
			obligation, err := authorizedTeamContinuationReview(f.s.DB, *run, binding.ReviewTaskID, binding.SourceTaskID)
			require.NoError(t, err)
			require.Equal(t, f.task.ID, obligation.TaskID)
			bundle, err := f.s.PrepareRoleBundleFromPlan(ctx, f.owner, run.ID, binding.ReviewTaskID, "continuation-review-quote", time.Now().Unix()+600)
			require.NoError(t, err)
			require.Len(t, bundle.ReviewTargets, 1)
			require.Equal(t, obligation.SubmissionID, bundle.ReviewTargets[0].SubmissionID)
			require.Equal(t, obligation.ResultDigest, bundle.ReviewTargets[0].ResultDigest)
			grant, err := f.s.IssueGrant(ctx, f.owner, run.ID, binding.ReviewTaskID, "client1")
			require.NoError(t, err)
			require.Equal(t, row.TargetPlanVersion, grant.RunVersion)
			require.Equal(t, bundle.Digest, grant.BundleDigest)
		}
	}
	var source model.TeamTask
	require.NoError(t, f.s.DB.First(&source, "id = ?", f.task.ID).Error)
	require.Equal(t, "handed_off", source.State)
	require.Equal(t, row.SourcePlanVersion, source.PlanVersion)
}

func TestTeamContextContinuationPlannerUsesInternalObligationsAndOriginalTurn(t *testing.T) {
	f, _, _, row := committedContinuationFixture(t)
	ctx := context.Background()
	require.NoError(t, f.s.ReconcileQuiescence(ctx, f.owner, row.RunID, "client1"))
	require.NoError(t, f.s.DB.AutoMigrate(&model.TeamPlannerAttempt{}))
	run, err := f.s.Read(ctx, f.owner, row.RunID)
	require.NoError(t, err)
	var turn model.TeamRunTurn
	require.NoError(t, f.s.DB.First(&turn, "id = ?", run.LatestTurnID).Error)
	attempt, _, err := (TeamPlannerService{DB: f.s.DB}).Prepare(ctx, f.owner, row.RunID, "continuation-planner")
	require.NoError(t, err)
	var request struct {
		Instructions string `json:"instructions"`
		Input        []struct {
			Content string `json:"content"`
		} `json:"input"`
	}
	require.NoError(t, common.Unmarshal([]byte(attempt.RequestJSON), &request))
	require.Contains(t, request.Instructions, teamContextContinuationInstruction)
	require.Len(t, request.Input, 1)
	var view map[string]any
	require.NoError(t, common.Unmarshal([]byte(request.Input[0].Content), &view))
	require.Equal(t, turn.ID, view["current_turn_id"])
	require.Equal(t, row.ID, view["context_continuation"].(map[string]any)["id"])
	require.Equal(t, row.CommittedReceiptID, view["input_snapshot_id"])
	var turnCount int64
	require.NoError(t, f.s.DB.Model(&model.TeamRunTurn{}).Where("run_id = ?", row.RunID).Count(&turnCount).Error)
	require.EqualValues(t, 1, turnCount)
}

func TestTeamContextContinuationNewUserTurnCancelsOnlyInternalWake(t *testing.T) {
	f, _, receipt, row := committedContinuationFixture(t)
	ctx := context.Background()
	stored, err := f.contexts.Read(ctx, f.owner, receipt.SnapshotID)
	require.NoError(t, err)
	var envelope dto.TeamContextEnvelope
	require.NoError(t, common.Unmarshal([]byte(stored.EnvelopeJSON), &envelope))
	envelope.BaseContextReceiptID, envelope.BaseDigest = stored.ID, stored.Digest
	envelope.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: stored.ID}
	envelope.ClientTurnID, envelope.IdempotencyKey = "continuation-turn-2", "continuation-context-2"
	next, err := f.contexts.Submit(ctx, f.owner, encodeTeamContext(t, envelope))
	require.NoError(t, err)
	accepted, err := f.s.Start(ctx, f.owner, dto.TeamStartRequest{Model: "team:11", ContextReceiptID: next.SnapshotID, ClientTurnID: envelope.ClientTurnID, IdempotencyKey: "continuation-start-2", Input: []byte(`"explicit user amendment"`), MaxModelSteps: 8, MaxCostQuota: 10000})
	require.NoError(t, err)
	require.True(t, accepted.Amendment)
	require.NoError(t, f.s.DB.First(&row, "id = ?", row.ID).Error)
	require.Equal(t, "canceled", row.State)
	run, err := f.s.Read(ctx, f.owner, row.RunID)
	require.NoError(t, err)
	require.Empty(t, run.ContextContinuationID)
	require.Equal(t, next.SnapshotID, run.InputSnapshotID)
	require.NoError(t, f.s.ReconcileQuiescence(ctx, f.owner, row.RunID, "client1"))
	run, err = f.s.Read(ctx, f.owner, row.RunID)
	require.NoError(t, err)
	require.Equal(t, "planning", run.State)
	var source model.TeamTask
	require.NoError(t, f.s.DB.First(&source, "id = ?", f.task.ID).Error)
	require.Equal(t, "canceled", source.State, "explicit user amendments retain the existing cancellation semantics")
	_, err = validateTeamContextContinuationPlanTx(f.s.DB, *run, continuationTestPlan(t, f, row))
	require.Error(t, err, "a canceled internal wake cannot be adopted by the user's new plan")
}

func TestTeamContextContinuationGapReplanRetainsPriorAcceptanceObligations(t *testing.T) {
	f, _, _, original := committedContinuationFixture(t)
	ctx := context.Background()
	require.NoError(t, f.s.ReconcileQuiescence(ctx, f.owner, original.RunID, "client1"))
	plan := continuationTestPlan(t, f, original)
	candidate, err := f.s.ProposePlan(ctx, f.owner, original.RunID, original.TargetPlanVersion, plan)
	require.NoError(t, err)
	commitTeamRoleCandidate(t, f.s, f.contexts, f.owner, candidate)
	run, err := f.s.Read(ctx, f.owner, original.RunID)
	require.NoError(t, err)
	require.NoError(t, registerTeamGap(f.s.DB, *run, f.task, TeamRegisteredGap{GapKey: "continuation-gap", Kind: "input_missing", MissingItem: "new local evidence", Impact: "requires an assigned repair", ResolutionOwner: f.task.RoleKey, NextAction: "obtain evidence", ResumeCondition: "independently accepted repair"}, time.Now().Unix()))
	transition, err := f.s.ReplanForOpenGaps(ctx, f.owner, run.ID)
	require.NoError(t, err)
	require.Equal(t, "awaiting_quiescence", transition.State)
	require.Equal(t, run.Version, transition.Version, "continuation claim owns the version increment")
	current, err := f.s.Read(ctx, f.owner, run.ID)
	require.NoError(t, err)
	require.NotEqual(t, original.ID, current.ContextContinuationID)
	var next model.TeamContextContinuation
	require.NoError(t, f.s.DB.First(&next, "id = ?", current.ContextContinuationID).Error)
	require.Equal(t, "gap_replan", next.TriggerKind)
	require.Equal(t, candidate.ID, next.TriggerCandidateID, "the trigger is a real accepted plan, not a fabricated document ACK")
	var cause model.TeamCoordinatorTransition
	require.NoError(t, f.s.DB.First(&cause, "id = ?", next.TriggerCauseID).Error)
	require.Equal(t, run.Version, cause.FromVersion)
	require.Equal(t, run.Version+1, cause.ToVersion)
	require.NoError(t, f.s.ReconcileQuiescence(ctx, f.owner, run.ID, "client1"))
	current, err = f.s.Read(ctx, f.owner, run.ID)
	require.NoError(t, err)
	require.Equal(t, "planning", current.State)
	require.Equal(t, next.TargetPlanVersion, current.Version)
	require.NoError(t, f.s.DB.First(&original, "id = ?", original.ID).Error)
	require.Equal(t, "accepted", original.State, "historical mappings stay authoritative")
	obligations, err := readTeamContinuationObligations(next)
	require.NoError(t, err)
	retained := false
	for _, o := range obligations {
		if o.TaskID == f.task.ID {
			retained = true
			require.NotEmpty(t, o.SubmissionID)
			require.Equal(t, f.task.PlanVersion, o.SourcePlanVersion)
		}
	}
	require.True(t, retained)
	var source model.TeamTask
	require.NoError(t, f.s.DB.First(&source, "id = ?", f.task.ID).Error)
	require.Equal(t, "handed_off", source.State)
	var count int64
	require.NoError(t, f.s.DB.Model(&model.TeamRunEvent{}).Where("run_id = ? AND kind = ?", run.ID, "context.document_registered").Count(&count).Error)
	require.EqualValues(t, 1, count, "gap coordination must not forge another registration")
	require.NoError(t, f.s.DB.Model(&model.TeamRunTurn{}).Where("run_id = ?", run.ID).Count(&count).Error)
	require.EqualValues(t, 1, count)
}
