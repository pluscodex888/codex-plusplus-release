package model

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Seed the previous seven-role shape without passing through the new seeder.
func seedHistoricalHeavyTemplate(t *testing.T, revision int64) TeamTemplate {
	t.Helper()
	template := TeamTemplate{TemplateKey: TeamTemplateHeavy, Name: "重型团队", Description: "历史大型团队", Enabled: true, Revision: revision, ContractVersion: TeamRoleContractVersion}
	require.NoError(t, DB.Create(&template).Error)
	for _, definition := range builtInTeamTemplateDefinitions() {
		if definition.Key != TeamTemplateHeavy {
			continue
		}
		for _, def := range definition.Roles {
			if def.Key == TeamRoleLeadArt {
				continue
			}
			order := def.SortOrder
			if order > 5 {
				order--
			}
			role := TeamTemplateRole{TemplateID: template.ID, RoleKey: def.Key, Name: def.Name, Description: def.Description, DefaultModel: def.DefaultModel, DefaultReasoningEffort: def.DefaultReasoningEffort, BaseRole: def.BaseRole, ModelChangeable: def.ModelChangeable, SortOrder: order}
			require.NoError(t, DB.Create(&role).Error)
		}
	}
	return template
}

func TestLeadArtTemplateRevisionPreservesHistoricalHeavyInstances(t *testing.T) {
	for _, oldRevision := range []int64{1, 7} {
		t.Run(string(rune('0'+oldRevision)), func(t *testing.T) {
			setupTeamTestState(t)
			seedHistoricalHeavyTemplate(t, oldRevision)
			ctx := context.Background()
			team, _, err := CreateTeamForUser(ctx, 8601, TeamTemplateHeavy, "用户自定义团队", "保留用户描述")
			require.NoError(t, err)
			_, err = UpdateTeamRoleModel(ctx, team.ID, team.UserID, TeamRoleArt, "custom-image-model")
			require.NoError(t, err)
			_, err = UpdateTeamRoleDisplayName(ctx, team.ID, team.UserID, TeamRoleTechnicalExpert, "我的专家")
			require.NoError(t, err)
			beforeTeam, beforeRoles, err := GetTeamByIDForUser(ctx, team.ID, team.UserID)
			require.NoError(t, err)
			before, oldConfig, err := GetTeamExecutionSnapshot(ctx, team.ID, team.UserID)
			require.NoError(t, err)
			require.Len(t, oldConfig.Roles, 7)
			for i := 0; i < 2; i++ {
				require.NoError(t, EnsureBuiltInTeamTemplates())
				require.NoError(t, EnsureDefaultTeamsForUser(team.UserID))
			}
			afterTeam, afterRoles, err := GetTeamByIDForUser(ctx, team.ID, team.UserID)
			require.NoError(t, err)
			assert.Equal(t, beforeTeam, afterTeam)
			assert.Equal(t, beforeRoles, afterRoles)
			after, _, err := GetTeamExecutionSnapshot(ctx, team.ID, team.UserID)
			require.NoError(t, err)
			assert.Equal(t, before, after, "automatic seeding cannot rewrite a frozen historical instance")
			historical, _, err := GetTeamExecutionSnapshotByID(ctx, before.ID, team.ID, team.UserID)
			require.NoError(t, err)
			assert.Equal(t, before, historical)
			assert.NotNil(t, findTeamRole(afterRoles, TeamRoleTechnicalExpert))
			assert.Nil(t, findTeamRole(afterRoles, TeamRoleLeadArt))
			template, roles, err := GetTeamTemplateByKey(ctx, TeamTemplateHeavy)
			require.NoError(t, err)
			assert.Equal(t, oldRevision+1, template.Revision)
			assert.Equal(t, TeamHeavyLeadArtTemplateContract, template.ContractVersion)
			require.Len(t, roles, 8)
			_, err = UpdateTeamRoleModel(ctx, team.ID, team.UserID, TeamRoleMainProgram, "later-custom-coder")
			require.NoError(t, err)
			_, current, err := GetTeamExecutionSnapshot(ctx, team.ID, team.UserID)
			require.NoError(t, err)
			require.Len(t, current.Roles, 7, "normal user edits must not opt the instance into the new role")
			for _, role := range current.Roles {
				assert.Equal(t, TeamRoleContractVersion, role.ContractVersion)
			}
		})
	}
}

func TestLeadArtLegacyWithoutSnapshotCapturesOnlyExistingRoles(t *testing.T) {
	setupTeamTestState(t)
	template := seedHistoricalHeavyTemplate(t, 1)
	team := Team{UserID: 8602, TemplateID: template.ID, TemplateKey: template.TemplateKey, Name: "legacy", Description: "old", DefaultName: template.Name, TemplateRevision: 1}
	require.NoError(t, DB.Create(&team).Error)
	var oldRoles []TeamTemplateRole
	require.NoError(t, DB.Where("template_id = ?", template.ID).Find(&oldRoles).Error)
	require.NoError(t, createTeamRolesTx(DB, team, oldRoles))
	require.NoError(t, EnsureBuiltInTeamTemplates())
	snapshot, config, err := GetTeamExecutionSnapshot(context.Background(), team.ID, team.UserID)
	require.NoError(t, err)
	assert.EqualValues(t, 1, snapshot.TemplateRevision)
	require.Len(t, config.Roles, 7)
	for _, role := range config.Roles {
		assert.NotEqual(t, TeamRoleLeadArt, role.RoleKey)
	}
}

func TestLeadArtNewHeavySnapshotAndOtherTemplates(t *testing.T) {
	setupTeamTestState(t)
	require.NoError(t, EnsureDefaultTeamsForUser(8603))
	ctx := context.Background()
	teams, roles, err := ListTeamsForUser(ctx, 8603)
	require.NoError(t, err)
	require.Len(t, teams, 3)
	for _, team := range teams {
		_, config, err := GetTeamExecutionSnapshot(ctx, team.ID, team.UserID)
		require.NoError(t, err)
		if team.TemplateKey != TeamTemplateHeavy {
			require.Len(t, config.Roles, 5)
			assert.Nil(t, findTeamRole(roles[team.ID], TeamRoleLeadArt))
			for _, role := range config.Roles {
				assert.Equal(t, TeamRoleContractVersion, role.ContractVersion)
			}
			continue
		}
		assert.EqualValues(t, 2, team.TemplateRevision)
		require.Len(t, config.Roles, 8)
		lead := findTeamRole(roles[team.ID], TeamRoleLeadArt)
		require.NotNil(t, lead)
		assert.Equal(t, "gpt-5.6-sol", lead.DefaultModel)
		assert.Equal(t, "high", lead.DefaultReasoningEffort)
		assert.Equal(t, "gpt-image-2", findTeamRole(roles[team.ID], TeamRoleArt).DefaultModel)
		for _, role := range config.Roles {
			want := TeamRoleContractVersion
			if role.RoleKey == TeamRoleLeadArt {
				want = TeamLeadArtContractVersion
			}
			assert.Equal(t, want, role.ContractVersion)
		}
		before, _, err := GetTeamExecutionSnapshot(ctx, team.ID, team.UserID)
		require.NoError(t, err)
		require.NoError(t, EnsureDefaultTeamsForUser(team.UserID))
		after, _, err := GetTeamExecutionSnapshot(ctx, team.ID, team.UserID)
		require.NoError(t, err)
		assert.Equal(t, before, after)
	}
}
