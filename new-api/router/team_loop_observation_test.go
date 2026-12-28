package router

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestTeamLoopRoutesRequireExistingUserAuthentication(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := setupTeamBridgeRouter(t)
	for _, item := range []struct{ method, path string }{{http.MethodPost, "/api/team/dashboard/projects/project-a/workflows/release/observations"}, {http.MethodGet, "/api/team/dashboard/projects/project-a/workflows/release/loop-review"}} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(item.method, item.path, nil))
		require.Equal(t, http.StatusUnauthorized, w.Code, item.path)
	}
}
