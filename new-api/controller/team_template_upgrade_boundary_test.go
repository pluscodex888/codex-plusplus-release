package controller

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Exercise the public mutation/read boundary with an isolated real database.
// The seeded run represents existing work; this test never sends a model call.
func TestTemplateUpgradeHTTPPreservesOverridesAssistantAndFrozenRun(t *testing.T) {
	team, engine, path := templateUpgradeHTTPFixture(t)
	engine.PATCH("/api/team/instances/:id/roles/:role_key/model", UpdateUserTeamRoleModel)
	engine.PATCH("/api/team/instances/:id/roles/:role_key/display-name", UpdateUserTeamRoleDisplayName)
	call := func(method, url, body string, status int) []byte {
		t.Helper()
		recorder := httptest.NewRecorder()
		engine.ServeHTTP(recorder, httptest.NewRequest(method, url, strings.NewReader(body)))
		require.Equal(t, status, recorder.Code, recorder.Body.String())
		return recorder.Body.Bytes()
	}
	read := func() teamResponse {
		t.Helper()
		var result struct {
			Success bool         `json:"success"`
			Data    teamResponse `json:"data"`
		}
		require.NoError(t, common.Unmarshal(call(http.MethodGet, path, "", http.StatusOK), &result))
		require.True(t, result.Success)
		return result.Data
	}
	role := func(detail teamResponse, key string) teamRole {
		t.Helper()
		for _, item := range detail.Roles {
			if item.RoleKey == key {
				return item
			}
		}
		t.Fatalf("missing role %s", key)
		return teamRole{}
	}
	before := read()
	call(http.MethodPatch, path+"/roles/main_program/model", fmt.Sprintf(`{"model":"user-coder","expected_execution_config_revision":%d}`, before.ExecutionConfigRevision), http.StatusOK)
	before = read()
	call(http.MethodPatch, path+"/roles/art/display-name", fmt.Sprintf(`{"display_name":"用户美术岗位","expected_catalog_revision":%d}`, before.CatalogRevision), http.StatusOK)
	before = read()
	ctx := context.Background()
	frozen, _, err := model.GetTeamExecutionSnapshot(ctx, team.ID, team.UserID)
	require.NoError(t, err)
	require.NoError(t, model.DB.AutoMigrate(&model.TeamRun{}))
	run := model.TeamRun{ID: "http-upgrade-existing-run", UserID: team.UserID, TeamID: team.ID, OwnerKey: "test-owner", State: "running", ConfigSnapshotID: frozen.ID, ConfigSnapshotDigest: frozen.Digest, Version: 3, WorkerEpoch: 2}
	require.NoError(t, model.DB.Create(&run).Error)
	current, _, err := model.GetTeamByIDForUser(ctx, team.ID, team.UserID)
	require.NoError(t, err)
	call(http.MethodPost, path+"/template-upgrade", templateUpgradeHTTPBody(current, 2), http.StatusOK)
	after := read()
	assert.Equal(t, before.Name, after.Name)
	assert.Equal(t, before.Description, after.Description)
	assert.Equal(t, "user-coder", role(after, model.TeamRoleMainProgram).EffectiveModel)
	assert.Equal(t, "用户美术岗位", role(after, model.TeamRoleArt).RoleNameOverride)
	assert.Equal(t, role(before, model.TeamRoleArt).DisplayName, role(after, model.TeamRoleArt).DisplayName)
	assert.Equal(t, role(before, model.TeamRoleAssistant), role(after, model.TeamRoleAssistant))
	assert.True(t, role(after, model.TeamRoleAssistant).BaseRole)
	assert.False(t, role(after, model.TeamRoleAssistant).ModelChangeable)
	require.Len(t, after.Roles, 8)
	assert.EqualValues(t, 2, after.TemplateRevision)
	assert.Equal(t, before.ExecutionConfigRevision+1, after.ExecutionConfigRevision)
	call(http.MethodPatch, path+"/roles/assistant/model", fmt.Sprintf(`{"model":"replacement","expected_execution_config_revision":%d}`, after.ExecutionConfigRevision), http.StatusConflict)
	assert.Equal(t, after, read(), "rejected assistant replacement changes nothing")
	old, _, err := model.GetTeamExecutionSnapshotByID(ctx, frozen.ID, team.ID, team.UserID)
	require.NoError(t, err)
	assert.Equal(t, frozen, old)
	var sameRun model.TeamRun
	require.NoError(t, model.DB.First(&sameRun, "id = ?", run.ID).Error)
	assert.Equal(t, run, sameRun)
	newSnapshot, _, err := model.GetTeamExecutionSnapshot(ctx, team.ID, team.UserID)
	require.NoError(t, err)
	assert.NotEqual(t, frozen.ID, newSnapshot.ID)
	assert.NotEqual(t, frozen.Digest, newSnapshot.Digest)
}
