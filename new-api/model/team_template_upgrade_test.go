package model

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func templateUpgradeFixture(t *testing.T, withoutExpert bool) (*Team, []TeamRole, TeamTemplateUpgrade) {
	t.Helper()
	setupTeamTestState(t)
	template := seedHistoricalHeavyTemplate(t, 1)
	if withoutExpert {
		require.NoError(t, DB.Where("template_id = ? AND role_key = ?", template.ID, TeamRoleTechnicalExpert).Delete(&TeamTemplateRole{}).Error)
	}
	ctx := context.Background()
	team, _, err := CreateTeamForUser(ctx, 8711, TeamTemplateHeavy, "保留团队名", "保留描述")
	require.NoError(t, err)
	_, err = UpdateTeamRoleModel(ctx, team.ID, team.UserID, TeamRoleMainProgram, "custom-coder")
	require.NoError(t, err)
	_, err = UpdateTeamRoleDisplayName(ctx, team.ID, team.UserID, TeamRoleArt, "美术用户命名")
	require.NoError(t, err)
	require.NoError(t, EnsureBuiltInTeamTemplates())
	current, roles, err := GetTeamByIDForUser(ctx, team.ID, team.UserID)
	require.NoError(t, err)
	target, _, err := GetTeamTemplateByKey(ctx, TeamTemplateHeavy)
	require.NoError(t, err)
	return current, roles, TeamTemplateUpgrade{ExpectedTemplateRevision: current.TemplateRevision, ExpectedExecutionConfigRevision: current.ExecutionConfigRevision, ExpectedCatalogRevision: current.CatalogRevision, TargetTemplateRevision: target.Revision}
}

func TestTemplateUpgradeCASPreservesOverridesSnapshotsAndHistoricalRun(t *testing.T) {
	for _, withoutExpert := range []bool{false, true} {
		name := "seven_roles"
		if withoutExpert {
			name = "six_roles"
		}
		t.Run(name, func(t *testing.T) {
			team, beforeRoles, request := templateUpgradeFixture(t, withoutExpert)
			ctx := context.Background()
			before, _, err := GetTeamExecutionSnapshot(ctx, team.ID, team.UserID)
			require.NoError(t, err)
			require.NoError(t, DB.AutoMigrate(&TeamRun{}))
			run := TeamRun{ID: "template-upgrade-" + name, UserID: team.UserID, TeamID: team.ID, OwnerKey: "owner-upgrade", State: "running", ConfigSnapshotID: before.ID, ConfigSnapshotDigest: before.Digest, Version: 3, WorkerEpoch: 4}
			require.NoError(t, DB.Create(&run).Error)
			t.Cleanup(func() { DB.Where("id = ?", run.ID).Delete(&TeamRun{}) })
			updated, roles, err := UpgradeTeamTemplate(ctx, team.ID, team.UserID, request)
			require.NoError(t, err)
			require.Len(t, roles, 8)
			assert.Equal(t, team.ID, updated.ID)
			assert.Equal(t, team.TemplateID, updated.TemplateID)
			assert.Equal(t, team.Name, updated.Name)
			assert.Equal(t, team.Description, updated.Description)
			assert.Equal(t, request.TargetTemplateRevision, updated.TemplateRevision)
			assert.Equal(t, team.ExecutionConfigRevision+1, updated.ExecutionConfigRevision)
			assert.Equal(t, team.CatalogRevision+1, updated.CatalogRevision)
			for _, prior := range beforeRoles {
				role := findTeamRole(roles, prior.RoleKey)
				require.NotNil(t, role)
				assert.Equal(t, prior.ID, role.ID)
				assert.Equal(t, prior.TemplateRoleID, role.TemplateRoleID)
				assert.Equal(t, prior.ModelOverride, role.ModelOverride)
				assert.Equal(t, prior.RoleNameOverride, role.RoleNameOverride)
			}
			assert.Equal(t, "gpt-5.6-sol", findTeamRole(roles, TeamRoleLeadArt).EffectiveModel())
			assert.Equal(t, "gpt-image-2", findTeamRole(roles, TeamRoleArt).DefaultModel)
			assert.NotNil(t, findTeamRole(roles, TeamRoleTechnicalExpert))
			old, _, err := GetTeamExecutionSnapshotByID(ctx, before.ID, team.ID, team.UserID)
			require.NoError(t, err)
			assert.Equal(t, before, old)
			var sameRun TeamRun
			require.NoError(t, DB.First(&sameRun, "id = ?", run.ID).Error)
			assert.Equal(t, run, sameRun, "running work stays bound to its original configuration")
			_, _, err = UpgradeTeamTemplate(ctx, team.ID, team.UserID, request)
			assert.ErrorIs(t, err, ErrTeamConfigConflict, "lost-response retry must first refresh all CAS fields")
			snapshot, _, err := GetTeamExecutionSnapshot(ctx, team.ID, team.UserID)
			require.NoError(t, err)
			request.ExpectedTemplateRevision, request.ExpectedExecutionConfigRevision, request.ExpectedCatalogRevision = updated.TemplateRevision, updated.ExecutionConfigRevision, updated.CatalogRevision
			noop, sameRoles, err := UpgradeTeamTemplate(ctx, team.ID, team.UserID, request)
			require.NoError(t, err)
			assert.Equal(t, updated, noop)
			assert.Equal(t, roles, sameRoles)
			after, _, err := GetTeamExecutionSnapshot(ctx, team.ID, team.UserID)
			require.NoError(t, err)
			assert.Equal(t, snapshot, after, "current-CAS retry is a no-op, not a second snapshot")
		})
	}
}

