package service

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func decompositionContinuationFixture(t *testing.T, failed ...bool) (TeamRunService, TeamContextService, TeamOwner, model.TeamTask, *model.TeamHandoffCandidate, *dto.TeamContextReceipt) {
	return decompositionContinuationBaselineFixture(t, nil, failed...)
}

func decompositionContinuationBaselineFixture(t *testing.T, customize func(*dto.TeamDecompositionBaseline), failed ...bool) (TeamRunService, TeamContextService, TeamOwner, model.TeamTask, *model.TeamHandoffCandidate, *dto.TeamContextReceipt) {
	t.Helper()
	ctx := context.Background()
	s, contexts, owner, _, task := initialDecompositionGrantFixture(t)
	// Keep continuation fixtures within the public request ceiling while
	// reserving enough frozen steps for mandatory reviews and the final report.
	require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", task.RunID).Update("max_model_steps", 12).Error)
	require.NoError(t, s.EnsureExpertClaimForTask(ctx, owner, task.RunID, task.ID))
	grant, err := s.IssueGrant(ctx, owner, task.RunID, task.ID, "client1")
	require.NoError(t, err)
	prepared, err := s.ReadRoleBundle(ctx, owner, task.RunID, task.ID)
	require.NoError(t, err)
	baseline := fullTeamBaselineForContext(t, prepared.Bundle.ProjectID)
	if customize != nil {
		customize(&baseline)
		baseline.Digest = ""
		body, e := common.Marshal(baseline)
		require.NoError(t, e)
		baseline.Digest, e = TeamJSONDigest(body)
		require.NoError(t, e)
		// The fixture's explicit original authorization, before any batch; keep it
		// within the planner's documented 100-step request ceiling while still
		// leaving enough budget to exercise several batches.
		require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", task.RunID).Update("max_model_steps", 64).Error)
	}
	result := dto.TeamRoleResult{SchemaVersion: 1, TaskID: task.ID, RoleKey: task.RoleKey, ContractVersion: model.TeamRoleContractVersion,
		InputSnapshotID: prepared.Bundle.InputSnapshotID, ActivityKind: prepared.Bundle.ActivityKind, Outcome: "delivered", Summary: "bounded original blueprint",
		NextRecipient: model.TeamRoleAssistant, DecompositionBaseline: &baseline,
		TestResults: []dto.TeamRoleTestResult{{AcceptanceID: prepared.Bundle.AcceptanceIDs[0], Status: "not_run", Reason: "candidate is not implementation"}}}
	if len(failed) > 0 && failed[0] {
		result.Outcome, result.DecompositionBaseline = "failed", nil
		result.Gaps = []dto.TeamRoleGapProposal{{GapKey: "missing-evidence", Kind: "environment", MissingItem: "readable project files", Impact: "cannot establish boundaries", NextAction: "obtain original project inputs", ResumeCondition: "original files submitted"}}
	}
	raw, err := common.Marshal(result)
	require.NoError(t, err)
	step := teamCompletedJSONStep(t, s, owner, grant, "continuation-blueprint-result", raw)
	candidate, err := s.SubmitRoleResult(ctx, owner, task.RunID, TeamRoleSubmitRequest{GrantID: grant.GrantID, GrantToken: grant.Token, ClientInstanceID: "client1", ModelStepID: step.ID, Result: raw})
	require.NoError(t, err)
	var count int64
	require.NoError(t, s.DB.Model(&model.TeamContextContinuation{}).Where("run_id = ?", task.RunID).Count(&count).Error)
	require.Zero(t, count, "a role response alone cannot wake an assistant on uncommitted bytes")
	receipt := commitTeamRoleCandidate(t, s, contexts, owner, candidate)
	return s, contexts, owner, task, candidate, receipt
}

