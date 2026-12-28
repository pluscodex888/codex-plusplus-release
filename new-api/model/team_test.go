package model

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setupTeamTestState(t *testing.T) {
	t.Helper()
	require.NoError(t, DB.AutoMigrate(&TeamTemplate{}, &TeamTemplateRole{}, &Team{}, &TeamRole{}, &TeamExecutionSnapshot{}))
	cleanup := func() {
		DB.Exec("DELETE FROM team_execution_snapshots")
		DB.Exec("DELETE FROM team_roles")
		DB.Exec("DELETE FROM teams")
		DB.Exec("DELETE FROM team_template_roles")
		DB.Exec("DELETE FROM team_templates")
	}
	cleanup()
	t.Cleanup(func() {
		cleanup()
		DB.Exec("DELETE FROM users WHERE username = ?", "team-registration-user")
	})
}

func TestBuiltInTeamTemplatesMatchProductContract(t *testing.T) {
	setupTeamTestState(t)
	require.NoError(t, EnsureBuiltInTeamTemplates())

	templates, rolesByTemplate, err := ListTeamTemplates(context.Background())
	require.NoError(t, err)
	require.Len(t, templates, 3)

	roleCounts := map[string]int{
		TeamTemplateSmallElite: 5,
		TeamTemplateMedium:     5,
		TeamTemplateHeavy:      8,
	}
	for _, template := range templates {
		assert.Len(t, rolesByTemplate[template.ID], roleCounts[template.TemplateKey])
		assert.NotEmpty(t, template.Description)
	}

	small, smallRoles, err := GetTeamTemplateByKey(context.Background(), TeamTemplateSmallElite)
	require.NoError(t, err)
	require.NotNil(t, small)
	mainRole := findTemplateRole(smallRoles, TeamRoleMainProgram)
	require.NotNil(t, mainRole)
	assert.Equal(t, "gpt-6.1-sol", mainRole.DefaultModel)
	assert.Equal(t, "high", mainRole.DefaultReasoningEffort)
	assert.Equal(t, "gpt-image-1.5", findTemplateRole(smallRoles, TeamRoleArt).DefaultModel)

	medium, mediumRoles, err := GetTeamTemplateByKey(context.Background(), TeamTemplateMedium)
	require.NoError(t, err)
	require.NotNil(t, medium)
	assert.Equal(t, "gpt-6-sol", findTemplateRole(mediumRoles, TeamRoleMainProgram).DefaultModel)
	assert.Equal(t, "gpt-image-2", findTemplateRole(mediumRoles, TeamRoleArt).DefaultModel)

	heavy, heavyRoles, err := GetTeamTemplateByKey(context.Background(), TeamTemplateHeavy)
	require.NoError(t, err)
	require.NotNil(t, heavy)
	for _, roleKey := range []string{TeamRoleBusinessArchitecture, TeamRoleTechnicalArchitecture} {
		role := findTemplateRole(heavyRoles, roleKey)
		require.NotNil(t, role)
		assert.Equal(t, "gpt-6-astra", role.DefaultModel)
		assert.Equal(t, "xhigh", role.DefaultReasoningEffort)
	}
}

func TestUserRegistrationCreatesTeamsAndRoleOverridesStayScoped(t *testing.T) {
	setupTeamTestState(t)
	user := User{Username: "team-registration-user", Password: "password"}
	require.NoError(t, user.Insert(0))
	require.NoError(t, EnsureDefaultTeamsForUser(user.Id))

	teams, rolesByTeam, err := ListTeamsForUser(context.Background(), user.Id)
	require.NoError(t, err)
	require.Len(t, teams, 3)

	var mediumTeam Team
	for _, team := range teams {
		if team.TemplateKey == TeamTemplateMedium {
			mediumTeam = team
		}
	}
	require.NotZero(t, mediumTeam.ID)
	mainRole := findTeamRole(rolesByTeam[mediumTeam.ID], TeamRoleMainProgram)
	require.NotNil(t, mainRole)
	assert.Equal(t, "gpt-6-sol", mainRole.DefaultModel)
	assert.Equal(t, "gpt-6-sol", mainRole.EffectiveModel())

	updatedRole, err := UpdateTeamRoleModel(context.Background(), mediumTeam.ID, user.Id, TeamRoleMainProgram, "custom-main-model")
	require.NoError(t, err)
	assert.Equal(t, "custom-main-model", updatedRole.ModelOverride)
	assert.Equal(t, "custom-main-model", updatedRole.EffectiveModel())
	_, err = UpdateTeamRoleModel(context.Background(), mediumTeam.ID, user.Id, TeamRoleAssistant, "replacement-assistant")
	assert.ErrorIs(t, err, ErrTeamRoleModelImmutable)

	_, templateRoles, err := GetTeamTemplateByKey(context.Background(), TeamTemplateMedium)
	require.NoError(t, err)
	assert.Equal(t, "gpt-6-sol", findTemplateRole(templateRoles, TeamRoleMainProgram).DefaultModel)

	newName := "我的中型团队"
	newDescription := "用于产品迭代"
	updatedTeam, err := UpdateTeamIdentity(context.Background(), mediumTeam.ID, user.Id, &newName, &newDescription)
	require.NoError(t, err)
	assert.Equal(t, newName, updatedTeam.Name)
	assert.Equal(t, newDescription, updatedTeam.Description)
}

func findTemplateRole(roles []TeamTemplateRole, key string) *TeamTemplateRole {
	for index := range roles {
		if roles[index].RoleKey == key {
			return &roles[index]
		}
	}
	return nil
}

func findTeamRole(roles []TeamRole, key string) *TeamRole {
	for index := range roles {
		if roles[index].RoleKey == key {
			return &roles[index]
		}
	}
	return nil
}
