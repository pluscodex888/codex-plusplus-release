package service

import (
	"context"
	"os"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func deliveryR8Planner(t *testing.T) (TeamPlannerService, TeamRunService, TeamOwner, *model.TeamPlannerAttempt, []byte) {
	t.Helper()
	s, runs, _, owner, attempt := capturedTeamPlannerFixture(t, "testdata/team-planner-delivery-r8-request.json", "d8cc0cddc23abe08876def0b06fec1488061db242e21d456fef3b3e88bdbdd6b")
	raw, err := os.ReadFile("testdata/team-planner-delivery-r8-response.json")
	require.NoError(t, err)
	require.Equal(t, "51b4e7c583c33492052514ada0804d754cc67ce65ac0a74fa93f3356ad4f3868", TeamBytesDigest(raw))
	return s, runs, owner, attempt, raw
}

func TestTeamPlannerDeliveryR8UnavailableWriterAlternative(t *testing.T) {
	s, runs, owner, attempt, raw := deliveryR8Planner(t)
	ctx := context.Background()
	plan, err := ParseTeamPlannerResponse(raw)
	require.NoError(t, err, "the captured provider response is complete and schema-valid")
	require.NotNil(t, plan.ObjectivesUpdate)
	require.Equal(t, "refine", plan.ObjectivesUpdate.Mode)
	require.Equal(t, []string{"read_file", "write_file", "create_file"}, plan.Tasks[0].AllowedTools)
	var request struct {
		Instructions string
		Input        []struct{ Content string }
	}
	require.NoError(t, common.Unmarshal([]byte(attempt.RequestJSON), &request))
	assert.Contains(t, request.Instructions, `available fixed tools in this frozen context are exactly ["write_file","read_file"]`)
	var view struct{ Context dto.TeamContextEnvelope }
	require.NoError(t, common.Unmarshal([]byte(request.Input[0].Content), &view))
	assert.Empty(t, view.Context.Objectives.BusinessDesignRefs)
	assert.Empty(t, view.Context.Objectives.TechnicalDesignRefs)
	finishLiveR5Offline(t, s, attempt, raw)
	cause := s.ProposeStored(ctx, owner, *attempt)
	requireTeamContextError(t, cause, "team_design_document_invalid")
	before, err := runs.Read(ctx, owner, attempt.RunID)
	require.NoError(t, err)
	diagnostics, err := teamPlannerPinnedDiagnostics(s.DB.WithContext(ctx), *before, *attempt)
	require.NoError(t, err)
	assert.Contains(t, diagnostics, teamPlannerDiagnostic{Path: "$.tasks[0].allowed_tools[2]", Reason: "tool_not_in_frozen_capabilities"})
	assert.Contains(t, diagnostics, teamPlannerDiagnostic{Path: "$.tasks", Reason: "design_document_unavailable_writer_alternative"})
	repair, step, err := s.RejectAndPrepareRepair(ctx, owner, *attempt, cause)
	require.NoError(t, err)
	require.Equal(t, "prepared", step.State)
	assert.Equal(t, attempt.ID, repair.ParentAttemptID)
	assert.EqualValues(t, 1, repair.RepairGeneration)
	assert.Contains(t, string(repair.RequestJSON), "tool_not_in_frozen_capabilities")
	for _, table := range []any{&model.TeamTask{}, &model.TeamGrant{}, &model.TeamHandoffCandidate{}} {
		var count int64
		require.NoError(t, s.DB.Model(table).Where("run_id = ?", attempt.RunID).Count(&count).Error)
		assert.Zero(t, count, "diagnostic projection must not authorize any task")
	}
	var stored model.TeamModelStep
	require.NoError(t, s.DB.First(&stored, "id = ?", attempt.ID).Error)
	assert.Equal(t, string(raw), string(stored.ResponseJSON))
	again, _, err := s.PrepareRepair(ctx, owner, *attempt)
	require.NoError(t, err)
	assert.Equal(t, repair.ID, again.ID, "at most one correction for the original response")
	_, _, err = s.PrepareRepair(ctx, owner, *repair)
	requireTeamContextError(t, err, "team_planner_repair_denied")
	// A synthetic offline model correction narrows only the unavailable name.
	// Production diagnosis never rewrites the stored plan or invokes a model.
	plan.Tasks[0].AllowedTools = []string{"read_file", "write_file"}
	body, err := common.Marshal(plan)
	require.NoError(t, err)
	finishLiveR5Offline(t, s, repair, plannerSchemaResponse(t, string(body)))
	require.NoError(t, s.ProposeStored(ctx, owner, *repair))
	var candidate model.TeamHandoffCandidate
	require.NoError(t, s.DB.First(&candidate, "run_id = ? AND kind = ?", attempt.RunID, "plan").Error)
	var handoff struct{ Objectives dto.TeamObjectiveContext }
	require.NoError(t, common.Unmarshal([]byte(candidate.Content), &handoff))
	assert.Equal(t, []string{"business-design.md"}, handoff.Objectives.BusinessDesignRefs)
	assert.Equal(t, []string{"technical-design.md"}, handoff.Objectives.TechnicalDesignRefs)
	assert.EqualValues(t, 2, handoff.Objectives.Revision)
	assert.Equal(t, view.Context.Objectives.LongTerm, handoff.Objectives.LongTerm)
	var current model.TeamModelStep
	require.NoError(t, s.DB.First(&current, "id = ?", attempt.ID).Error)
	assert.Equal(t, stored, current, "first known response and its accounting remain immutable")
}

func TestTeamPlannerWriterAlternativeCorrectionRetainsAuthority(t *testing.T) {
	for _, kind := range []string{"no-negotiated-writer", "unknown-exec-tool", "wrong-path", "missing-consumer"} {
		t.Run(kind, func(t *testing.T) {
			s, _, owner, attempt, raw := deliveryR8Planner(t)
			plan, err := ParseTeamPlannerResponse(raw)
			require.NoError(t, err)
			switch kind {
			case "no-negotiated-writer":
				plan.Tasks[0].AllowedTools = []string{"read_file", "create_file"}
			case "unknown-exec-tool":
				plan.Tasks[0].AllowedTools = append(plan.Tasks[0].AllowedTools, "exec_command")
			case "wrong-path":
				plan.Tasks[0].WritePaths[0] = "unrelated.md"
			case "missing-consumer":
				plan.Tasks[1].InputBindings[0].Key = "unaccepted_design"
			}
			body, err := common.Marshal(plan)
			require.NoError(t, err)
			response := plannerSchemaResponse(t, string(body))
			finishLiveR5Offline(t, s, attempt, response)
			cause := s.ProposeStored(context.Background(), owner, *attempt)
			requireTeamContextError(t, cause, "team_design_document_invalid")
			_, _, err = s.RejectAndPrepareRepair(context.Background(), owner, *attempt, cause)
			requireTeamContextError(t, err, "team_planner_repair_denied")
			var count int64
			require.NoError(t, s.DB.Model(&model.TeamPlannerAttempt{}).Where("parent_attempt_id = ?", attempt.ID).Count(&count).Error)
			assert.Zero(t, count)
		})
	}
}