func decompositionContinuationPlan(row model.TeamContextContinuation, source model.TeamTask) dto.TeamPlan {
	contextRef := "context:" + row.CommittedReceiptID
	return dto.TeamPlan{Version: 1, Action: "continue", Summary: "Continue the original blueprint with independent source review",
		// Heavy-team continuation fixtures still need to carry the factual
		// complexity decision required by the current admission contract. This
		// is a routine continuation, so it must not schedule a new expert task.
		ComplexityAssessment: &dto.TeamComplexityAssessment{
			Outcome:             teamComplexityRoutine,
			FrontendBackend:     "the existing API and client boundary is loaded in the continuation context",
			Coupling:            "the continuation reuses the committed blueprint and shared task state",
			TechnicalDifficulty: "only bounded implementation and review remain",
			KnownUnknowns:       "the implementation evidence is still produced by the assigned roles",
			EvidenceRefs:        []string{contextRef},
			Reason:              "the committed blueprint narrows the remaining work to a routine continuation",
			NextAction:          "keep the assistant coordinating the accepted task boundaries",
		},
		ContextContinuation: &dto.TeamContextContinuationPlan{ID: row.ID, Reviews: []dto.TeamContextContinuationReview{{SourceTaskID: source.ID, ReviewTaskKey: "review-blueprint"}}},
		Tasks: []dto.TeamPlannedTask{
			{TaskKey: "review-blueprint", RoleKey: model.TeamRoleRegressionTesting, ActivityKind: "discovery", Goal: "Independently review the original blueprint",
				InputRefs: []string{"continuation:" + source.ID, contextRef}, InputBindings: []dto.TeamPlannedInputBinding{{Key: "candidate_artifacts", Ref: "continuation:" + source.ID}},
				AcceptanceCriteria: []string{"record boundary review"}, AllowedTools: []string{"exec"}, MaxModelSteps: 2},
			{TaskKey: "implement-api", RoleKey: model.TeamRoleMainProgram, ActivityKind: "draft", Goal: "implement the agreed boundary", InputRefs: []string{contextRef},
				AcceptanceIDs: []string{"api-compatible"}, AcceptanceCriteria: []string{"versioned API remains compatible"}, WritePaths: []string{"src"}, MaxModelSteps: 1},
			{TaskKey: "review-api", RoleKey: model.TeamRoleRegressionTesting, ActivityKind: "discovery", Goal: "Review implementation", InputRefs: []string{"task:implement-api"},
				Dependencies: []string{"implement-api"}, AcceptanceCriteria: []string{"record implementation review"}, MaxModelSteps: 2},
			{TaskKey: "final", RoleKey: model.TeamRoleAssistant, ActivityKind: "handoff", Goal: "Coordinate accepted work", InputRefs: []string{"task:review-blueprint", "task:review-api"},
				Dependencies: []string{"review-blueprint", "review-api"}, AcceptanceCriteria: []string{"all original work accepted"}, MaxModelSteps: 3},
		}}
}

