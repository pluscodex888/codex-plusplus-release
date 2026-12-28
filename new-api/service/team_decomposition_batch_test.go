package service

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func decompositionBatchFixture(t *testing.T, total int) (TeamRunService, TeamContextService, TeamOwner, model.TeamTask) {
	t.Helper()
	s, contexts, owner, source, _, _ := decompositionContinuationBaselineFixture(t, func(b *dto.TeamDecompositionBaseline) {
		first := b.Tasks[0]
		for i := 1; i < total; i++ {
			next := first
			next.TaskID = fmt.Sprintf("implement-part-%d", i)
			next.AcceptanceIDs = []string{fmt.Sprintf("part-%d-compatible", i)}
			next.Goal = fmt.Sprintf("implement agreed part %d", i)
			next.Dependencies = []string{b.Tasks[i-1].TaskID}
			b.Tasks = append(b.Tasks, next)
		}
	})
	return s, contexts, owner, source
}

func commitDecompositionBatchPlan(t *testing.T, s TeamRunService, contexts TeamContextService, owner TeamOwner, plan dto.TeamPlan, key string) *model.TeamRun {
	t.Helper()
	ctx := context.Background()
	var row model.TeamContextContinuation
	require.NoError(t, s.DB.First(&row, "id = ?", plan.ContextContinuation.ID).Error)
	run, err := s.Read(ctx, owner, row.RunID)
	require.NoError(t, err)
	require.NoError(t, s.DB.AutoMigrate(&model.TeamPlannerAttempt{}))
	p := TeamPlannerService{DB: s.DB}
	attempt, _, err := p.Prepare(ctx, owner, run.ID, key)
	require.NoError(t, err)
	require.Contains(t, string(attempt.RequestJSON), "pending_blueprint_task_ids")
	claimed, err := p.Claim(ctx, attempt)
	require.NoError(t, err)
	require.True(t, claimed)
	require.NoError(t, p.Reserve(ctx, *attempt, 10))
	require.NoError(t, p.BeginSend(ctx, *attempt, "responses", "scripted-bounded-batch"))
	body, err := common.Marshal(plan)
	require.NoError(t, err)
	response, err := common.Marshal(map[string]any{"status": "completed", "output": []any{map[string]any{"type": "message", "role": "assistant", "status": "completed", "content": []any{map[string]any{"type": "output_text", "text": string(body)}}}}})
	require.NoError(t, err)
	require.NoError(t, p.Finish(ctx, *attempt, response, true, true, 1))
	require.NoError(t, p.ProposeStored(ctx, owner, *attempt))
	var candidate model.TeamHandoffCandidate
	require.NoError(t, s.DB.Where("run_id = ? AND run_version = ? AND kind = ? AND state = ?", run.ID, run.Version, "plan", "proposed").First(&candidate).Error)
	commitTeamRoleCandidate(t, s, contexts, owner, &candidate)
	run, err = s.Read(ctx, owner, run.ID)
	require.NoError(t, err)
	return run
}

func decompositionBatchPlan(row model.TeamContextContinuation, source model.TeamTask, item dto.TeamDecompositionTask, acceptedDependency string) dto.TeamPlan {
	plan := decompositionContinuationPlan(row, source)
	implementation := &plan.Tasks[1]
	implementation.TaskKey, implementation.Goal = item.TaskID, item.Goal
	implementation.AcceptanceIDs = item.AcceptanceIDs
	if acceptedDependency != "" {
		ref := "accepted:" + acceptedDependency
		implementation.InputRefs = append(implementation.InputRefs, ref)
		implementation.InputBindings = []dto.TeamPlannedInputBinding{{Key: "source_code", Ref: ref}}
	}
	plan.Tasks[2].InputRefs = []string{"task:" + item.TaskID}
	plan.Tasks[2].Dependencies = []string{item.TaskID}
	for i := range plan.Tasks {
		plan.Tasks[i].AllowedTools = []string{"exec"}
		plan.Tasks[i].MaxModelSteps = 2
	}
	if row.TriggerKind == teamDecompositionBatch {
		plan.ContextContinuation.Reviews = nil
		plan.Tasks = plan.Tasks[1:]
		plan.Tasks[2].InputRefs = []string{"task:review-api"}
		plan.Tasks[2].Dependencies = []string{"review-api"}
	}
	final := &plan.Tasks[len(plan.Tasks)-1]
	final.InputRefs = append(final.InputRefs, "context:"+row.CommittedReceiptID)
	final.InputBindings = []dto.TeamPlannedInputBinding{{Key: "project_state", Ref: "context:" + row.CommittedReceiptID}}
	return plan
}

