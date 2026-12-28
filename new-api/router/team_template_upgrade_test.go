package router

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTemplateUpgradeRouteRequiresDashboardUserAuthentication(t *testing.T) {
	engine := setupTeamBridgeRouter(t)
	registered := false
	for _, route := range engine.Routes() {
		if route.Method == http.MethodPost && route.Path == "/api/team/instances/:id/template-upgrade" {
			registered = true
		}
	}
	require.True(t, registered, "test the real router registration, not an isolated mock handler")
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/api/team/instances/1/template-upgrade", strings.NewReader(`{"expected_template_revision":1,"expected_execution_config_revision":1,"expected_catalog_revision":1,"target_template_revision":2}`))
	request.Header.Set("New-Api-User", "1")
	engine.ServeHTTP(recorder, request)
	assert.Equal(t, http.StatusUnauthorized, recorder.Code, "an owner header alone must not authorize configuration mutation")
}
