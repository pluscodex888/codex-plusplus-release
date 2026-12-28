package service

import (
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestTeamAssistantLinearProgressPolicyIsScopedAndVersioned(t *testing.T) {
	assistant, err := GetTeamRoleContract(model.TeamRoleAssistant, model.TeamRoleContractVersion)
	require.NoError(t, err)
	require.Equal(t, teamAssistantLinearProgressPolicyVersion, assistant.ProgressPolicyVersion)
	require.Equal(t, teamAssistantLinearProgressRules, assistant.ProgressRules)
	// v2 is additive: the original six rules remain at the front and the
	// ledger/patrol/stagnation rules are carried by the new version.
	require.Len(t, assistant.ProgressRules, len(teamAssistantLinearProgressRules))
	require.Len(t, teamAssistantLinearProgressRules[:6], 6)
	require.Greater(t, len(assistant.ProgressRules), 6)

	mainProgram, err := GetTeamRoleContract(model.TeamRoleMainProgram, model.TeamRoleContractVersion)
	require.NoError(t, err)
	require.Empty(t, mainProgram.ProgressPolicyVersion)
	require.Empty(t, mainProgram.ProgressRules)
}
