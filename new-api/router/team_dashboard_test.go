package router

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
)

func TestTeamDashboardRoutesRequireExistingUserAuthentication(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := setupTeamBridgeRouter(t)
	registration := httptest.NewRecorder()
	r.ServeHTTP(registration, httptest.NewRequest(http.MethodPost, "/api/team/dashboard/projects", nil))
	assert.Equal(t, http.StatusUnauthorized, registration.Code, "project registration uses existing account authentication")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/team/dashboard/projects/project-a/documents/doc-a/versions/version-a/restore?data_version=fact-documents-v1:cut-a", nil))
	assert.Equal(t, http.StatusUnauthorized, w.Code, "restoration must use existing authenticated project routes")
	for _, path := range []string{"/api/team/dashboard/projects", "/api/team/dashboard/projects/repository-choices", "/api/team/dashboard/projects/project-a/progress", "/api/team/dashboard/projects/project-a/record-status", "/api/team/dashboard/projects/project-a/tasks/task-a", "/api/team/dashboard/projects/project-a/documents", "/api/team/dashboard/projects/project-a/documents/doc-a/versions", "/api/team/dashboard/projects/project-a/documents/doc-a/versions/version-a", "/api/team/dashboard/projects/project-a/evidence-versions"} {
		t.Run(path, func(t *testing.T) {
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
			assert.Equal(t, http.StatusUnauthorized, w.Code)
		})
	}
}
