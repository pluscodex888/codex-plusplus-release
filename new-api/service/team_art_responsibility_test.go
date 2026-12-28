package service

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestTeamArtGapsKeepARealOwnerAcrossTemplateVersions(t *testing.T) {
	for _, hasLead := range []bool{false, true} {
		config := model.TeamExecutionConfig{TemplateKey: model.TeamTemplateHeavy, Roles: []model.TeamExecutionRole{{RoleKey: model.TeamRoleAssistant}, {RoleKey: model.TeamRoleMainProgram}, {RoleKey: model.TeamRoleArt}, {RoleKey: model.TeamRoleRegressionTesting}}}
		if hasLead {
			config.Roles = append(config.Roles, model.TeamExecutionRole{RoleKey: model.TeamRoleLeadArt})
		}
		for _, kind := range []string{"asset_specification", "asset_export", "asset_manifest", "asset_self_check"} {
			owner, err := ResolveTeamResponsibility(config, kind, "inspect the actual asset and correct the recorded gap")
			require.NoError(t, err)
			expected := model.TeamRoleMainProgram
			if hasLead {
				expected = model.TeamRoleLeadArt
				require.Empty(t, owner.ActingFor)
			} else {
				require.Equal(t, model.TeamRoleLeadArt, owner.ActingFor, "old frozen teams cannot acquire a new role")
			}
			require.Equal(t, expected, owner.ExecutionOwner)
			require.Equal(t, model.TeamRoleAssistant, owner.CoordinatorRole)
			require.Equal(t, model.TeamRoleRegressionTesting, owner.AcceptanceOwner)
		}
		content, err := ResolveTeamResponsibility(config, "asset_content", "correct the source image")
		require.NoError(t, err)
		require.Equal(t, model.TeamRoleArt, content.ExecutionOwner)
		integration, err := ResolveTeamResponsibility(config, "asset_integration", "correct the application asset reference")
		require.NoError(t, err)
		require.Equal(t, model.TeamRoleMainProgram, integration.ExecutionOwner)
	}
}

func TestTeamArtGapResultCannotAssignCuttingToImageOnlyRole(t *testing.T) {
	input := roleBundleFixture(t)
	var config model.TeamExecutionConfig
	require.NoError(t, common.UnmarshalJsonStr(input.Snapshot.ConfigJSON, &config))
	config.Roles = append(config.Roles, model.TeamExecutionRole{RoleKey: model.TeamRoleLeadArt, ContractVersion: model.TeamLeadArtContractVersion, EffectiveModel: "gpt-5.6-sol", ReasoningEffort: "high"})
	body, err := common.Marshal(config)
	require.NoError(t, err)
	input.Snapshot.ConfigJSON, input.Snapshot.Digest = string(body), TeamBytesDigest(body)
	input.Run.ConfigSnapshotDigest = input.Snapshot.Digest
	bundle, err := BuildRoleBundle(input)
	require.NoError(t, err)
	result := dto.TeamRoleResult{SchemaVersion: 1, TaskID: bundle.TaskID, RoleKey: bundle.RoleSnapshot.RoleKey, ContractVersion: bundle.Contract.ContractVersion, InputSnapshotID: bundle.InputSnapshotID, ActivityKind: bundle.ActivityKind,
		Outcome: "needs_input", Summary: "the delivered image still needs exported slices", NextRecipient: model.TeamRoleAssistant,
		Gaps:          []dto.TeamRoleGapProposal{{GapKey: "slices", Kind: "asset_export", MissingItem: "actual component PNG files", Impact: "cannot integrate missing assets", ProposedResolutionOwner: model.TeamRoleArt, NextAction: "inspect source and export required components", ResumeCondition: "verified files and manifest are available"}},
		RemainingWork: []dto.TeamRoleRemainingWork{{Description: "verify exported asset dimensions", ResponsibilityKind: "asset_self_check", NextAction: "record actual inspection evidence"}}}
	validated, err := ValidateTeamRoleResult(*bundle, result, nil)
	require.NoError(t, err)
	require.Len(t, validated.Gaps, 1)
	require.Equal(t, model.TeamRoleLeadArt, validated.Gaps[0].ResolutionOwner)
	require.Equal(t, model.TeamRoleAssistant, validated.Gaps[0].Coordinator)
	require.Len(t, validated.RemainingWork, 1)
	require.Equal(t, model.TeamRoleLeadArt, validated.RemainingWork[0].ExecutionOwner)
	require.False(t, validated.ProjectComplete)
}
