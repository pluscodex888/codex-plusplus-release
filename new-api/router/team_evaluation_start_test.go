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

func TestTeamEvaluationStartRouteKeepsExecutionAndOwnerGates(t *testing.T) {
	owner, _, token := setupTeamBridgeDB(t)
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", owner.Id).Updates(&model.User{IdentityProvider: common.GetPointer(model.AnswerIdentityProvider), ExternalUserID: common.GetPointer("evaluation-owner")}).Error)
	engine := setupTeamBridgeRouter(t)
	for _, tc := range []struct {
		name, execution, planner, relay, protocol, auth string
		status                                          int
		code                                            string
	}{
		{"disabled", "false", "true", "true", "team-context/v1", "Bearer sk-" + token.Key, 503, "team_execution_disabled"},
		{"planner disabled", "true", "false", "true", "team-context/v1", "Bearer sk-" + token.Key, 503, "team_planner_disabled"},
		{"relay disabled", "true", "true", "false", "team-context/v1", "Bearer sk-" + token.Key, 503, "team_role_relay_disabled"},
		{"protocol required", "true", "true", "true", "", "Bearer sk-" + token.Key, 400, "team_client_upgrade_required"},
		{"authentication required", "true", "true", "true", "team-context/v1", "", 401, ""},
		{"invalid body cannot dispatch", "true", "true", "true", "team-context/v1", "Bearer sk-" + token.Key, 400, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("TEAM_EXECUTION_ENABLED", tc.execution)
			t.Setenv("TEAM_PLANNER_ENABLED", tc.planner)
			t.Setenv("TEAM_ROLE_RELAY_ENABLED", tc.relay)
			req := httptest.NewRequest(http.MethodPost, "/api/team/runs/evaluations", strings.NewReader(`{"unknown":true}`))
			req.Header.Set("Authorization", tc.auth)
			req.Header.Set("X-AiOpenTool-Team-Protocol", tc.protocol)
			w := httptest.NewRecorder()
			engine.ServeHTTP(w, req)
			assert.Equal(t, tc.status, w.Code, w.Body.String())
			if tc.code != "" {
				assert.Contains(t, w.Body.String(), tc.code)
			}
		})
	}
	assert.False(t, model.DB.Migrator().HasTable(&model.TeamRun{}))
	assert.False(t, model.DB.Migrator().HasTable(&model.TeamEvaluationPlan{}))
}
