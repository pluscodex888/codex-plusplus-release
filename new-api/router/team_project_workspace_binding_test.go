package router

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTeamProjectWorkspaceBindingRouteRequiresAuthenticatedOwnerOnly(t *testing.T) {
	owner, _, token := setupTeamBridgeDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.TeamProject{}))
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", owner.Id).Updates(&model.User{IdentityProvider: common.GetPointer(model.AnswerIdentityProvider), ExternalUserID: common.GetPointer("workspace-owner")}).Error)
	t.Setenv("TEAM_EXECUTION_ENABLED", "false")
	engine := setupTeamBridgeRouter(t)
	for _, tc := range []struct {
		name, enabled, authorization string
		status                       int
	}{
		{"context disabled metadata remains available", "false", "Bearer sk-" + token.Key, 404},
		{"no authentication", "true", "", 401},
		{"owned route available with execution off", "true", "Bearer sk-" + token.Key, 404},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("TEAM_CONTEXT_ENABLED", tc.enabled)
			req := httptest.NewRequest(http.MethodPost, "/api/team/projects/missing-project/workspace-binding", strings.NewReader(`{"client_instance_id":"client","workspace_id":"workspace","project_key":"project","confirm_binding":true}`))
			req.Header.Set("Authorization", tc.authorization)
			req.Header.Set("X-AiOpenTool-Team-Protocol", "team-context/v1")
			req.Header.Set("New-Api-User", "202")
			req.Header.Set("X-Answer-User-Id", "spoofed")
			w := httptest.NewRecorder()
			engine.ServeHTTP(w, req)
			assert.Equal(t, tc.status, w.Code, w.Body.String())
			if tc.status == 404 {
				assert.Contains(t, w.Body.String(), "team_project_not_found")
			}
		})
	}
	var after model.Token
	require.NoError(t, model.DB.First(&after, token.Id).Error)
	assert.Equal(t, token, after)
	assert.False(t, model.DB.Migrator().HasTable(&model.TeamRun{}))
}

func TestTeamWorkspaceProjectListUsesTokenOwnerAndBoundedPagination(t *testing.T) {
	owner, other, token := setupTeamBridgeDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.TeamProject{}, &model.TeamProjectProgressSnapshot{}, &model.TeamRun{}, &model.TeamTaskResultReviewEpisode{}))
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", owner.Id).Updates(&model.User{IdentityProvider: common.GetPointer(model.AnswerIdentityProvider), ExternalUserID: common.GetPointer("workspace-owner")}).Error)
	var team model.Team
	require.NoError(t, model.DB.Where("user_id = ?", owner.Id).First(&team).Error)
	ownerJSON, err := common.Marshal([]any{owner.Id, "workspace-owner"})
	require.NoError(t, err)
	for _, id := range []string{"11111111111111111111111111111111", "22222222222222222222222222222222"} {
		require.NoError(t, model.DB.Create(&model.TeamProject{ID: id, UserID: owner.Id, AnswerUserID: "workspace-owner", OwnerKey: service.TeamBytesDigest(ownerJSON), SourceKey: id, TeamID: team.ID, DisplayName: "Owned " + id}).Error)
	}
	require.NoError(t, model.DB.Create(&model.TeamProject{ID: "33333333333333333333333333333333", UserID: other.Id, SourceKey: "other", DisplayName: "Another account's project"}).Error)
	oldOwner, err := common.Marshal([]any{owner.Id, "previous-external-owner"})
	require.NoError(t, err)
	require.NoError(t, model.DB.Create(&model.TeamProject{ID: "44444444444444444444444444444444", UserID: owner.Id, AnswerUserID: "previous-external-owner", OwnerKey: service.TeamBytesDigest(oldOwner), SourceKey: "previous-owner", DisplayName: "Previous external account"}).Error)
	t.Setenv("TEAM_CONTEXT_ENABLED", "false")
	t.Setenv("TEAM_EXECUTION_ENABLED", "false")
	engine := setupTeamBridgeRouter(t)
	send := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/team/projects/list", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer sk-"+token.Key)
		req.Header.Set("X-AiOpenTool-Team-Protocol", "team-context/v1")
		req.Header.Set("New-Api-User", "202")
		req.Header.Set("X-Answer-User-Id", "spoofed")
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		return w
	}
	first := send(`{"limit":1}`)
	require.Equal(t, 200, first.Code, first.Body.String())
	var page struct {
		Success bool                         `json:"success"`
		Data    dto.TeamDashboardProjectList `json:"data"`
	}
	require.NoError(t, common.Unmarshal(first.Body.Bytes(), &page))
	require.True(t, page.Success)
	require.Len(t, page.Data.Items, 1)
	assert.Equal(t, "11111111111111111111111111111111", page.Data.Items[0].ProjectID)
	require.NotNil(t, page.Data.NextCursor)
	body, err := common.Marshal(map[string]any{"limit": 1, "cursor": page.Data.NextCursor})
	require.NoError(t, err)
	second := send(string(body))
	require.Equal(t, 200, second.Code, second.Body.String())
	require.NoError(t, common.Unmarshal(second.Body.Bytes(), &page))
	require.Len(t, page.Data.Items, 1)
	assert.Equal(t, "22222222222222222222222222222222", page.Data.Items[0].ProjectID)
	assert.Nil(t, page.Data.NextCursor)
	for _, raw := range []string{`{"limit":101}`, `{"limit":-1}`, `{"user_id":202}`} {
		response := send(raw)
		assert.Equal(t, 400, response.Code, response.Body.String())
	}
	invalidCursor := send(`{"cursor":"not-a-page"}`)
	assert.Equal(t, 409, invalidCursor.Code, invalidCursor.Body.String())
	assert.Contains(t, invalidCursor.Body.String(), "team_dashboard_cursor_invalid")
}
