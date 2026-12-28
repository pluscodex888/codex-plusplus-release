package model

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupTeamConfigTest(t *testing.T) Team {
	t.Helper()
	setupTeamTestState(t)
	require.NoError(t, EnsureDefaultTeamsForUser(7101))
	teams, _, err := ListTeamsForUser(context.Background(), 7101)
	require.NoError(t, err)
	require.Len(t, teams, 3)
	return teams[0]
}

func TestTeamConfigContractUpgradeCreatesNewSnapshotAndKeepsOld(t *testing.T) {
	team := setupTeamConfigTest(t)
	ctx := context.Background()
	before, config, err := GetTeamExecutionSnapshot(ctx, team.ID, team.UserID)
	require.NoError(t, err)
	for _, role := range config.Roles {
		assert.Equal(t, TeamRoleContractVersion, role.ContractVersion)
	}
	// An earlier template contract must be upgraded only by the explicit seed /
	// migration entry point, without modifying an already captured Run snapshot.
	require.NoError(t, DB.Model(&TeamTemplate{}).Where("id = ?", team.TemplateID).Update("contract_version", "team-role/previous").Error)
	require.NoError(t, EnsureBuiltInTeamTemplates())
	after, _, err := GetTeamExecutionSnapshot(ctx, team.ID, team.UserID)
	require.NoError(t, err)
	assert.Equal(t, before.ExecutionConfigRevision+1, after.ExecutionConfigRevision)
	old, _, err := GetTeamExecutionSnapshotByID(ctx, before.ID, team.ID, team.UserID)
	require.NoError(t, err)
	assert.Equal(t, before, old)
	require.NoError(t, EnsureBuiltInTeamTemplates())
	again, _, err := GetTeamExecutionSnapshot(ctx, team.ID, team.UserID)
	require.NoError(t, err)
	assert.Equal(t, after, again)
}

func TestTeamConfigNamesOnlyChangeCatalogAndKeepSnapshots(t *testing.T) {
	team := setupTeamConfigTest(t)
	ctx := context.Background()
	before, config, err := GetTeamExecutionSnapshot(ctx, team.ID, team.UserID)
	require.NoError(t, err)
	require.EqualValues(t, 1, before.ExecutionConfigRevision)
	require.Len(t, config.Roles, 5)
	beforeCatalog, err := ListTeamCatalog(ctx, team.UserID)
	require.NoError(t, err)
	name := "Custom team"
	_, err = UpdateTeamIdentity(ctx, team.ID, team.UserID, &name, nil)
	require.NoError(t, err)
	for _, key := range []string{TeamRoleAssistant, TeamRoleMainProgram} {
		role, err := UpdateTeamRoleDisplayName(ctx, team.ID, team.UserID, key, "  Same name  ")
		require.NoError(t, err)
		assert.Equal(t, "Same name", role.RoleNameOverride)
		assert.Equal(t, role.Name+"·Same name", role.DisplayName())
	}
	after, afterConfig, err := GetTeamExecutionSnapshot(ctx, team.ID, team.UserID)
	require.NoError(t, err)
	assert.Equal(t, before, after)
	assert.Equal(t, config, afterConfig)
	catalog, err := ListTeamCatalog(ctx, team.UserID)
	require.NoError(t, err)
	assert.Equal(t, beforeCatalog[0].ID, catalog[0].ID)
	assert.Equal(t, beforeCatalog[0].DefaultName, catalog[0].DefaultName)
	assert.Equal(t, name, catalog[0].Name)
	assert.Equal(t, beforeCatalog[0].CatalogRevision+3, catalog[0].CatalogRevision)
	assert.NotEqual(t, beforeCatalog[0].Digest, catalog[0].Digest)
	assert.Equal(t, before.Digest, catalog[0].SnapshotDigest)
	role, err := UpdateTeamRoleDisplayName(ctx, team.ID, team.UserID, TeamRoleAssistant, " \t ")
	require.NoError(t, err)
	assert.Empty(t, role.RoleNameOverride)
	assert.Equal(t, role.Name, role.DisplayName())
	_, err = UpdateTeamRoleModel(ctx, team.ID, team.UserID, TeamRoleAssistant, "not-allowed")
	assert.ErrorIs(t, err, ErrTeamRoleModelImmutable)
	for _, invalid := range []string{"line\nbreak", "bad\x00name", strings.Repeat("x", 129)} {
		_, err := UpdateTeamRoleDisplayName(ctx, team.ID, team.UserID, TeamRoleMainProgram, invalid)
		assert.ErrorIs(t, err, ErrTeamInvalidName)
	}
	// Markup remains plain display data and cannot alter the executable config.
	role, err = UpdateTeamRoleDisplayName(ctx, team.ID, team.UserID, TeamRoleMainProgram, "<script>alert(1)</script>")
	require.NoError(t, err)
	assert.Equal(t, "<script>alert(1)</script>", role.RoleNameOverride)
	body, err := common.Marshal(role)
	require.NoError(t, err)
	assert.Contains(t, string(body), `role_name_override`)
}