// Provider and client are explicit fixtures. Production bundle/operation,
// completed model step, role report, local receipt and review services run.
func executeDecompositionBatchTask(t *testing.T, s TeamRunService, contexts TeamContextService, owner TeamOwner, run model.TeamRun, taskKey string, report bool) (model.TeamTask, *model.TeamModelStep) {
	t.Helper()
	ctx := context.Background()
	var task model.TeamTask
	require.NoError(t, s.DB.Where("run_id = ? AND plan_version = ? AND task_key = ?", run.ID, run.Version, taskKey).First(&task).Error)
	bound, err := s.PrepareRoleBundleFromPlan(ctx, owner, run.ID, task.ID, "fixture-batch-quote", time.Now().Unix()+300)
	require.NoError(t, err)
	require.True(t, bound.Ready, "%s gaps=%v", taskKey, bound.Gaps)
	require.Empty(t, bound.Gaps, "this closed-graph fixture supplies every prerequisite")
	grant, err := s.IssueGrant(ctx, owner, run.ID, task.ID, "client1")
	require.NoError(t, err)
	ids := append([]string{}, bound.AcceptanceIDs...)
	for _, target := range bound.ReviewTargets {
		ids = append(ids, target.AcceptanceIDs...)
	}
	op, err := s.AdmitToolOperation(ctx, owner, grant.GrantID, grant.Token, "client1", "batch-verification-"+task.ID, "exec", []byte(`{"cmd":"fixture bounded blueprint verification"}`))
	require.NoError(t, err)
	verification, err := common.Marshal(map[string]any{"stdout": "fixture verification", "exit_code": 0, "test_outcome": "pass", "acceptance_ids": ids})
	require.NoError(t, err)
	require.NoError(t, s.RecordToolResult(ctx, owner, op.ID, "client1", verification, "completed"))
	require.NoError(t, s.DB.First(op, "id = ?", op.ID).Error)
	var step *model.TeamModelStep
	for _, target := range bound.ReviewTargets {
		step = reviewTeamRoleFixture(t, s, owner, grant, target.TaskID, op.ID, "review-"+target.TaskID)
	}
	if report {
		result := dto.TeamRoleResult{SchemaVersion: 1, TaskID: task.ID, RoleKey: task.RoleKey, ContractVersion: model.TeamRoleContractVersion,
			InputSnapshotID: bound.InputSnapshotID, ActivityKind: bound.ActivityKind, Outcome: "delivered", Summary: "actual scripted batch delivery",
			NextRecipient: bound.Responsibility.AcceptanceOwner, Evidence: []dto.TeamRoleEvidence{{Source: "tool_journal", Version: op.ResultDigest, ActualResultRef: "operation:" + op.ID}}}
		for _, id := range bound.AcceptanceIDs {
			result.TestResults = append(result.TestResults, dto.TeamRoleTestResult{AcceptanceID: id, Status: "pass", EvidenceRef: "operation:" + op.ID})
		}
		body, err := common.Marshal(result)
		require.NoError(t, err)
		step = teamCompletedJSONStep(t, s, owner, grant, "batch-report-"+task.ID, body)
		candidate, err := s.SubmitRoleResult(ctx, owner, run.ID, TeamRoleSubmitRequest{GrantID: grant.GrantID, GrantToken: grant.Token, ClientInstanceID: "client1", ModelStepID: step.ID, Result: body})
		require.NoError(t, err)
		commitTeamRoleCandidate(t, s, contexts, owner, candidate)
	}
	return task, step
}

func executeDecompositionBatch(t *testing.T, s TeamRunService, contexts TeamContextService, owner TeamOwner, run model.TeamRun, item string, initial bool) (model.TeamTask, *model.TeamModelStep) {
	t.Helper()
	if initial {
		executeDecompositionBatchTask(t, s, contexts, owner, run, "review-blueprint", true)
	}
	executeDecompositionBatchTask(t, s, contexts, owner, run, item, true)
	executeDecompositionBatchTask(t, s, contexts, owner, run, "review-api", true)
	return executeDecompositionBatchTask(t, s, contexts, owner, run, "final", false)
}

