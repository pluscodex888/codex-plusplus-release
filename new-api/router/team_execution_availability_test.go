package router

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestTeamContextExecutionAvailabilityMatchesAuthenticatedRuntimeGates(t *testing.T) {
	owner, _, token := setupTeamBridgeDB(t)
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", owner.Id).Updates(&model.User{IdentityProvider: common.GetPointer(model.AnswerIdentityProvider), ExternalUserID: common.GetPointer("linked-execution-owner")}).Error)
	require.NoError(t, model.DB.AutoMigrate(&model.TeamRun{}, &model.TeamGrant{}, &model.TeamModelStep{}, &model.TeamToolOperation{}))
	t.Setenv("TEAM_BRIDGE_READ_ENABLED", "true")
	engine := setupTeamBridgeRouter(t)
	// Compare the advertised independent context path with the real middleware
	// chain. The terminal test handler creates no task, grant or model request.
	engine.POST("/fixture/runtime-gates", middleware.TokenAuthReadOnly(), middleware.TeamContextGate(), middleware.TeamExecutionGate(), middleware.TeamAuthenticatedOwner(), func(c *gin.Context) { c.Status(http.StatusNoContent) })
	var beforeUser model.User
	var beforeToken model.Token
	require.NoError(t, model.DB.First(&beforeUser, owner.Id).Error)
	require.NoError(t, model.DB.First(&beforeToken, token.Id).Error)
	request := func(method, path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, nil)
		req.Header.Set("Authorization", "Bearer sk-"+token.Key)
		req.Header.Set("X-AiOpenTool-Team-Protocol", "team-context/v1")
		req.Header.Set("X-Answer-User-Id", "forged-owner")
		req.Header.Set("New-Api-User", "202")
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		return w
	}
	gates := []string{"TEAM_CONTEXT_ENABLED", "TEAM_EXECUTION_ENABLED", "TEAM_PLANNER_ENABLED", "TEAM_ROLE_RELAY_ENABLED"}
	read := func(t *testing.T, wantEnabled bool) {
		t.Helper()
		w := request(http.MethodGet, "/api/team/bridge/v1/capabilities?user_id=202")
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var reply struct {
			Data struct {
				Protocol         string                    `json:"protocol"`
				ReadEnabled      bool                      `json:"read_enabled"`
				ExecutionEnabled *bool                     `json:"execution_enabled"`
				DefaultBudget    service.TeamDefaultBudget `json:"default_budget"`
				ContextExecution struct {
					Protocol string `json:"protocol"`
					Enabled  *bool  `json:"enabled"`
				} `json:"context_execution"`
			} `json:"data"`
		}
		require.NoError(t, common.Unmarshal(w.Body.Bytes(), &reply))
		require.Equal(t, "team-read/v1", reply.Data.Protocol)
		require.True(t, reply.Data.ReadEnabled)
		require.NotNil(t, reply.Data.ExecutionEnabled)
		require.False(t, *reply.Data.ExecutionEnabled, "the original directory protocol never executes")
		require.Equal(t, "team-context/v1", reply.Data.ContextExecution.Protocol)
		require.NotNil(t, reply.Data.ContextExecution.Enabled)
		require.Equal(t, wantEnabled, *reply.Data.ContextExecution.Enabled)
		require.Equal(t, service.ReadTeamDefaultBudget(), reply.Data.DefaultBudget)
		require.NotContains(t, w.Body.String(), token.Key)
		require.NotContains(t, w.Body.String(), "forged-owner")
	}
	for mask := 0; mask < 16; mask++ {
		t.Run(fmt.Sprintf("gates_%04b", mask), func(t *testing.T) {
			for bit, gate := range gates {
				value := ""
				if mask&(1<<bit) != 0 {
					value = "true"
				}
				t.Setenv(gate, value)
			}
			read(t, mask == 15)
			w := request(http.MethodPost, "/fixture/runtime-gates")
			if mask == 15 {
				require.Equal(t, http.StatusNoContent, w.Code)
			} else {
				require.Equal(t, http.StatusServiceUnavailable, w.Code)
			}
		})
	}
	var afterUser model.User
	var afterToken model.Token
	require.NoError(t, model.DB.First(&afterUser, owner.Id).Error)
	require.NoError(t, model.DB.First(&afterToken, token.Id).Error)
	require.Equal(t, beforeUser, afterUser)
	require.Equal(t, beforeToken, afterToken)
	for _, table := range []any{&model.TeamRun{}, &model.TeamGrant{}, &model.TeamModelStep{}, &model.TeamToolOperation{}} {
		var count int64
		require.NoError(t, model.DB.Model(table).Count(&count).Error)
		require.Zero(t, count)
	}
	t.Run("unlinked_owner_cannot_enable_context_execution", func(t *testing.T) {
		for _, gate := range gates {
			t.Setenv(gate, "true")
		}
		require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", owner.Id).Updates(map[string]any{"identity_provider": nil, "external_user_id": nil}).Error)
		read(t, false)
		w := request(http.MethodPost, "/fixture/runtime-gates")
		require.Equal(t, http.StatusUnauthorized, w.Code)
	})
}