func TestTeamDecompositionContinuationActualACKToAssistantPlan(t *testing.T) {
	s, contexts, owner, source, candidate, receipt := decompositionContinuationFixture(t)
	ctx := context.Background()
	var row model.TeamContextContinuation
	require.NoError(t, s.DB.Where("run_id = ? AND trigger_candidate_id = ?", source.RunID, candidate.ID).First(&row).Error)
	require.Equal(t, "initial_decomposition", row.TriggerKind)
	require.Equal(t, "pending_quiescence", row.State)
	before, err := s.Read(ctx, owner, source.RunID)
	require.NoError(t, err)
	require.Equal(t, "awaiting_quiescence", before.State)
	require.NoError(t, s.AcceptHandoff(ctx, owner, source.RunID, candidate.ID, candidate.CommitID, receipt.SnapshotID))
	var count int64
	require.NoError(t, s.DB.Model(&model.TeamContextContinuation{}).Where("run_id = ?", source.RunID).Count(&count).Error)
	require.EqualValues(t, 1, count)
	require.NoError(t, s.ReconcileQuiescence(ctx, owner, source.RunID, "client1"))
	run, err := s.Read(ctx, owner, source.RunID)
	require.NoError(t, err)
	require.Equal(t, "planning", run.State)
	require.Equal(t, before.Version+1, run.Version)
	require.Equal(t, before.MaxCostQuota, run.MaxCostQuota)
	require.Equal(t, before.MaxModelSteps, run.MaxModelSteps)
	require.Equal(t, before.StartedModelSteps, run.StartedModelSteps)
	require.Equal(t, before.SettledQuota, run.SettledQuota)
	require.NoError(t, s.DB.AutoMigrate(&model.TeamPlannerAttempt{}))
	planners := TeamPlannerService{DB: s.DB}
	attempt, _, err := planners.Prepare(ctx, owner, run.ID, "initial-blueprint-assistant")
	require.NoError(t, err)
	require.Contains(t, string(attempt.RequestJSON), "blueprint-full")
	require.Contains(t, string(attempt.RequestJSON), "implement-api")
	require.Contains(t, string(attempt.RequestJSON), "initial_decomposition")
	plan := decompositionContinuationPlan(row, source)
	claimed, err := planners.Claim(ctx, attempt)
	require.NoError(t, err)
	require.True(t, claimed)
	require.NoError(t, planners.Reserve(ctx, *attempt, 10))
	require.NoError(t, planners.BeginSend(ctx, *attempt, "responses", "scripted-continuation-plan"))
	planBytes, err := common.Marshal(plan)
	require.NoError(t, err)
	response, err := common.Marshal(map[string]any{"status": "completed", "output": []any{map[string]any{"type": "message", "role": "assistant", "status": "completed", "content": []any{map[string]any{"type": "output_text", "text": string(planBytes)}}}}})
	require.NoError(t, err)
	require.NoError(t, planners.Finish(ctx, *attempt, response, true, true, 1))
	require.NoError(t, planners.ProposeStored(ctx, owner, *attempt))
	var proposal model.TeamHandoffCandidate
	err = s.DB.Where("run_id = ? AND kind = ? AND run_version = ? AND state = ?", run.ID, "plan", run.Version, "proposed").First(&proposal).Error
	require.NoError(t, err)
	commitTeamRoleCandidate(t, s, contexts, owner, &proposal)
	var oldSource, implementation, reviewer model.TeamTask
	require.NoError(t, s.DB.First(&oldSource, "id = ?", source.ID).Error)
	require.Equal(t, "handed_off", oldSource.State, "ACK and assistant planning cannot accept the expert")
	require.NoError(t, s.DB.Where("run_id = ? AND plan_version = ? AND task_key = ?", run.ID, run.Version, "implement-api").First(&implementation).Error)
	require.Equal(t, "pending", implementation.State, "implementation waits on the real original source review")
	require.NoError(t, s.DB.Where("run_id = ? AND plan_version = ? AND task_key = ?", run.ID, run.Version, "review-blueprint").First(&reviewer).Error)
	require.Equal(t, "ready", reviewer.State)
	bound, err := s.PrepareRoleBundleFromPlan(ctx, owner, run.ID, reviewer.ID, "fixture-review-quote", time.Now().Unix()+300)
	require.NoError(t, err)
	require.True(t, bound.Ready)
	require.Len(t, bound.ReviewTargets, 1)
	require.Equal(t, source.ID, bound.ReviewTargets[0].TaskID)
	grant, err := s.IssueGrant(ctx, owner, run.ID, reviewer.ID, "client1")
	require.NoError(t, err)
	op, err := s.AdmitToolOperation(ctx, owner, grant.GrantID, grant.Token, "client1", "blueprint-validation", "exec", []byte(`{"cmd":"fixture blueprint validator"}`))
	require.NoError(t, err)
	verification, err := common.Marshal(map[string]any{"stdout": "scripted structural verification", "exit_code": 0, "test_outcome": "pass", "acceptance_ids": bound.ReviewTargets[0].AcceptanceIDs})
	require.NoError(t, err)
	require.NoError(t, s.RecordToolResult(ctx, owner, op.ID, "client1", verification, "completed"))
	decision := TeamReviewDecision{SubmissionID: bound.ReviewTargets[0].SubmissionID, ResultDigest: bound.ReviewTargets[0].ResultDigest, Decision: "accept", EvidenceRefs: []string{"operation:" + op.ID}, Reason: "scripted independent structural validator passed"}
	reviewBytes, err := common.Marshal(decision)
	require.NoError(t, err)
	step := teamCompletedJSONStep(t, s, owner, grant, "blueprint-review", reviewBytes)
	require.NoError(t, s.AcceptRoleReview(ctx, owner, run.ID, reviewer.ID, step.ID, reviewBytes))
	require.NoError(t, s.DB.First(&implementation, "id = ?", implementation.ID).Error)
	require.Equal(t, "ready", implementation.State)
	implementationBundle, err := s.PrepareRoleBundleFromPlan(ctx, owner, run.ID, implementation.ID, "fixture-implementation-quote", time.Now().Unix()+300)
	require.NoError(t, err)
	require.Contains(t, implementationBundle.Handoff.Content, "versioned API")
	current, err := s.Read(ctx, owner, run.ID)
	require.NoError(t, err)
	require.Equal(t, "running", current.State, "source review cannot complete the project")
	require.NoError(t, s.DB.Model(&model.TeamTask{}).Where("run_id = ? AND purpose = ?", run.ID, teamInitialDecomposition).Count(&count).Error)
	require.EqualValues(t, 1, count)
	require.NoError(t, s.DB.Model(&model.TeamExpertEscalation{}).Where("owner_key = ? AND project_id = ? AND state = ?", run.OwnerKey, run.ProjectID, teamInitialDecompositionReservation).Count(&count).Error)
	require.EqualValues(t, 1, count)
	continueAcceptedDecompositionAfterGap(t, s, contexts, owner, *current, implementation, plan)
}