func TestTeamConfigModelUpdatesAreAtomicAndSnapshotsAreImmutable(t *testing.T) {
	team := setupTeamConfigTest(t)
	ctx := context.Background()
	before, beforeConfig, err := GetTeamExecutionSnapshot(ctx, team.ID, team.UserID)
	require.NoError(t, err)
	_, err = UpdateTeamRoleModel(ctx, team.ID, team.UserID, TeamRoleTechnicalExpert, "custom-expert")
	require.NoError(t, err)
	after, config, err := GetTeamExecutionSnapshot(ctx, team.ID, team.UserID)
	require.NoError(t, err)
	assert.Equal(t, before.ExecutionConfigRevision+1, after.ExecutionConfigRevision)
	assert.NotEqual(t, before.Digest, after.Digest)
	for _, role := range config.Roles {
		if role.RoleKey == TeamRoleTechnicalExpert {
			assert.Equal(t, "custom-expert", role.EffectiveModel)
			assert.Equal(t, "gpt-6-astra", role.DefaultModel)
			assert.Equal(t, "xhigh", role.ReasoningEffort)
			assert.Equal(t, "on_escalation", role.ActivationMode)
		}
	}
	old, oldConfig, err := GetTeamExecutionSnapshotByID(ctx, before.ID, team.ID, team.UserID)
	require.NoError(t, err)
	assert.Equal(t, before, old)
	assert.Equal(t, beforeConfig, oldConfig)
	assert.ErrorIs(t, DB.Model(after).Update("digest", "changed").Error, ErrTeamSnapshotImmutable)
	assert.ErrorIs(t, DB.Delete(after).Error, ErrTeamSnapshotImmutable)
	_, err = UpdateTeamRoleModel(ctx, team.ID, team.UserID, TeamRoleTechnicalExpert, "custom-expert")
	require.NoError(t, err)
	noOp, _, err := GetTeamExecutionSnapshot(ctx, team.ID, team.UserID)
	require.NoError(t, err)
	assert.Equal(t, after, noOp)

	// A failure after role UPDATE but before snapshot INSERT must roll back both
	// the model change and team revision; old grants keep a complete snapshot.
	failure := errors.New("snapshot storage unavailable")
	require.NoError(t, DB.Callback().Create().Before("gorm:create").Register("team_snapshot_test_failure", func(tx *gorm.DB) {
		if tx.Statement.Schema != nil && tx.Statement.Schema.Table == "team_execution_snapshots" {
			tx.AddError(failure)
		}
	}))
	t.Cleanup(func() { _ = DB.Callback().Create().Remove("team_snapshot_test_failure") })
	_, err = UpdateTeamRoleModel(ctx, team.ID, team.UserID, TeamRoleTechnicalExpert, "must-rollback")
	assert.ErrorIs(t, err, failure)
	rolledBack, _, err := GetTeamExecutionSnapshot(ctx, team.ID, team.UserID)
	require.NoError(t, err)
	assert.Equal(t, after, rolledBack)
	_, roles, err := GetTeamByIDForUser(ctx, team.ID, team.UserID)
	require.NoError(t, err)
	assert.Equal(t, "custom-expert", findTeamRole(roles, TeamRoleTechnicalExpert).EffectiveModel())
}

func TestTeamConfigMigrationPreservesOverridesAndStableIDs(t *testing.T) {
	team := setupTeamConfigTest(t)
	ctx := context.Background()
	_, roles, err := GetTeamByIDForUser(ctx, team.ID, team.UserID)
	require.NoError(t, err)
	mainID := findTeamRole(roles, TeamRoleMainProgram).ID
	require.NoError(t, DB.Model(&Team{}).Where("id = ?", team.ID).Updates(map[string]any{"name": "legacy team", "execution_config_revision": 0, "catalog_revision": 0, "template_revision": 0}).Error)
	require.NoError(t, DB.Model(&TeamRole{}).Where("id = ?", mainID).Updates(map[string]any{"model_override": "legacy-model", "role_name_override": "legacy-role"}).Error)
	// Reconstruct the previous schema's stored content after additive migration.
	require.NoError(t, DB.Exec("DELETE FROM team_execution_snapshots WHERE team_id = ?", team.ID).Error)
	require.NoError(t, DB.Where("team_id = ? AND role_key = ?", team.ID, TeamRoleTechnicalExpert).Delete(&TeamRole{}).Error)
	require.NoError(t, DB.Where("template_id = ? AND role_key = ?", team.TemplateID, TeamRoleTechnicalExpert).Delete(&TeamTemplateRole{}).Error)
	_, _, err = GetTeamExecutionSnapshot(ctx, team.ID, team.UserID)
	assert.ErrorIs(t, err, ErrTeamSnapshotNotFound, "reads cannot lazily write migration state")
	require.NoError(t, EnsureBuiltInTeamTemplates())
	updated, roles, err := GetTeamByIDForUser(ctx, team.ID, team.UserID)
	require.NoError(t, err)
	assert.Equal(t, team.ID, updated.ID)
	assert.Equal(t, team.TemplateID, updated.TemplateID)
	assert.Equal(t, "legacy team", updated.Name)
	assert.Equal(t, mainID, findTeamRole(roles, TeamRoleMainProgram).ID)
	assert.Equal(t, "legacy-model", findTeamRole(roles, TeamRoleMainProgram).ModelOverride)
	assert.Equal(t, "legacy-role", findTeamRole(roles, TeamRoleMainProgram).RoleNameOverride)
	require.Len(t, roles, 5)
	snapshot, _, err := GetTeamExecutionSnapshot(ctx, team.ID, team.UserID)
	require.NoError(t, err)
	require.NoError(t, EnsureBuiltInTeamTemplates())
	again, _, err := GetTeamExecutionSnapshot(ctx, team.ID, team.UserID)
	require.NoError(t, err)
	assert.Equal(t, snapshot, again, "repeated startup must reuse the same immutable snapshot")
}