func TestTeamDecompositionBatchActualAdvancePreservesFullBlueprintAndBudget(t *testing.T) {
	ctx := context.Background()
	s, contexts, owner, source := decompositionBatchFixture(t, 33)
	require.NoError(t, s.ReconcileQuiescence(ctx, owner, source.RunID, "client1"))
	run, err := s.Read(ctx, owner, source.RunID)
	require.NoError(t, err)
	progress, err := readTeamDecompositionProgressTx(s.DB, *run)
	require.NoError(t, err)
	require.Len(t, progress.Baseline.Tasks, 33)
	var row model.TeamContextContinuation
	require.NoError(t, s.DB.First(&row, "id = ?", run.ContextContinuationID).Error)
	plan := decompositionBatchPlan(row, source, progress.Baseline.Tasks[0], "")
	run = commitDecompositionBatchPlan(t, s, contexts, owner, plan, "batch-one")
	final, step := executeDecompositionBatch(t, s, contexts, owner, *run, "implement-api", true)
	require.NoError(t, s.DB.Model(&model.TeamModelStep{}).Where("id = ?", step.ID).Update("state", "unknown").Error)
	_, err = s.AdvanceDecompositionBatch(ctx, owner, run.ID, final.ID, step.ID)
	require.Error(t, err, "an unknown finalizer response cannot authorize another paid batch")
	require.NoError(t, s.DB.Model(&model.TeamModelStep{}).Where("id = ?", step.ID).Update("state", "completed").Error)
	_, err = s.ProposeProjectCompletion(ctx, owner, run.ID, final.ID, step.ID)
	requireTeamContextError(t, err, "team_project_not_ready")
	before, err := s.Read(ctx, owner, run.ID)
	require.NoError(t, err)
	advance, err := s.AdvanceDecompositionBatch(ctx, owner, run.ID, final.ID, step.ID)
	require.NoError(t, err)
	require.True(t, advance.Handled)
	require.Equal(t, 32, advance.RemainingTasks)
	require.Equal(t, "awaiting_quiescence", advance.State)
	replay, err := s.AdvanceDecompositionBatch(ctx, owner, run.ID, final.ID, step.ID)
	require.NoError(t, err)
	require.Equal(t, advance, replay)
	_, err = s.AdvanceDecompositionBatch(ctx, owner, run.ID, final.ID, "invented")
	require.Error(t, err)
	_, err = s.AdvanceDecompositionBatch(ctx, TeamOwner{UserID: 900, AnswerUserID: "foreign"}, run.ID, final.ID, step.ID)
	require.Error(t, err)
	require.NoError(t, s.ReconcileQuiescence(ctx, owner, run.ID, "client1"))
	after, err := s.Read(ctx, owner, run.ID)
	require.NoError(t, err)
	require.Equal(t, before.Version+1, after.Version)
	require.Equal(t, before.MaxModelSteps, after.MaxModelSteps)
	require.Equal(t, before.StartedModelSteps, after.StartedModelSteps)
	require.Equal(t, before.MaxCostQuota, after.MaxCostQuota)
	require.Equal(t, before.SettledQuota, after.SettledQuota)
	row = model.TeamContextContinuation{}
	require.NoError(t, s.DB.First(&row, "id = ?", after.ContextContinuationID).Error)
	progress, err = readTeamDecompositionProgressTx(s.DB, *after)
	require.NoError(t, err)
	require.Len(t, progress.Baseline.Tasks, 33)
	require.Len(t, progress.Pending, 32)
	var acceptedSubmission model.TeamRoleSubmission
	require.NoError(t, s.DB.Where("task_id = ?", progress.Accepted["implement-api"]).First(&acceptedSubmission).Error)
	require.NoError(t, s.DB.Model(&acceptedSubmission).Update("state", "locally_committed").Error)
	_, err = readTeamDecompositionProgressTx(s.DB, *after)
	requireTeamContextError(t, err, "team_accepted_source_invalid")
	require.NoError(t, s.DB.Model(&acceptedSubmission).Update("state", "accepted").Error)
	second := decompositionBatchPlan(row, source, progress.Baseline.Tasks[1], progress.Accepted["implement-api"])
	bad := second
	bad.Tasks = append([]dto.TeamPlannedTask{}, second.Tasks...)
	bad.Tasks[0].InputBindings = nil
	_, err = s.ProposePlan(ctx, owner, run.ID, after.Version, bad)
	require.Error(t, err, "cross-batch dependency requires verifiable accepted binding")
	run = commitDecompositionBatchPlan(t, s, contexts, owner, second, "batch-two")
	var candidate model.TeamHandoffCandidate
	require.NoError(t, s.DB.First(&candidate, "id = ?", run.AcceptedCandidateID).Error)
	var content map[string]json.RawMessage
	require.NoError(t, common.Unmarshal([]byte(candidate.Content), &content))
	var baseline dto.TeamDecompositionBaseline
	require.NoError(t, common.Unmarshal(content["decomposition_baseline"], &baseline))
	require.Len(t, baseline.Tasks, 33, "the client ACK never replaces the full blueprint with this batch")
	require.Equal(t, progress.Baseline.Digest, baseline.Digest)
	require.Contains(t, string(content["decomposition_progress"]), `"remaining_tasks":32`)
	final, step = executeDecompositionBatch(t, s, contexts, owner, *run, "implement-part-1", false)
	advance, err = s.AdvanceDecompositionBatch(ctx, owner, run.ID, final.ID, step.ID)
	require.NoError(t, err)
	require.Equal(t, 31, advance.RemainingTasks)
	var count int64
	require.NoError(t, s.DB.Model(&model.TeamContextContinuation{}).Where("run_id = ? AND trigger_kind = ?", run.ID, teamDecompositionBatch).Count(&count).Error)
	require.EqualValues(t, 2, count)
	require.NoError(t, s.DB.Model(&model.TeamTask{}).Where("run_id = ? AND purpose = ?", run.ID, teamInitialDecomposition).Count(&count).Error)
	require.EqualValues(t, 1, count)
}

