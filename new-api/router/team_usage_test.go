package router

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
)

func TestTeamUsageRoutesRequireExistingUserAuthentication(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := setupTeamBridgeRouter(t)
	for _, tc := range []struct{ method, path string }{{"GET", "/api/team/instances/1/usage"}, {"GET", "/api/team/instances/1/usage/steps"}, {"POST", "/api/team/instances/1/usage/compare"}} {
		t.Run(tc.path, func(t *testing.T) {
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
			assert.Equal(t, http.StatusUnauthorized, w.Code)
		})
	}
}
