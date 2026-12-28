package controller

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// Explicit document import is distinct from all read-only dashboard routes.
// Configuration supplies every repository URL, directory and Git executable.
func ImportTeamProjectGitDocuments(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4096)
	decoder := json.NewDecoder(c.Request.Body)
	decoder.DisallowUnknownFields()
	var input service.TeamProjectDocumentImportInput
	if err := decoder.Decode(&input); err != nil {
		teamFailure(c, 400, "invalid document import payload")
		return
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		teamFailure(c, 400, "invalid trailing document import payload")
		return
	}
	registry, err := service.LoadTeamProjectRepositoryRegistry()
	if err != nil {
		teamFailure(c, 503, "repository configuration unavailable")
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 45*time.Second)
	defer cancel()
	result, err := (service.TeamProjectDocumentImportService{DB: model.DB, Registry: registry}).ImportPage(ctx, c.GetInt("id"), c.Param("project_id"), input)
	teamDashboardResponse(c, result, err)
}