func continueAcceptedDecompositionAfterGap(t *testing.T, s TeamRunService, contexts TeamContextService, owner TeamOwner, run model.TeamRun, implementation model.TeamTask, previous dto.TeamPlan) {
	t.Helper()
	ctx := context.Background()
	require.NoError(t, registerTeamGap(s.DB, run, implementation, TeamRegisteredGap{GapKey: "new-project-input", Kind: "input_missing", MissingItem: "later user detail", Impact: "update the existing task", ResolutionOwner: implementation.RoleKey, NextAction: "incorporate the received detail", ResumeCondition: "original acceptance still holds"}, time.Now().Unix()))
	_, err := s.ReplanForOpenGaps(ctx, owner, run.ID)
	require.NoError(t, err)
	require.NoError(t, s.ReconcileQuiescence(ctx, owner, run.ID, "client1"))
	current, err := s.Read(ctx, owner, run.ID)
	require.NoError(t, err)
	var row model.TeamContextContinuation
	require.NoError(t, s.DB.First(&row, "id = ?", current.ContextContinuationID).Error)
	require.Equal(t, "gap_replan", row.TriggerKind)
	obligations, err := readTeamContinuationObligations(row)
	require.NoError(t, err)
	next := previous
	next.ContextContinuation = &dto.TeamContextContinuationPlan{ID: row.ID}
	if next.ComplexityAssessment != nil {
		next.ComplexityAssessment.EvidenceRefs = []string{"context:" + current.InputSnapshotID}
	}
	var oldSource model.TeamTask
	require.NoError(t, s.DB.Where("run_id = ? AND purpose = ?", run.ID, teamInitialDecomposition).First(&oldSource).Error)
	for i := range next.Tasks {
		task := &next.Tasks[i]
		task.MaxModelSteps = 1
		for _, obligation := range obligations {
			if obligation.TaskKey == task.TaskKey {
				task.AcceptanceIDs = obligation.AcceptanceIDs
				next.ContextContinuation.Reassignments = append(next.ContextContinuation.Reassignments, dto.TeamContextContinuationReassignment{SourceTaskID: obligation.TaskID, TaskKey: task.TaskKey})
			}
		}
		if task.TaskKey == "review-blueprint" {
			task.InputRefs = []string{"accepted:" + oldSource.ID}
			task.InputBindings = []dto.TeamPlannedInputBinding{{Key: "candidate_artifacts", Ref: "accepted:" + oldSource.ID}}
		} else if task.TaskKey == "implement-api" {
			var gap model.TeamGap
			require.NoError(t, s.DB.Where("run_id = ? AND task_id = ? AND state = ?", run.ID, implementation.ID, "open").First(&gap).Error)
			task.ResolvesGapIDs = []string{gap.ID}
			task.InputRefs = []string{"context:" + current.InputSnapshotID}
		}
	}
	for i := range next.Tasks {
		switch next.Tasks[i].TaskKey {
		case "review-api":
			next.Tasks[i].MaxModelSteps = 2
		case "final":
			next.Tasks[i].MaxModelSteps = 3
		}
	}
	stored, err := contexts.Read(ctx, owner, current.InputSnapshotID)
	require.NoError(t, err)
	var envelope dto.TeamContextEnvelope
	require.NoError(t, common.Unmarshal([]byte(stored.EnvelopeJSON), &envelope))
	confirmed, err := confirmedTeamDecompositionBaseline(envelope.Handoff.Content, current.ProjectID)
	require.NoError(t, err)
	require.False(t, confirmed, "semantic proof never rewrites the client baseline")
	accepted, err := acceptedTeamDecompositionRoutingTx(s.DB, *current, envelope)
	require.NoError(t, err)
	require.True(t, accepted)
	foreign := *current
	foreign.OwnerKey = "another-owner"
	accepted, err = acceptedTeamDecompositionRoutingTx(s.DB, foreign, envelope)
	require.NoError(t, err)
	require.False(t, accepted)
	tampered := envelope
	tampered.Handoff.Content = strings.ReplaceAll(tampered.Handoff.Content, "blueprint-full", "blueprint-forged")
	accepted, err = acceptedTeamDecompositionRoutingTx(s.DB, *current, tampered)
	require.NoError(t, err)
	require.False(t, accepted)
	planners := TeamPlannerService{DB: s.DB}
	attempt, _, err := planners.Prepare(ctx, owner, run.ID, "after-semantic-acceptance")
	require.NoError(t, err)
	require.Contains(t, string(attempt.RequestJSON), "decomposition_semantically_accepted")
	claimed, err := planners.Claim(ctx, attempt)
	require.NoError(t, err)
	require.True(t, claimed)
	require.NoError(t, planners.Reserve(ctx, *attempt, 10))
	require.NoError(t, planners.BeginSend(ctx, *attempt, "responses", "scripted-after-gap"))
	body, err := common.Marshal(next)
	require.NoError(t, err)
	response, err := common.Marshal(map[string]any{"status": "completed", "output": []any{map[string]any{"type": "message", "role": "assistant", "status": "completed", "content": []any{map[string]any{"type": "output_text", "text": string(body)}}}}})
	require.NoError(t, err)
	require.NoError(t, planners.Finish(ctx, *attempt, response, true, true, 1))
	require.NoError(t, planners.ProposeStored(ctx, owner, *attempt))
	var proposal model.TeamHandoffCandidate
	require.NoError(t, s.DB.Where("run_id = ? AND kind = ? AND run_version = ? AND state = ?", run.ID, "plan", current.Version, "proposed").First(&proposal).Error)
	commitTeamRoleCandidate(t, s, contexts, owner, &proposal)
	var count int64
	require.NoError(t, s.DB.Model(&model.TeamTask{}).Where("run_id = ? AND purpose = ?", run.ID, teamInitialDecomposition).Count(&count).Error)
	require.EqualValues(t, 1, count)
}

