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

func TestTeamContextReceiptRouteUsesContextGateAndTokenOwnerWithoutExecution(t *testing.T) {
	owner, _, token := setupTeamBridgeDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.TeamContextReceipt{}))
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", owner.Id).Updates(&model.User{IdentityProvider: common.GetPointer(model.AnswerIdentityProvider), ExternalUserID: common.GetPointer("receipt-linked-owner")}).Error)
	t.Setenv("TEAM_EXECUTION_ENABLED", "false")
	t.Setenv("TEAM_PLANNER_ENABLED", "false")
	t.Setenv("TEAM_ROLE_RELAY_ENABLED", "false")
	engine := setupTeamBridgeRouter(t)
	for _, tc := range []struct {
		name, enabled, protocol, authorization string
		status                                 int
		code                                   string
	}{
		{"default disabled", "", "team-context/v1", "Bearer sk-" + token.Key, 503, "team_context_disabled"},
		{"protocol required", "true", "", "Bearer sk-" + token.Key, 400, "team_client_upgrade_required"},
		{"token required", "true", "team-context/v1", "", 401, ""},
		{"authenticated read without execution", "true", "team-context/v1", "Bearer sk-" + token.Key, 404, "team_context_not_found"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("TEAM_CONTEXT_ENABLED", tc.enabled)
			req := httptest.NewRequest(http.MethodGet, "/api/team/context-receipts/"+common.GetUUID(), nil)
			req.Header.Set("Authorization", tc.authorization)
			req.Header.Set("X-AiOpenTool-Team-Protocol", tc.protocol)
			req.Header.Set("New-Api-User", "202")
			req.Header.Set("X-Answer-User-Id", "spoofed")
			w := httptest.NewRecorder()
			engine.ServeHTTP(w, req)
			assert.Equal(t, tc.status, w.Code, w.Body.String())
			if tc.code != "" {
				assert.Contains(t, w.Body.String(), tc.code)
			}
		})
	}
	var after model.Token
	require.NoError(t, model.DB.First(&after, token.Id).Error)
	assert.Equal(t, token, after)
	assert.False(t, model.DB.Migrator().HasTable(&model.TeamRun{}))
	assert.False(t, model.DB.Migrator().HasTable(&model.TeamPlannerAttempt{}))
}
