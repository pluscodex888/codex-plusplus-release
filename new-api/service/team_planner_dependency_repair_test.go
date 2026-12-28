package service

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func deliveryR4Planner(t *testing.T) (TeamPlannerService, TeamRunService, TeamOwner, *model.TeamPlannerAttempt, []byte) {
	t.Helper()
	s, runs, _, owner, attempt := capturedTeamPlannerFixture(t, "testdata/team-planner-delivery-r4-request.json", "40f686bfc50bb2da08e153a0a51d1861f4bad47dc624bf59b7383557a9243071")
	raw, err := os.ReadFile("testdata/team-planner-delivery-r4-response.json")
	require.NoError(t, err)
	require.Equal(t, "ccaeac37f4fd6de93e0c33e63e7356170c7b6c9a38f0c85c5f596b61a70c1fa6", TeamBytesDigest(raw))
	return s, runs, owner, attempt, raw
}

func TestTeamPlannerDeliveryR4DependencyCorrection(t *testing.T) {
	s, runs, owner, attempt, raw := deliveryR4Planner(t)
	ctx := context.Background()
	finishLiveR5Offline(t, s, attempt, raw)
	cause := s.ProposeStored(ctx, owner, *attempt)
	requireTeamContextError(t, cause, "team_design_document_invalid")
	repair, _, err := s.RejectAndPrepareRepair(ctx, owner, *attempt, cause)
	require.NoError(t, err)
	require.NotNil(t, repair)
	for _, reason := range []string{"dependency_requires_literal_task_key", "task_cannot_bind_its_own_future_output", "design_document_dependency_links_require_correction"} {
		assert.Contains(t, string(repair.RequestJSON), reason)
	}
	var stored model.TeamModelStep
	require.NoError(t, s.DB.First(&stored, "id = ?", attempt.ID).Error)
	assert.Equal(t, string(raw), string(stored.ResponseJSON))
	for _, table := range []any{&model.TeamTask{}, &model.TeamGrant{}, &model.TeamHandoffCandidate{}} {
		var count int64
		require.NoError(t, s.DB.Model(table).Where("run_id = ?", attempt.RunID).Count(&count).Error)
		assert.Zero(t, count)
	}
	run, err := runs.Read(ctx, owner, attempt.RunID)
	require.NoError(t, err)
	assert.EqualValues(t, 120, run.SettledQuota) // local synthetic accounting only
	plan, err := ParseTeamPlannerResponse(raw)
	require.NoError(t, err)
	require.NotNil(t, plan.ObjectivesUpdate)
	// A local replacement fixture proves the ordinary unchanged validator can
	// accept the corrected links. It is never sent to the real provider.
	for i := range plan.Tasks {
		for j, dependency := range plan.Tasks[i].Dependencies {
			plan.Tasks[i].Dependencies[j] = strings.TrimPrefix(dependency, "task:")
		}
	}
	require.Equal(t, "main-delivery", plan.Tasks[1].TaskKey)
	require.Len(t, plan.Tasks[1].InputBindings, 3)
	require.Equal(t, "task:main-delivery", plan.Tasks[1].InputBindings[2].Ref)
	plan.Tasks[1].InputBindings = plan.Tasks[1].InputBindings[:2]
	encoded, err := common.Marshal(plan)
	require.NoError(t, err)
	finishLiveR5Offline(t, s, repair, plannerSchemaResponse(t, string(encoded)))
	require.NoError(t, s.ProposeStored(ctx, owner, *repair))
	var after model.TeamModelStep
	require.NoError(t, s.DB.First(&after, "id = ?", attempt.ID).Error)
	assert.Equal(t, stored, after)
}

func TestTeamPlannerDependencyProjectionCannotRelaxAuthority(t *testing.T) {
	for _, kind := range []string{"wrong-path", "wrong-role", "unknown-dependency", "self-in-inputs", "unavailable-tool"} {
		t.Run(kind, func(t *testing.T) {
			s, _, owner, attempt, raw := deliveryR4Planner(t)
			plan, err := ParseTeamPlannerResponse(raw)
			require.NoError(t, err)
			switch kind {
			case "wrong-path":
				plan.Tasks[0].WritePaths[0] = "unrelated.md"
			case "wrong-role":
				plan.Tasks[0].RoleKey = model.TeamRoleMainProgram
			case "unknown-dependency":
				plan.Tasks[1].Dependencies[0] = "task:missing-design"
			case "self-in-inputs":
				plan.Tasks[1].InputRefs = append(plan.Tasks[1].InputRefs, "task:main-delivery")
			case "unavailable-tool":
				plan.Tasks[0].AllowedTools = append(plan.Tasks[0].AllowedTools, "exec_command")
			}
			encoded, err := common.Marshal(plan)
			require.NoError(t, err)
			finishLiveR5Offline(t, s, attempt, plannerSchemaResponse(t, string(encoded)))
			require.Error(t, s.ProposeStored(context.Background(), owner, *attempt))
			repair, _, err := s.RejectAndPrepareRepair(context.Background(), owner, *attempt, teamDesignInvalid())
			requireTeamContextError(t, err, "team_planner_repair_denied")
			assert.Nil(t, repair)
		})
	}
}

func TestTeamPlannerLiteralPrefixedKeyIsNotReinterpreted(t *testing.T) {
	plan := dto.TeamPlan{Tasks: []dto.TeamPlannedTask{{TaskKey: "source"}, {TaskKey: "task:source"}, {TaskKey: "consumer", Dependencies: []string{"task:source"}}}}
	assert.False(t, projectTeamPlannerDependencyLinks(&plan))
	assert.Equal(t, []string{"task:source"}, plan.Tasks[2].Dependencies)
}

func TestTeamPlannerRepairMarkerSurvivesDiagnosticLimit(t *testing.T) {
	s, _, owner, attempt, raw := deliveryR4Planner(t)
	plan, err := ParseTeamPlannerResponse(raw)
	require.NoError(t, err)
	// The real response already has six detail diagnostics. Add two more of
	// the same proven removable self bindings to fill the display budget.
	for _, key := range []string{"optional_x", "optional_y"} {
		binding := plan.Tasks[1].InputBindings[2]
		binding.Key = key
		plan.Tasks[1].InputBindings = append(plan.Tasks[1].InputBindings, binding)
	}
	encoded, err := common.Marshal(plan)
	require.NoError(t, err)
	finishLiveR5Offline(t, s, attempt, plannerSchemaResponse(t, string(encoded)))
	cause := s.ProposeStored(context.Background(), owner, *attempt)
	requireTeamContextError(t, cause, "team_design_document_invalid")
	repair, _, err := s.RejectAndPrepareRepair(context.Background(), owner, *attempt, cause)
	require.NoError(t, err)
	require.NotNil(t, repair)
	assert.Contains(t, string(repair.RequestJSON), "design_document_dependency_links_require_correction")
	// Retry the rejected attempt through the same authoritative API: it may
	// recover the original single repair but must never allocate another one.
	recovered, _, err := s.RejectAndPrepareRepair(context.Background(), owner, *attempt, cause)
	require.NoError(t, err)
	require.NotNil(t, recovered)
	assert.Equal(t, repair.ID, recovered.ID)
}