func TestTeamDecompositionBatchFinalProjectIncludesAllAcceptedBatches(t *testing.T) {
	ctx := context.Background()
	s, contexts, owner, source := decompositionBatchFixture(t, 2)
	var final model.TeamTask
	var finalStep *model.TeamModelStep
	var run *model.TeamRun
	for batch := 0; batch < 2; batch++ {
		require.NoError(t, s.ReconcileQuiescence(ctx, owner, source.RunID, "client1"))
		var err error
		run, err = s.Read(ctx, owner, source.RunID)
		require.NoError(t, err)
		p, err := readTeamDecompositionProgressTx(s.DB, *run)
		require.NoError(t, err)
		var row model.TeamContextContinuation
		require.NoError(t, s.DB.First(&row, "id = ?", run.ContextContinuationID).Error)
		plan := decompositionBatchPlan(row, source, p.Baseline.Tasks[batch], p.Accepted["implement-api"])
		run = commitDecompositionBatchPlan(t, s, contexts, owner, plan, fmt.Sprintf("complete-batch-%d", batch))
		final, finalStep = executeDecompositionBatch(t, s, contexts, owner, *run, p.Baseline.Tasks[batch].TaskID, batch == 0)
		advanced, err := s.AdvanceDecompositionBatch(ctx, owner, run.ID, final.ID, finalStep.ID)
		require.NoError(t, err)
		require.Equal(t, batch == 0, advanced.Handled)
	}
	completion, err := s.ProposeProjectCompletion(ctx, owner, run.ID, final.ID, finalStep.ID)
	require.NoError(t, err)
	var content map[string]json.RawMessage
	require.NoError(t, common.Unmarshal([]byte(completion.Content), &content))
	require.Contains(t, string(content["decomposition_progress"]), `"remaining_tasks":0`)
	require.Contains(t, string(content["decomposition_progress"]), `"project_complete":false`, "the candidate still requires the client history ACK")
	var outcome struct {
		Deliveries []struct {
			TaskKey string `json:"task_key"`
		} `json:"deliveries"`
	}
	require.NoError(t, common.Unmarshal(content["project_outcome"], &outcome))
	keys := []string{}
	for _, delivery := range outcome.Deliveries {
		keys = append(keys, delivery.TaskKey)
	}
	require.Contains(t, keys, "implement-api")
	require.Contains(t, keys, "implement-part-1")
	base, err := contexts.Read(ctx, owner, completion.BaseReceiptID)
	require.NoError(t, err)
	var envelope dto.TeamContextEnvelope
	require.NoError(t, common.Unmarshal([]byte(base.EnvelopeJSON), &envelope))
	var steps []model.TeamModelStep
	require.NoError(t, s.DB.Where("run_id = ? AND state = ?", run.ID, "completed").Order("sequence").Find(&steps).Error)
	items := []json.RawMessage{}
	for _, step := range steps {
		var response struct {
			Output []json.RawMessage `json:"output"`
		}
		require.NoError(t, common.Unmarshal([]byte(step.ResponseJSON), &response))
		items = append(items, response.Output...)
	}
	envelope.BaseContextReceiptID, envelope.BaseDigest = base.ID, base.Digest
	envelope.IdempotencyKey = "all-batch-local-history"
	envelope.History = dto.TeamContextHistory{Mode: "delta", BaseSnapshotID: base.ID, Items: items}
	envelope.Handoff = dto.TeamContextHandoff{Epoch: envelope.Handoff.Epoch, Revision: envelope.Handoff.Revision + 1, Content: string(completion.Content), PayloadDigest: completion.PayloadDigest, FileDigest: completion.FileDigest}
	receipt, err := contexts.Submit(ctx, owner, encodeTeamContext(t, envelope))
	require.NoError(t, err)
	require.NoError(t, s.AcceptHandoff(ctx, owner, run.ID, completion.ID, completion.CommitID, receipt.SnapshotID))
	run, err = s.Read(ctx, owner, run.ID)
	require.NoError(t, err)
	require.Equal(t, "completed", run.State)
}

