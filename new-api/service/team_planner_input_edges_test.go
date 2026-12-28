package service

import (
	"context"
	"encoding/json"
	"os"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func deliveryR9Planner(t *testing.T) (TeamPlannerService, TeamRunService, TeamOwner, *model.TeamPlannerAttempt, []byte) {
	t.Helper()
	s, runs, _, owner, attempt := capturedTeamPlannerFixture(t, "testdata/team-planner-delivery-r9-request.json", "e15d98df09126ef790ac000eb1e81c572d77f35c4856b5d3a24ee05c4ac67f45", true)
	raw, err := os.ReadFile("testdata/team-planner-delivery-r9-response.json")
	require.NoError(t, err)
	require.Equal(t, "799cbf8077c1bd816dfd8b968a3c2cf045295437081190ec578dc7b9dc6bed8e", TeamBytesDigest(raw))
	return s, runs, owner, attempt, raw
}

// This is an explicit synthetic model correction for an offline assertion;
// production never supplies these missing sources or increases a task budget.
func completeR9PlanInputs(t *testing.T, raw []byte, contextID string) dto.TeamPlan {
	t.Helper()
	plan, err := ParseTeamPlannerResponse(raw)
	require.NoError(t, err)
	plan.Tasks[2].InputRefs = append(plan.Tasks[2].InputRefs, "context:"+contextID)
	plan.Tasks[2].InputBindings = append(plan.Tasks[2].InputBindings,
		dto.TeamPlannedInputBinding{Key: "requirements", Ref: "file:readme-verification.json"},
		dto.TeamPlannedInputBinding{Key: "verification_environment", Ref: "context:" + contextID},
		dto.TeamPlannedInputBinding{Key: "self_test_results", Ref: "task:delivery-create"})
	plan.Tasks[3].MaxModelSteps = 2
	return *plan
}

func TestTeamPlannerDeliveryR9PreflightKeepsOriginalAndReportsAllGaps(t *testing.T) {
	s, runs, owner, attempt, raw := deliveryR9Planner(t)
	ctx := context.Background()
	plan, err := ParseTeamPlannerResponse(raw)
	require.NoError(t, err)
	require.NoError(t, runs.ValidatePlanClosure(ctx, owner, attempt.RunID, *plan))
	_, err = runs.ProposePlan(ctx, owner, attempt.RunID, attempt.RunVersion, *plan)
	requireTeamContextError(t, err, "team_plan_invalid")
	normalized, audit, err := teamPlannerNormalizeInputEdges(*plan)
	require.NoError(t, err)
	require.Len(t, audit.AddedEdges, 2)
	assert.Equal(t, []string{"delivery-verify"}, plan.Tasks[3].Dependencies, "raw object is not mutated")
	assert.Equal(t, []string{"delivery-verify", "design-docs", "delivery-create"}, normalized.Tasks[3].Dependencies)
	owners := map[string]string{"design-docs": model.TeamRoleMainProgram}
	for _, source := range plan.Tasks {
		for i, target := range plan.Tasks {
			before := teamStringContains(target.Dependencies, source.TaskKey) && teamPlanCanReview(source, target, owners)
			after := teamStringContains(normalized.Tasks[i].Dependencies, source.TaskKey) && teamPlanCanReview(source, normalized.Tasks[i], owners)
			assert.Equal(t, before, after, "assigned review relation must stay unchanged")
		}
	}
	require.NoError(t, runs.ValidatePlanClosure(ctx, owner, attempt.RunID, *normalized))
	finishLiveR5Offline(t, s, attempt, raw)
	cause := s.ProposeStored(ctx, owner, *attempt)
	requireTeamContextError(t, cause, "team_plan_invalid")
	run, err := runs.Read(ctx, owner, attempt.RunID)
	require.NoError(t, err)
	diagnostics, err := teamPlannerPinnedDiagnostics(s.DB.WithContext(ctx), *run, *attempt)
	require.NoError(t, err)
	for _, diagnostic := range []teamPlannerDiagnostic{
		{Path: "$.tasks[3].input_refs[1]", Reason: "task_input_requires_direct_dependency"},
		{Path: "$.tasks[3].input_refs[2]", Reason: "task_input_requires_direct_dependency"},
		{Path: "$.tasks[2].input_bindings", Reason: "missing_role_input:requirements"},
		{Path: "$.tasks[2].input_bindings", Reason: "missing_role_input:verification_environment"},
		{Path: "$.tasks[2].input_bindings", Reason: "missing_role_input:self_test_results"},
		{Path: "$.tasks[3].max_model_steps", Reason: "insufficient_review_report_steps:2"},
	} {
		assert.Contains(t, diagnostics, diagnostic)
	}
	repair, step, err := s.RejectAndPrepareRepair(ctx, owner, *attempt, cause)
	require.NoError(t, err)
	assert.Equal(t, "prepared", step.State)
	for _, text := range []string{"missing_role_input:requirements", "missing_role_input:verification_environment", "missing_role_input:self_test_results", "insufficient_review_report_steps:2"} {
		assert.Contains(t, string(repair.RequestJSON), text)
	}
	assert.Equal(t, attempt.ID, repair.ParentAttemptID)
	var original model.TeamModelStep
	require.NoError(t, s.DB.First(&original, "id = ?", attempt.ID).Error)
	assert.Equal(t, raw, []byte(original.ResponseJSON))
	for _, table := range []any{&model.TeamTask{}, &model.TeamGrant{}, &model.TeamHandoffCandidate{}} {
		var count int64
		require.NoError(t, s.DB.Model(table).Where("run_id = ?", attempt.RunID).Count(&count).Error)
		assert.Zero(t, count)
	}
}

func TestTeamPlannerInputEdgesFreezeAuditedCandidateAndReplay(t *testing.T) {
	s, runs, owner, attempt, raw := deliveryR9Planner(t)
	ctx := context.Background()
	plan := completeR9PlanInputs(t, raw, attempt.InputSnapshotID)
	body, err := common.Marshal(plan)
	require.NoError(t, err)
	response := plannerSchemaResponse(t, string(body))
	finishLiveR5Offline(t, s, attempt, response)
	// A forged trace must roll back both the candidate and its run transition.
	normalized, forged, err := teamPlannerNormalizeInputEdges(plan)
	require.NoError(t, err)
	forged.AttemptID, forged.RequestDigest, forged.ResponseDigest = attempt.ID, attempt.RequestDigest, "wrong-original-response"
	_, err = runs.proposePlan(ctx, owner, attempt.RunID, attempt.RunVersion, *normalized, forged)
	requireTeamContextError(t, err, "team_planner_invalid")
	var absent int64
	require.NoError(t, s.DB.Model(&model.TeamHandoffCandidate{}).Where("run_id = ?", attempt.RunID).Count(&absent).Error)
	assert.Zero(t, absent)
	unchanged, err := runs.Read(ctx, owner, attempt.RunID)
	require.NoError(t, err)
	assert.Equal(t, "planning", unchanged.State)
	require.NoError(t, s.ProposeStored(ctx, owner, *attempt))
	var candidate model.TeamHandoffCandidate
	require.NoError(t, s.DB.First(&candidate, "run_id = ?", attempt.RunID).Error)
	var accepted dto.TeamPlan
	require.NoError(t, common.Unmarshal([]byte(candidate.PlanJSON), &accepted))
	assert.Equal(t, []string{"delivery-verify", "design-docs", "delivery-create"}, accepted.Tasks[3].Dependencies)
	var event model.TeamRunEvent
	require.NoError(t, s.DB.First(&event, "run_id = ? AND kind = ?", attempt.RunID, "planner.plan_normalized").Error)
	var payload struct {
		CandidateID   string                    `json:"candidate_id"`
		Normalization teamPlannerInputEdgeAudit `json:"normalization"`
	}
	require.NoError(t, common.Unmarshal([]byte(event.Payload), &payload))
	assert.Equal(t, candidate.ID, payload.CandidateID)
	assert.Equal(t, attempt.ID, payload.Normalization.AttemptID)
	rawDigest, err := TeamJSONDigest(body)
	require.NoError(t, err)
	assert.Equal(t, rawDigest, payload.Normalization.RawPlanDigest)
	normalizedDigest, err := TeamJSONDigest([]byte(candidate.PlanJSON))
	require.NoError(t, err)
	assert.Equal(t, normalizedDigest, payload.Normalization.NormalizedPlanDigest)
	assert.Len(t, payload.Normalization.AddedEdges, 2)
	var original model.TeamModelStep
	require.NoError(t, s.DB.First(&original, "id = ?", attempt.ID).Error)
	assert.Equal(t, response, []byte(original.ResponseJSON))
	assert.Equal(t, original.ResponseDigest, payload.Normalization.ResponseDigest)
	assert.Equal(t, original.RequestDigest, payload.Normalization.RequestDigest)
	replayed, _, err := s.Prepare(ctx, owner, attempt.RunID, attempt.IdempotencyKey)
	require.NoError(t, err)
	assert.Equal(t, attempt.RequestJSON, replayed.RequestJSON)
	assert.Equal(t, attempt.RequestDigest, replayed.RequestDigest)
	require.NoError(t, s.ProposeStored(ctx, owner, *attempt), "existing candidate recovery must not re-normalize")
	var after model.TeamHandoffCandidate
	require.NoError(t, s.DB.First(&after, "id = ?", candidate.ID).Error)
	assert.Equal(t, candidate, after)
	var count int64
	require.NoError(t, s.DB.Model(&model.TeamRunEvent{}).Where("run_id = ? AND kind = ?", attempt.RunID, "planner.plan_normalized").Count(&count).Error)
	assert.EqualValues(t, 1, count)
	_, err = runs.Read(ctx, TeamOwner{UserID: owner.UserID + 1, AnswerUserID: owner.AnswerUserID}, attempt.RunID)
	require.Error(t, err)
}

func TestTeamPlannerInputEdgesRejectAuthorityChanges(t *testing.T) {
	for _, kind := range []string{"non-ancestor", "missing-source", "cycle", "new-review", "new-design-review", "legacy-prepared"} {
		t.Run(kind, func(t *testing.T) {
			s, _, owner, attempt, raw := deliveryR9Planner(t)
			plan := completeR9PlanInputs(t, raw, attempt.InputSnapshotID)
			switch kind {
			case "non-ancestor":
				plan.Tasks[0].InputRefs = append(plan.Tasks[0].InputRefs, "task:delivery-create")
			case "missing-source":
				plan.Tasks[3].InputRefs = append(plan.Tasks[3].InputRefs, "task:missing")
			case "cycle":
				plan.Tasks[0].Dependencies = []string{"final-closure"}
			case "new-review":
				plan.Tasks[3].RoleKey = model.TeamRoleRegressionTesting
			case "new-design-review":
				plan.Tasks[2].RoleKey = model.TeamRoleMainProgram
				plan.Tasks[2].InputRefs = append(plan.Tasks[2].InputRefs, "task:design-docs")
				plan.Tasks[2].InputBindings = append(plan.Tasks[2].InputBindings, dto.TeamPlannedInputBinding{Key: "accepted_design", Ref: "task:design-docs"})
			case "legacy-prepared":
				var request map[string]json.RawMessage
				require.NoError(t, common.Unmarshal([]byte(attempt.RequestJSON), &request))
				var inputs []struct {
					Role    string `json:"role"`
					Content string `json:"content"`
				}
				require.NoError(t, common.Unmarshal(request["input"], &inputs))
				var view map[string]json.RawMessage
				require.NoError(t, common.Unmarshal([]byte(inputs[0].Content), &view))
				delete(view, "plan_input_edge_policy")
				body, err := common.Marshal(view)
				require.NoError(t, err)
				inputs[0].Content = string(body)
				request["input"], err = common.Marshal(inputs)
				require.NoError(t, err)
				body, err = common.Marshal(request)
				require.NoError(t, err)
				digest, err := TeamJSONDigest(body)
				require.NoError(t, err)
				require.NoError(t, s.DB.Model(&model.TeamPlannerAttempt{}).Where("id = ?", attempt.ID).Updates(map[string]any{"request_json": string(body), "request_digest": digest}).Error)
				require.NoError(t, s.DB.Model(&model.TeamModelStep{}).Where("id = ?", attempt.ID).Updates(map[string]any{"request_json": string(body), "request_digest": digest}).Error)
				attempt.RequestJSON, attempt.RequestDigest = model.TeamDocument(body), digest
				body, err = common.Marshal(plan)
				require.NoError(t, err)
				finishLiveR5Offline(t, s, attempt, plannerSchemaResponse(t, string(body)))
				requireTeamContextError(t, s.ProposeStored(context.Background(), owner, *attempt), "team_plan_invalid")
				return
			}
			before, err := common.Marshal(plan)
			require.NoError(t, err)
			_, _, err = teamPlannerNormalizeInputEdges(plan)
			requireTeamContextError(t, err, "team_plan_invalid")
			after, err := common.Marshal(plan)
			require.NoError(t, err)
			assert.Equal(t, before, after)
		})
	}
}
