package router

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTeamVisualDirectoryRouteUsesHistoricalReadAuthority(t *testing.T) {
	owner, _, token := setupTeamBridgeDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.TeamRun{}))
	t.Setenv("TEAM_CONTEXT_ENABLED", "false")
	t.Setenv("TEAM_EXECUTION_ENABLED", "false")
	t.Setenv("TEAM_PLANNER_ENABLED", "false")
	t.Setenv("TEAM_ROLE_RELAY_ENABLED", "false")
	t.Setenv("TEAM_VISUAL_GATEWAY_HMAC_KEY_BASE64", "")
	t.Setenv("TEAM_VISUAL_GATEWAY_HMAC_KEY_FILE", "")
	engine := setupTeamBridgeRouter(t)
	path := "/api/team/runs/" + strings.Repeat("1", 32) + "/visual-design-candidates"
	send := func(protocol, authorization string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("X-AiOpenTool-Team-Protocol", protocol)
		req.Header.Set("Authorization", authorization)
		req.Header.Set("X-Answer-User-Id", "forged-owner")
		req.Header.Set("New-Api-User", "202")
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		return w
	}
	auth := "Bearer sk-" + token.Key
	w := send("", auth)
	require.Equal(t, 400, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "team_client_upgrade_required")
	w = send("team-context/v1", "")
	require.Equal(t, 401, w.Code, w.Body.String())
	w = send("team-context/v1", auth)
	require.Equal(t, 401, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "team_auth_required", "body/header owner cannot link an unlinked token")
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", owner.Id).Updates(&model.User{IdentityProvider: common.GetPointer(model.AnswerIdentityProvider), ExternalUserID: common.GetPointer("directory-owner")}).Error)
	w = send("team-context/v1", auth)
	require.Equal(t, 404, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "team_visual_design_candidate_not_found", "read must reach owned storage with execution and visual v2 disabled")
	var after model.Token
	require.NoError(t, model.DB.First(&after, token.Id).Error)
	assert.Equal(t, token, after, "read does not mutate access counters or spend quota")
	assert.False(t, model.DB.Migrator().HasTable(&model.TeamVisualDesignCandidate{}))
	assert.False(t, model.DB.Migrator().HasTable(&model.TeamGrant{}))
}