func TestTeamConfigOwnerIsolationStaleCASAndIntegrity(t *testing.T) {
	team := setupTeamConfigTest(t)
	ctx := context.Background()
	snapshot, _, err := GetTeamExecutionSnapshot(ctx, team.ID, team.UserID)
	require.NoError(t, err)
	_, _, err = GetTeamExecutionSnapshot(ctx, team.ID, team.UserID+1)
	assert.ErrorIs(t, err, ErrTeamNotFound)
	_, _, err = GetTeamExecutionSnapshotByID(ctx, snapshot.ID, team.ID, team.UserID+1)
	assert.ErrorIs(t, err, ErrTeamNotFound)
	_, err = UpdateTeamRoleDisplayName(ctx, team.ID, team.UserID+1, TeamRoleAssistant, "intruder")
	assert.ErrorIs(t, err, ErrTeamNotFound)
	_, err = UpdateTeamRoleModel(ctx, team.ID, team.UserID+1, TeamRoleMainProgram, "intruder")
	assert.ErrorIs(t, err, ErrTeamNotFound)
	name := "first writer"
	_, err = UpdateTeamIdentity(ctx, team.ID, team.UserID, &name, nil)
	require.NoError(t, err)
	err = DB.Transaction(func(tx *gorm.DB) error { return bumpTeamCatalogTx(tx, &team, map[string]any{"name": "stale writer"}) })
	assert.ErrorIs(t, err, ErrTeamConfigConflict)
	current, _, err := GetTeamByIDForUser(ctx, team.ID, team.UserID)
	require.NoError(t, err)
	assert.Equal(t, name, current.Name)
	require.NoError(t, DB.Exec("UPDATE team_execution_snapshots SET config_json = ? WHERE id = ?", `{}`, snapshot.ID).Error)
	_, _, err = GetTeamExecutionSnapshot(ctx, team.ID, team.UserID)
	assert.ErrorIs(t, err, ErrTeamSnapshotInvalid)
}

func TestTeamConfigRejectsStaleClientRevisions(t *testing.T) {
	team := setupTeamConfigTest(t)
	ctx := context.Background()
	name := "saved elsewhere"
	_, err := UpdateTeamIdentityWithRevision(ctx, team.ID, team.UserID, &name, nil, &team.CatalogRevision)
	require.NoError(t, err)
	_, err = UpdateTeamIdentityWithRevision(ctx, team.ID, team.UserID, &name, nil, &team.CatalogRevision)
	assert.ErrorIs(t, err, ErrTeamConfigConflict)
	_, err = UpdateTeamRoleDisplayNameWithRevision(ctx, team.ID, team.UserID, TeamRoleAssistant, "stale", &team.CatalogRevision)
	assert.ErrorIs(t, err, ErrTeamConfigConflict)
	// A name edit does not invalidate the model editor's execution revision.
	_, err = UpdateTeamRoleModelWithRevision(ctx, team.ID, team.UserID, TeamRoleMainProgram, "new-model", &team.ExecutionConfigRevision)
	require.NoError(t, err)
	_, err = UpdateTeamRoleModelWithRevision(ctx, team.ID, team.UserID, TeamRoleTechnicalExpert, "stale-model", &team.ExecutionConfigRevision)
	assert.ErrorIs(t, err, ErrTeamConfigConflict)
	_, roles, err := GetTeamByIDForUser(ctx, team.ID, team.UserID)
	require.NoError(t, err)
	assert.Equal(t, "new-model", findTeamRole(roles, TeamRoleMainProgram).EffectiveModel())
	assert.Empty(t, findTeamRole(roles, TeamRoleTechnicalExpert).ModelOverride)
	assert.Empty(t, findTeamRole(roles, TeamRoleAssistant).RoleNameOverride)
}
