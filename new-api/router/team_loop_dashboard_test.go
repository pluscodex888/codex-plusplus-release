package router

import (
	"github.com/stretchr/testify/require"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestTeamLoopDashboardRouteRequiresAuthentication(t *testing.T) {
	r := setupTeamBridgeRouter(t)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/team/dashboard/projects/project-a/loop-reviews", nil))
	require.Equal(t, 401, w.Code)
}
