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

func TestTeamRunLookupRecoveryRouteRequiresAuthenticatedOwnerWithoutCharging(t *testing.T) {
	owner, _, token := setupTeamBridgeDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.TeamContextReceipt{}))
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", owner.Id).Updates(&model.User{
		IdentityProvider: common.GetPointer(model.AnswerIdentityProvider), ExternalUserID: common.GetPointer("lookup-linked-owner"),
	}).Error)
	t.Setenv("TEAM_EXECUTION_ENABLED", "false")
	t.Setenv("TEAM_CONTEXT_ENABLED", "false")
	engine := setupTeamBridgeRouter(t)
	const body = `{"model":"team:1","context_receipt_id":"missing-receipt","client_turn_id":"lookup-turn","idempotency_key":"lookup-start","input":"a side question"}`
	for _, tc := range []struct {
		name, protocol, auth string
		status               int
	}{
		{"protocol required", "", "Bearer sk-" + token.Key, http.StatusBadRequest},
		{"authentication required", "team-context/v1", "", http.StatusUnauthorized},
		{"read available with execution disabled", "team-context/v1", "Bearer sk-" + token.Key, http.StatusNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodPost, "/api/team/runs/lookup", strings.NewReader(body))
			request.Header.Set("X-AiOpenTool-Team-Protocol", tc.protocol)
			request.Header.Set("Authorization", tc.auth)
			request.Header.Set("X-Answer-User-Id", "forged-owner")
			request.Header.Set("New-Api-User", "202")
			response := httptest.NewRecorder()
			engine.ServeHTTP(response, request)
			require.Equal(t, tc.status, response.Code, response.Body.String())
			if tc.status == http.StatusNotFound {
				assert.Contains(t, response.Body.String(), "team_context_not_found")
			}
		})
	}
	var after model.Token
	require.NoError(t, model.DB.First(&after, token.Id).Error)
	assert.Equal(t, token, after, "read-only recovery must not charge or update token access time")
	assert.False(t, model.DB.Migrator().HasTable(&model.TeamRun{}))
	assert.False(t, model.DB.Migrator().HasTable(&model.TeamPlannerAttempt{}))
}
