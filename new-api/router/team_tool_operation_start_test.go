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

func TestTeamToolOperationStartRouteGatesAndRecovery(t *testing.T) {
	owner, _, token := setupTeamBridgeDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.TeamRun{}))
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", owner.Id).Updates(&model.User{IdentityProvider: common.GetPointer(model.AnswerIdentityProvider), ExternalUserID: common.GetPointer("start-recovery-owner")}).Error)
	t.Setenv("TEAM_EXECUTION_ENABLED", "false")
	t.Setenv("TEAM_CONTEXT_ENABLED", "false")
	engine := setupTeamBridgeRouter(t)
	id := strings.Repeat("1", 32)
	for _, tc := range []struct {
		method, path, protocol, auth string
		status                       int
		code                         string
	}{
		{http.MethodPost, "/api/team/runs/" + id + "/operations/begin", "team-context/v1", "Bearer sk-" + token.Key, 503, "team_execution_disabled"},
		{http.MethodGet, "/api/team/runs/" + id + "/operations/" + id + "/start", "", "Bearer sk-" + token.Key, 400, "team_client_upgrade_required"},
		{http.MethodGet, "/api/team/runs/" + id + "/operations/" + id + "/start", "team-context/v1", "", 401, ""},
		{http.MethodGet, "/api/team/runs/" + id + "/operations/" + id + "/start", "team-context/v1", "Bearer sk-" + token.Key, 404, "team_run_not_found"},
		{http.MethodGet, "/api/team/runs/" + id + "/operations/" + id + "/start?retry=true", "team-context/v1", "Bearer sk-" + token.Key, 400, "team_operation_begin_invalid"},
	} {
		t.Run(tc.method+tc.path+tc.protocol+tc.auth, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, nil)
			req.Header.Set("Authorization", tc.auth)
			req.Header.Set("X-AiOpenTool-Team-Protocol", tc.protocol)
			w := httptest.NewRecorder()
			engine.ServeHTTP(w, req)
			require.Equal(t, tc.status, w.Code, w.Body.String())
			if tc.code != "" {
				require.Contains(t, w.Body.String(), tc.code)
			}
		})
	}
	var after model.Token
	require.NoError(t, model.DB.First(&after, token.Id).Error)
	require.Equal(t, token, after)
}
