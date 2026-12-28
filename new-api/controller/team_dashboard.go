package controller

import (
	"errors"
	"strconv"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func teamDashboardQuery(c *gin.Context) (service.TeamDashboardQuery, bool) {
	allowed := map[string]bool{"cursor": true, "limit": true, "data_version": true, "task_id": true, "kind": true}
	for key, values := range c.Request.URL.Query() {
		if !allowed[key] || len(values) != 1 {
			teamFailure(c, 400, "unknown or repeated dashboard query parameter")
			return service.TeamDashboardQuery{}, false
		}
	}
	q := service.TeamDashboardQuery{Cursor: c.Query("cursor"), DataVersion: c.Query("data_version"), TaskID: c.Query("task_id"), Kind: c.Query("kind")}
	if raw := c.Query("limit"); raw != "" {
		limit, err := strconv.Atoi(raw)
		if err != nil || limit < 1 || limit > 100 {
			teamFailure(c, 400, "limit must be between 1 and 100")
			return q, false
		}
		q.Limit = limit
	}
	if len(q.DataVersion) > 128 || len(q.Cursor) > 2048 {
		teamFailure(c, 400, "invalid dashboard query")
		return q, false
	}
	return q, true
}

func teamDashboardResponse(c *gin.Context, data any, err error) {
	c.Header("Cache-Control", "private, no-store")
	if err == nil {
		teamOK(c, data)
		return
	}
	var protocol *dto.TeamProtocolError
	if errors.As(err, &protocol) {
		c.JSON(protocol.HTTPStatus, gin.H{"success": false, "message": protocol.Message, "code": protocol.Code})
		return
	}
	teamError(c, err)
}

func ListTeamDashboardProjects(c *gin.Context) {
	q, ok := teamDashboardQuery(c)
	if !ok {
		return
	}
	data, err := (service.TeamDashboardService{DB: model.DB}).Projects(c.Request.Context(), c.GetInt("id"), q)
	teamDashboardResponse(c, data, err)
}

func GetTeamDashboardProgress(c *gin.Context) {
	q, ok := teamDashboardQuery(c)
	if !ok {
		return
	}
	data, err := (service.TeamDashboardService{DB: model.DB}).Progress(c.Request.Context(), c.GetInt("id"), c.Param("project_id"), q)
	teamDashboardResponse(c, data, err)
}

func GetTeamProjectRecordStatus(c *gin.Context) {
	if len(c.Request.URL.Query()) != 0 {
		teamFailure(c, 400, "record status does not accept query parameters")
		return
	}
	registry, err := service.LoadTeamProjectRepositoryRegistry()
	if err != nil {
		teamFailure(c, 503, "project repository registry unavailable")
		return
	}
	data, err := (service.TeamProjectArchiveService{DB: model.DB, Registry: registry}).ReadProjectRecordStatus(c.Request.Context(), c.GetInt("id"), c.Param("project_id"))
	teamDashboardResponse(c, data, err)
}

func GetTeamDashboardTask(c *gin.Context) {
	q, ok := teamDashboardQuery(c)
	if !ok {
		return
	}
	data, err := (service.TeamDashboardService{DB: model.DB}).Task(c.Request.Context(), c.GetInt("id"), c.Param("project_id"), c.Param("task_id"), q)
	teamDashboardResponse(c, data, err)
}

func ListTeamDashboardDocuments(c *gin.Context) {
	q, ok := teamDashboardQuery(c)
	if !ok {
		return
	}
	data, err := (service.TeamDashboardService{DB: model.DB}).Documents(c.Request.Context(), c.GetInt("id"), c.Param("project_id"), c.Param("document_id"), q)
	teamDashboardResponse(c, data, err)
}

func GetTeamDashboardDocumentBody(c *gin.Context) {
	version, ok := teamDocumentReadVersion(c)
	if !ok {
		return
	}
	data, err := (service.TeamDashboardService{DB: model.DB}).DocumentBody(c.Request.Context(), c.GetInt("id"), c.Param("project_id"), c.Param("document_id"), c.Param("version_id"), version)
	// Bodies are JSON strings, never interpreted as HTML by this endpoint.
	c.Header("Cache-Control", "private, no-store")
	c.Header("X-Content-Type-Options", "nosniff")
	teamDashboardResponse(c, data, err)
}

func teamDocumentReadVersion(c *gin.Context) (string, bool) {
	for key, values := range c.Request.URL.Query() {
		if key != "data_version" || len(values) != 1 || len(values[0]) > 128 {
			teamFailure(c, 400, "invalid document version query")
			return "", false
		}
	}
	return c.Query("data_version"), true
}

func ListTeamDashboardEvidenceVersions(c *gin.Context) {
	q, ok := teamDashboardQuery(c)
	if !ok {
		return
	}
	data, err := (service.TeamDashboardService{DB: model.DB}).EvidenceVersions(c.Request.Context(), c.GetInt("id"), c.Param("project_id"), q)
	teamDashboardResponse(c, data, err)
}
