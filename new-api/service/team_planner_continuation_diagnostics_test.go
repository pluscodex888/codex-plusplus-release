package service

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/stretchr/testify/require"
)

func TestTeamPlannerContinuationDiagnosticsPreserveFrozenSource(t *testing.T) {
	raw := []byte(`{"id":"continuation","obligations":[{"task_id":"source","acceptance_ids":["original-id"]}],"source_specifications":{"source":{"goal":"private original goal","acceptance_criteria":["private criterion"]}}}`)
	plan := dto.TeamPlan{Tasks: []dto.TeamPlannedTask{{TaskKey: "replacement", Goal: "changed goal", AcceptanceCriteria: []string{"different"}, AcceptanceIDs: []string{"different-id"}}}, ContextContinuation: &dto.TeamContextContinuationPlan{ID: "continuation", Reassignments: []dto.TeamContextContinuationReassignment{{SourceTaskID: "source", TaskKey: "replacement"}}}}
	before, err := common.Marshal(plan)
	require.NoError(t, err)
	diagnostics := teamPlannerContinuationDiagnostics(plan, raw)
	require.Equal(t, []teamPlannerDiagnostic{
		{"$.tasks[0].goal", "continuation_requires_original_goal"},
		{"$.tasks[0].acceptance_criteria", "continuation_requires_original_acceptance_criteria"},
		{"$.tasks[0].acceptance_ids", "continuation_requires_original_acceptance_ids"},
	}, diagnostics)
	after, err := common.Marshal(plan)
	require.NoError(t, err)
	require.Equal(t, before, after)
	diagnosticJSON, err := common.Marshal(diagnostics)
	require.NoError(t, err)
	require.NotContains(t, string(diagnosticJSON), "private")
	plan.Tasks[0].Goal = "private original goal"
	plan.Tasks[0].AcceptanceCriteria = []string{"private criterion"}
	plan.Tasks[0].AcceptanceIDs = []string{"original-id"}
	require.Empty(t, teamPlannerContinuationDiagnostics(plan, raw))
	require.Empty(t, teamPlannerContinuationDiagnostics(plan, nil))
	plan.ContextContinuation.ID = "another-continuation"
	require.Empty(t, teamPlannerContinuationDiagnostics(plan, raw))
}
