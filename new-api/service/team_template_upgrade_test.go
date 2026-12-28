package service

import (
	"context"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTemplateUpgradeRunningPlannerKeepsOriginalFrozenSevenRoles(t *testing.T) {
	runs, _, owner, _, receipt := teamRunFixture(t)
	db := runs.DB
	require.NoError(t, db.AutoMigrate(&model.TeamTemplate{}, &model.TeamTemplateRole{}, &model.TeamPlannerAttempt{}))
	previousDB := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = previousDB })
	var original model.TeamExecutionSnapshot
	require.NoError(t, db.First(&original, 1).Error)
	var config model.TeamExecutionConfig
	require.NoError(t, common.UnmarshalJsonStr(original.ConfigJSON, &config))
	config.TemplateKey, config.ExecutionConfigRevision = model.TeamTemplateHeavy, 2
	config.Roles = append(config.Roles,
		model.TeamExecutionRole{RoleKey: model.TeamRoleArt, ContractVersion: model.TeamRoleContractVersion, EffectiveModel: "gpt-image-2", ReasoningEffort: "high"},
		model.TeamExecutionRole{RoleKey: model.TeamRoleBusinessArchitecture, ContractVersion: model.TeamRoleContractVersion, EffectiveModel: "gpt-6-astra", ReasoningEffort: "xhigh"},
		model.TeamExecutionRole{RoleKey: model.TeamRoleTechnicalArchitecture, ContractVersion: model.TeamRoleContractVersion, EffectiveModel: "gpt-6-astra", ReasoningEffort: "xhigh"})
	template := model.TeamTemplate{ID: 1, TemplateKey: model.TeamTemplateHeavy, Name: "重型团队", Description: "升级模板", Enabled: true, Revision: 2, ContractVersion: model.TeamHeavyLeadArtTemplateContract}
	require.NoError(t, db.Create(&template).Error)
	for index, role := range config.Roles {
		def := model.TeamTemplateRole{TemplateID: 1, RoleKey: role.RoleKey, Name: role.RoleKey, Description: "保留职责", DefaultModel: role.EffectiveModel, DefaultReasoningEffort: role.ReasoningEffort, BaseRole: role.BaseRole, ModelChangeable: !role.BaseRole, SortOrder: index + 1}
		require.NoError(t, db.Create(&def).Error)
		var existing model.TeamRole
		if err := db.Where("team_id = ? AND role_key = ?", 11, role.RoleKey).First(&existing).Error; err == nil {
			require.NoError(t, db.Model(&existing).Updates(map[string]any{"template_role_id": def.ID, "default_model": role.EffectiveModel, "default_reasoning_effort": role.ReasoningEffort, "name": def.Name}).Error)
		} else {
			require.NoError(t, db.Create(&model.TeamRole{TeamID: 11, TemplateRoleID: def.ID, RoleKey: role.RoleKey, Name: def.Name, DefaultModel: role.EffectiveModel, DefaultReasoningEffort: role.ReasoningEffort, BaseRole: role.BaseRole, ModelChangeable: !role.BaseRole, SortOrder: index + 1}).Error)
		}
	}
	require.NoError(t, db.Create(&model.TeamTemplateRole{TemplateID: 1, RoleKey: model.TeamRoleLeadArt, Name: "主美", DefaultModel: "gpt-5.6-sol", DefaultReasoningEffort: "high", ModelChangeable: true, SortOrder: 8}).Error)
	body, err := common.Marshal(config)
	require.NoError(t, err)
	old := model.TeamExecutionSnapshot{ID: 2, TeamID: 11, UserID: 1, ExecutionConfigRevision: 2, TemplateRevision: 1, Digest: TeamBytesDigest(body), ConfigJSON: string(body)}
	require.NoError(t, db.Create(&old).Error)
	require.NoError(t, db.Model(&model.Team{}).Where("id = ?", 11).Updates(map[string]any{"template_key": model.TeamTemplateHeavy, "template_revision": 1, "execution_config_revision": 2}).Error)
	ctx := context.Background()
	started, _ := startTeamRun(t, runs, owner, receipt)
	before, err := runs.Read(ctx, owner, started.RunID)
	require.NoError(t, err)
	team, _, err := model.GetTeamByIDForUser(ctx, 11, 1)
	require.NoError(t, err)
	upgraded, roles, err := (TeamService{}).UpgradeTemplate(ctx, team.ID, owner.UserID, model.TeamTemplateUpgrade{ExpectedTemplateRevision: team.TemplateRevision, ExpectedExecutionConfigRevision: team.ExecutionConfigRevision, ExpectedCatalogRevision: team.CatalogRevision, TargetTemplateRevision: 2})
	require.NoError(t, err)
	require.Len(t, roles, 8)
	assert.Equal(t, team.ExecutionConfigRevision+1, upgraded.ExecutionConfigRevision)
	// A later edit affects future work only. Check the actual prepared model
	// request, not merely the immutable snapshot row stored in the database.
	changedRole, err := model.UpdateTeamRoleModelWithRevision(ctx, team.ID, owner.UserID, model.TeamRoleMainProgram, "new-template-upgrade-coder", &upgraded.ExecutionConfigRevision)
	require.NoError(t, err)
	assert.Equal(t, "new-template-upgrade-coder", changedRole.EffectiveModel())
	latest, latestConfig, err := model.GetTeamExecutionSnapshot(ctx, team.ID, owner.UserID)
	require.NoError(t, err)
	assert.NotEqual(t, old.ID, latest.ID)
	var oldMainModel, currentMainModel string
	for _, role := range config.Roles {
		if role.RoleKey == model.TeamRoleMainProgram {
			oldMainModel = role.EffectiveModel
		}
	}
	for _, role := range latestConfig.Roles {
		if role.RoleKey == model.TeamRoleMainProgram {
			currentMainModel = role.EffectiveModel
		}
	}
	require.NotEmpty(t, oldMainModel)
	assert.Equal(t, "new-template-upgrade-coder", currentMainModel)
	attempt, _, err := (TeamPlannerService{DB: db}).Prepare(ctx, owner, started.RunID, "planner-after-explicit-upgrade")
	require.NoError(t, err)
	assert.Equal(t, old.ID, attempt.ConfigSnapshotID)
	assert.Contains(t, string(attempt.RequestJSON), oldMainModel)
	assert.NotContains(t, string(attempt.RequestJSON), currentMainModel)
	assert.NotContains(t, string(attempt.RequestJSON), `"role_key":"lead_art"`)
	assert.NotContains(t, string(attempt.RequestJSON), model.TeamLeadArtContractVersion)
	after, err := runs.Read(ctx, owner, started.RunID)
	require.NoError(t, err)
	assert.Equal(t, before.ConfigSnapshotID, after.ConfigSnapshotID)
	assert.Equal(t, before.ConfigSnapshotDigest, after.ConfigSnapshotDigest)
	frozen, frozenConfig, err := model.GetTeamExecutionSnapshotByID(ctx, old.ID, team.ID, owner.UserID)
	require.NoError(t, err)
	assert.Equal(t, old, *frozen)
	require.Len(t, frozenConfig.Roles, 7)
}
