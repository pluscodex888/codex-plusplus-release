package router

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestTeamVisualSourcesRouteIsAuthenticatedHistoricalRead(t *testing.T) {
	owner, _, token := setupTeamBridgeDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.TeamRun{}))
	t.Setenv("TEAM_CONTEXT_ENABLED", "false")
	t.Setenv("TEAM_EXECUTION_ENABLED", "false")
	t.Setenv("TEAM_PLANNER_ENABLED", "false")
	t.Setenv("TEAM_ROLE_RELAY_ENABLED", "false")
	engine := setupTeamBridgeRouter(t)
	path := "/api/team/runs/" + strings.Repeat("1", 32) + "/visual-design-candidates/" + strings.Repeat("2", 32) + "/sources"
	send := func(method, protocol, auth string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, nil)
		req.Header.Set("X-AiOpenTool-Team-Protocol", protocol)
		req.Header.Set("Authorization", auth)
		req.Header.Set("X-Answer-User-Id", "forged-owner")
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		return w
	}
	unlinked := send(http.MethodGet, "team-context/v1", "Bearer sk-"+token.Key)
	require.Equal(t, 401, unlinked.Code, unlinked.Body.String())
	require.Contains(t, unlinked.Body.String(), "team_auth_required")
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", owner.Id).Updates(&model.User{IdentityProvider: common.GetPointer(model.AnswerIdentityProvider), ExternalUserID: common.GetPointer("visual-linked-owner")}).Error)
	for _, tc := range []struct {
		name, protocol, auth string
		status               int
		code                 string
	}{
		{"read with scheduling disabled", "team-context/v1", "Bearer sk-" + token.Key, 404, "team_visual_design_candidate_not_found"},
		{"protocol still required", "", "Bearer sk-" + token.Key, 400, "team_client_upgrade_required"},
		{"token still required", "team-context/v1", "", 401, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := send(http.MethodGet, tc.protocol, tc.auth)
			require.Equal(t, tc.status, w.Code, w.Body.String())
			if tc.code != "" {
				require.Contains(t, w.Body.String(), tc.code)
			}
		})
	}
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
		w := send(method, "team-context/v1", "Bearer sk-"+token.Key)
		require.Equal(t, 404, w.Code, w.Body.String())
	}
	var after model.Token
	require.NoError(t, model.DB.First(&after, token.Id).Error)
	require.Equal(t, token, after, "provenance reads cannot debit quota or update token state")
	require.False(t, model.DB.Migrator().HasTable(&model.TeamVisualDesignCandidate{}))
	require.False(t, model.DB.Migrator().HasTable(&model.TeamToolOperation{}))
}
