package middleware

import (
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"net/http/httptest"
	"testing"
)

func TestTeamContextGateIsIndependentAndFailsClosed(t *testing.T) {
	t.Setenv("TEAM_CONTEXT_ENABLED", "false")
	r := gin.New()
	r.POST("/context", TeamContextGate(), func(c *gin.Context) { c.Status(204) })
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("POST", "/context", nil))
	assert.Equal(t, 503, w.Code)
	t.Setenv("TEAM_CONTEXT_ENABLED", "true")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("POST", "/context", nil))
	assert.Equal(t, 400, w.Code)
	req := httptest.NewRequest("POST", "/context", nil)
	req.Header.Set("X-AiOpenTool-Team-Protocol", "team-read/v1")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	assert.Equal(t, 400, w.Code)
	req.Header.Set("X-AiOpenTool-Team-Protocol", "team-context/v1")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	assert.Equal(t, 204, w.Code)
}

func TestTeamExecutionGateRequiresEveryRuntimeConsumer(t *testing.T) {
	t.Setenv("TEAM_EXECUTION_ENABLED", "true")
	t.Setenv("TEAM_PLANNER_ENABLED", "")
	t.Setenv("TEAM_ROLE_RELAY_ENABLED", "true")
	r := gin.New()
	r.POST("/runs", TeamExecutionGate(), func(c *gin.Context) { c.Status(204) })
	request := httptest.NewRequest("POST", "/runs", nil)
	request.Header.Set("X-AiOpenTool-Team-Protocol", "team-context/v1")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, request)
	assert.Equal(t, 503, w.Code)
	assert.Contains(t, w.Body.String(), "team_planner_disabled")

	t.Setenv("TEAM_PLANNER_ENABLED", "true")
	t.Setenv("TEAM_ROLE_RELAY_ENABLED", "")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, request)
	assert.Equal(t, 503, w.Code)
	assert.Contains(t, w.Body.String(), "team_role_relay_disabled")

	t.Setenv("TEAM_ROLE_RELAY_ENABLED", "true")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, request)
	assert.Equal(t, 204, w.Code)
}
