package router

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTeamResultRecoveryIdentityWithAllWorkGatesClosed(t *testing.T) {
	for _, key := range []string{"TEAM_BRIDGE_READ_ENABLED", "TEAM_CONTEXT_ENABLED", "TEAM_EXECUTION_ENABLED", "TEAM_PLANNER_ENABLED", "TEAM_ROLE_RELAY_ENABLED"} {
		t.Setenv(key, "false")
	}
	owner, _, token := setupTeamBridgeDB(t)
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", owner.Id).Updates(&model.User{IdentityProvider: common.GetPointer(model.AnswerIdentityProvider), ExternalUserID: common.GetPointer("answer-linked-owner")}).Error)
	engine := setupTeamBridgeRouter(t)
	var before model.Token
	require.NoError(t, model.DB.First(&before, token.Id).Error)
	for _, tc := range []struct {
		name, method, path, auth, protocol string
		status                             int
	}{
		{"authenticated", "GET", "/api/team/recovery/capabilities?user_id=202", "Bearer sk-" + token.Key, "team-context/v1", 200},
		{"no identity", "GET", "/api/team/recovery/capabilities", "", "team-context/v1", 401},
		{"no protocol", "GET", "/api/team/recovery/capabilities", "Bearer sk-" + token.Key, "", 400},
		{"directory stays closed", "GET", "/api/team/bridge/v1/capabilities", "Bearer sk-" + token.Key, "team-context/v1", 503},
		{"start stays closed", "POST", "/api/team/runs", "Bearer sk-" + token.Key, "team-context/v1", 503},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, nil)
			req.Header.Set("Authorization", tc.auth)
			req.Header.Set("X-AiOpenTool-Team-Protocol", tc.protocol)
			req.Header.Set("New-Api-User", "202")
			req.Header.Set("X-Answer-User-Id", "injected")
			w := httptest.NewRecorder()
			engine.ServeHTTP(w, req)
			require.Equal(t, tc.status, w.Code, w.Body.String())
			if tc.status == http.StatusOK {
				assert.JSONEq(t, `{"success":true,"message":"","data":{"protocol":"team-result-recovery/v1","result_recovery_enabled":true,"owner_scope":{"answer_user_id":"answer-linked-owner","relay_user_id":"101"}}}`, w.Body.String())
			}
		})
	}
	var after model.Token
	require.NoError(t, model.DB.First(&after, token.Id).Error)
	assert.Equal(t, before, after, "identity discovery must not consume quota or mutate token")
}

func TestTeamResultRecoveryRequiresLinkedOwner(t *testing.T) {
	_, _, token := setupTeamBridgeDB(t)
	engine := setupTeamBridgeRouter(t)
	req := httptest.NewRequest(http.MethodGet, "/api/team/recovery/capabilities", nil)
	req.Header.Set("Authorization", "Bearer sk-"+token.Key)
	req.Header.Set("X-AiOpenTool-Team-Protocol", "team-context/v1")
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	require.Equal(t, http.StatusUnauthorized, w.Code, w.Body.String())
}