func TestTeamDecompositionBatchBudgetExhaustionCannotCompleteOrReplenish(t *testing.T) {
	ctx := context.Background()
	s, contexts, owner, source := decompositionBatchFixture(t, 2)
	require.NoError(t, s.ReconcileQuiescence(ctx, owner, source.RunID, "client1"))
	run, err := s.Read(ctx, owner, source.RunID)
	require.NoError(t, err)
	var row model.TeamContextContinuation
	require.NoError(t, s.DB.First(&row, "id = ?", run.ContextContinuationID).Error)
	progress, err := readTeamDecompositionProgressTx(s.DB, *run)
	require.NoError(t, err)
	run = commitDecompositionBatchPlan(t, s, contexts, owner, decompositionBatchPlan(row, source, progress.Baseline.Tasks[0], ""), "budget-batch")
	final, step := executeDecompositionBatch(t, s, contexts, owner, *run, "implement-api", true)
	run, err = s.Read(ctx, owner, run.ID)
	require.NoError(t, err)
	require.NoError(t, s.DB.Model(run).Update("max_model_steps", run.StartedModelSteps).Error)
	result, err := s.AdvanceDecompositionBatch(ctx, owner, run.ID, final.ID, step.ID)
	require.NoError(t, err)
	require.True(t, result.Handled)
	require.Equal(t, "awaiting_user", result.State)
	require.Equal(t, "decomposition_budget_required", result.NextAction)
	require.Equal(t, 1, result.RemainingTasks)
	replay, err := s.AdvanceDecompositionBatch(ctx, owner, run.ID, final.ID, step.ID)
	require.NoError(t, err)
	require.Equal(t, result, replay)
	current, err := s.Read(ctx, owner, run.ID)
	require.NoError(t, err)
	require.Equal(t, run.Version, current.Version)
	require.Equal(t, run.StartedModelSteps, current.MaxModelSteps)
	require.Equal(t, run.SettledQuota, current.SettledQuota)
	var count int64
	require.NoError(t, s.DB.Model(&model.TeamContextContinuation{}).Where("run_id = ? AND trigger_kind = ?", run.ID, teamDecompositionBatch).Count(&count).Error)
	require.Zero(t, count)
}

func TestTeamDecompositionContinuationBatchReassignmentKeepsStableID(t *testing.T) {
	ctx := context.Background()
	s, contexts, owner, source, _, _ := decompositionContinuationBaselineFixture(t, func(b *dto.TeamDecompositionBaseline) {
		independent := b.Tasks[0]
		independent.TaskID, independent.Goal = "independent-original", "another original obligation"
		independent.AcceptanceIDs = []string{"independent-compatible"}
		b.Tasks = append(b.Tasks, independent)
	})
	require.NoError(t, s.ReconcileQuiescence(ctx, owner, source.RunID, "client1"))
	run, err := s.Read(ctx, owner, source.RunID)
	require.NoError(t, err)
	var row model.TeamContextContinuation
	require.NoError(t, s.DB.First(&row, "id = ?", run.ContextContinuationID).Error)
	plan := decompositionContinuationPlan(row, source)
	run = commitDecompositionBatchPlan(t, s, contexts, owner, plan, "stable-original")
	var original model.TeamTask
	require.NoError(t, s.DB.Where("run_id = ? AND task_key = ? AND plan_version = ?", run.ID, "implement-api", run.Version).First(&original).Error)
	independent := plan.Tasks[1]
	independent.TaskKey, independent.Goal = "independent-original", "another original obligation"
	independent.AcceptanceIDs = []string{"independent-compatible"}
	plan.Tasks = append(plan.Tasks, independent)
	plan.ContextContinuation.Reassignments = []dto.TeamContextContinuationReassignment{{SourceTaskID: original.ID, TaskKey: "implement-api"}}
	_, _, err = validateTeamDecompositionContinuationPlanTx(s.DB, *run, &row, plan)
	require.NoError(t, err, "the blueprint-specific gate allows retaining an original stable obligation")
	plan.Tasks[1].TaskKey = "renamed-repair"
	plan.ContextContinuation.Reassignments[0].TaskKey = "renamed-repair"
	_, _, err = validateTeamDecompositionContinuationPlanTx(s.DB, *run, &row, plan)
	requireTeamContextError(t, err, "team_context_continuation_conflict")
}