func TestTemplateUpgradeRejectsStaleAllRevisionsAndOtherOwner(t *testing.T) {
	team, roles, request := templateUpgradeFixture(t, false)
	ctx := context.Background()
	for _, key := range []string{"source", "execution", "catalog", "target", "owner"} {
		t.Run(key, func(t *testing.T) {
			stale, owner := request, team.UserID
			switch key {
			case "source":
				stale.ExpectedTemplateRevision++
			case "execution":
				stale.ExpectedExecutionConfigRevision++
			case "catalog":
				stale.ExpectedCatalogRevision++
			case "target":
				stale.TargetTemplateRevision++
			case "owner":
				owner++
			}
			_, _, err := UpgradeTeamTemplate(ctx, team.ID, owner, stale)
			if key == "owner" {
				assert.ErrorIs(t, err, ErrTeamNotFound)
			} else {
				assert.ErrorIs(t, err, ErrTeamConfigConflict)
			}
		})
	}
	after, sameRoles, err := GetTeamByIDForUser(ctx, team.ID, team.UserID)
	require.NoError(t, err)
	assert.Equal(t, team, after)
	assert.Equal(t, roles, sameRoles)
}

func TestTemplateUpgradeAndConcurrentModelEditHaveSingleCASWinner(t *testing.T) {
	team, _, request := templateUpgradeFixture(t, false)
	start := make(chan struct{})
	results := make(chan error, 2)
	go func() {
		<-start
		_, _, err := UpgradeTeamTemplate(context.Background(), team.ID, team.UserID, request)
		results <- err
	}()
	go func() {
		<-start
		_, err := UpdateTeamRoleModelWithRevision(context.Background(), team.ID, team.UserID, TeamRoleMainProgram, "concurrent-model", &request.ExpectedExecutionConfigRevision)
		results <- err
	}()
	close(start)
	a, b := <-results, <-results
	if a == nil {
		assert.ErrorIs(t, b, ErrTeamConfigConflict)
	} else {
		assert.ErrorIs(t, a, ErrTeamConfigConflict)
		assert.NoError(t, b)
	}
	current, roles, err := GetTeamByIDForUser(context.Background(), team.ID, team.UserID)
	require.NoError(t, err)
	assert.Equal(t, team.ExecutionConfigRevision+1, current.ExecutionConfigRevision)
	if current.TemplateRevision == request.TargetTemplateRevision {
		assert.NotNil(t, findTeamRole(roles, TeamRoleLeadArt))
		assert.Equal(t, "custom-coder", findTeamRole(roles, TeamRoleMainProgram).EffectiveModel())
	} else {
		assert.Nil(t, findTeamRole(roles, TeamRoleLeadArt))
		assert.Equal(t, "concurrent-model", findTeamRole(roles, TeamRoleMainProgram).EffectiveModel())
	}
}

func TestTemplateUpgradeRollsBackAddedRolesAndDefaultsOnSnapshotFailure(t *testing.T) {
	team, roles, request := templateUpgradeFixture(t, false)
	failure := errors.New("upgrade snapshot unavailable")
	require.NoError(t, DB.Callback().Create().Before("gorm:create").Register("template_upgrade_snapshot_failure", func(tx *gorm.DB) {
		if tx.Statement.Schema != nil && tx.Statement.Schema.Table == "team_execution_snapshots" {
			tx.AddError(failure)
		}
	}))
	t.Cleanup(func() { _ = DB.Callback().Create().Remove("template_upgrade_snapshot_failure") })
	_, _, err := UpgradeTeamTemplate(context.Background(), team.ID, team.UserID, request)
	assert.ErrorIs(t, err, failure)
	after, sameRoles, err := GetTeamByIDForUser(context.Background(), team.ID, team.UserID)
	require.NoError(t, err)
	assert.Equal(t, team, after)
	assert.Equal(t, roles, sameRoles)
}

func TestTemplateUpgradeDoesNotApplyToSmallOrUnknownContract(t *testing.T) {
	setupTeamTestState(t)
	require.NoError(t, EnsureDefaultTeamsForUser(8712))
	teams, _, err := ListTeamsForUser(context.Background(), 8712)
	require.NoError(t, err)
	for _, team := range teams {
		if team.TemplateKey == TeamTemplateHeavy {
			require.NoError(t, DB.Model(&TeamTemplate{}).Where("id = ?", team.TemplateID).Update("contract_version", "unknown-next-version").Error)
		}
		request := TeamTemplateUpgrade{team.TemplateRevision, team.ExecutionConfigRevision, team.CatalogRevision, team.TemplateRevision}
		_, _, err := UpgradeTeamTemplate(context.Background(), team.ID, team.UserID, request)
		assert.ErrorIs(t, err, ErrTeamTemplateUpgradeUnsupported)
	}
}