func TestTeamDecompositionContinuationRejectsDriftAndForgedAuthority(t *testing.T) {
	s, _, owner, source, candidate, receipt := decompositionContinuationFixture(t)
	ctx := context.Background()
	require.NoError(t, s.ReconcileQuiescence(ctx, owner, source.RunID, "client1"))
	var row model.TeamContextContinuation
	require.NoError(t, s.DB.Where("run_id = ?", source.RunID).First(&row).Error)
	plan := decompositionContinuationPlan(row, source)
	for _, mutation := range []string{"missing_review", "wrong_reviewer", "review_only", "renamed_task", "changed_goal", "changed_owner", "changed_acceptance", "broadened_write", "repeat_initial"} {
		t.Run(mutation, func(t *testing.T) {
			raw, err := common.Marshal(plan)
			require.NoError(t, err)
			var changed dto.TeamPlan
			require.NoError(t, common.Unmarshal(raw, &changed))
			switch mutation {
			case "missing_review":
				changed.ContextContinuation.Reviews = nil
			case "wrong_reviewer":
				changed.Tasks[0].RoleKey = model.TeamRoleAssistant
			case "review_only":
				changed.Tasks = []dto.TeamPlannedTask{changed.Tasks[0], changed.Tasks[3]}
			case "renamed_task":
				changed.Tasks[1].TaskKey = "implementation-copy"
			case "changed_goal":
				changed.Tasks[1].Goal = "unrelated work"
			case "changed_owner":
				changed.Tasks[1].RoleKey = model.TeamRoleAssistant
			case "changed_acceptance":
				changed.Tasks[1].AcceptanceIDs = []string{"invented"}
			case "broadened_write":
				changed.Tasks[1].WritePaths = []string{"outside"}
			case "repeat_initial":
				changed.Tasks = append(changed.Tasks, initialDecompositionTask())
			}
			_, err = s.ProposePlan(ctx, owner, source.RunID, row.TargetPlanVersion, changed)
			requireTeamContextError(t, err, "team_context_continuation_conflict")
		})
	}
	_, err := s.ProposePlan(ctx, TeamOwner{UserID: owner.UserID + 1, AnswerUserID: "another-owner"}, source.RunID, row.TargetPlanVersion, plan)
	requireTeamContextError(t, err, "team_run_not_found")
	for _, field := range []string{"state", "committed_receipt_id"} {
		t.Run("forged_"+field, func(t *testing.T) {
			value := "proposed"
			original := "accepted"
			if field == "committed_receipt_id" {
				value, original = "other-receipt", receipt.SnapshotID
			}
			require.NoError(t, s.DB.Model(&model.TeamHandoffCandidate{}).Where("id = ?", candidate.ID).Update(field, value).Error)
			_, err := s.ProposePlan(ctx, owner, source.RunID, row.TargetPlanVersion, plan)
			requireTeamContextError(t, err, "team_context_continuation_conflict")
			require.NoError(t, s.DB.Model(&model.TeamHandoffCandidate{}).Where("id = ?", candidate.ID).Update(field, original).Error)
		})
	}
	var proposals int64
	require.NoError(t, s.DB.Model(&model.TeamHandoffCandidate{}).Where("run_id = ? AND run_version = ? AND kind = ?", source.RunID, row.TargetPlanVersion, "plan").Count(&proposals).Error)
	require.Zero(t, proposals)
	current, err := s.Read(ctx, owner, source.RunID)
	require.NoError(t, err)
	stored, err := (TeamContextService{DB: s.DB}).Read(ctx, owner, current.InputSnapshotID)
	require.NoError(t, err)
	var envelope dto.TeamContextEnvelope
	require.NoError(t, common.Unmarshal([]byte(stored.EnvelopeJSON), &envelope))
	var snapshot model.TeamExecutionSnapshot
	require.NoError(t, s.DB.First(&snapshot, "id = ?", current.ConfigSnapshotID).Error)
	var config model.TeamExecutionConfig
	require.NoError(t, common.Unmarshal([]byte(snapshot.ConfigJSON), &config))
	// A continuation carries the factual routine assessment for the already
	// committed heavy-team baseline. The generic validator must accept that
	// complete plan; only a missing or malformed assessment is rejected.
	require.NoError(t, ValidateTeamPlan(plan, config, envelope, stored.ID, 100))
	missingAssessment := plan
	missingAssessment.ComplexityAssessment = nil
	requireTeamContextError(t, ValidateTeamPlan(missingAssessment, config, envelope, stored.ID, 100), "team_complexity_assessment_required")
	require.NoError(t, s.DB.Model(current).Update("max_model_steps", current.StartedModelSteps).Error)
	_, err = s.ProposePlan(ctx, owner, source.RunID, row.TargetPlanVersion, plan)
	require.Error(t, err, "continuation does not replenish the original budget")
}

func TestTeamDecompositionContinuationUnknownWaitsAndCancelCannotResume(t *testing.T) {
	s, _, owner, source, _, _ := decompositionContinuationFixture(t)
	ctx := context.Background()
	require.NoError(t, s.DB.Model(&model.TeamModelStep{}).Where("run_id = ?", source.RunID).Update("state", "unknown").Error)
	requireTeamContextError(t, s.ReconcileQuiescence(ctx, owner, source.RunID, "client1"), "team_operations_unresolved")
	current, err := s.Read(ctx, owner, source.RunID)
	require.NoError(t, err)
	require.Equal(t, source.PlanVersion, current.Version)
	require.Equal(t, "awaiting_quiescence", current.State)
	require.NoError(t, s.Cancel(ctx, owner, source.RunID))
	require.NoError(t, s.DB.Model(&model.TeamModelStep{}).Where("run_id = ?", source.RunID).Update("state", "completed").Error)
	require.NoError(t, s.ReconcileQuiescence(ctx, owner, source.RunID, "client1"))
	current, err = s.Read(ctx, owner, source.RunID)
	require.NoError(t, err)
	require.Equal(t, "canceled", current.State)
	require.Empty(t, current.ContextContinuationID)
}

func TestTeamDecompositionContinuationFailedExpertACKKeepsGapRecovery(t *testing.T) {
	s, _, _, source, candidate, _ := decompositionContinuationFixture(t, true)
	var stored model.TeamTask
	require.NoError(t, s.DB.First(&stored, "id = ?", source.ID).Error)
	require.Equal(t, "blocked", stored.State)
	var accepted model.TeamHandoffCandidate
	require.NoError(t, s.DB.First(&accepted, "id = ?", candidate.ID).Error)
	require.Equal(t, "accepted", accepted.State)
	var count int64
	require.NoError(t, s.DB.Model(&model.TeamContextContinuation{}).Where("run_id = ?", source.RunID).Count(&count).Error)
	require.Zero(t, count)
	require.NoError(t, s.DB.Model(&model.TeamGap{}).Where("run_id = ? AND state = ?", source.RunID, "open").Count(&count).Error)
	require.Positive(t, count)
}

func TestTeamDecompositionContinuationReviewRoleIsNotBlanketPermission(t *testing.T) {
	source := model.TeamTask{ID: "original", Purpose: teamInitialDecomposition, PlanVersion: 1, AcceptanceOwner: model.TeamRoleRegressionTesting}
	receiver := model.TeamTask{PlanVersion: 2, RoleKey: model.TeamRoleRegressionTesting, Specification: `{"task_key":"test-blueprint-work","input_refs":["context:receipt"]}`}
	require.False(t, teamTaskCanReview(source, receiver))
	receiver.Specification = `{"task_key":"review-original","input_refs":["continuation:original"]}`
	require.True(t, teamTaskCanReview(source, receiver))
}
