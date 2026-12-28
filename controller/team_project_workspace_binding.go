package controller

import (
	"net/http"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// Metadata establishes owned project identity without enabling context or runs.
func GetTeamProjectMetadataCapabilities(c *gin.Context) {
	owner := common.GetContextKeyString(c, constant.ContextKeyAnswerUserID)
	if c.GetInt("id") <= 0 || owner == "" {
		teamFailure(c, http.StatusUnauthorized, "authenticated team owner is required")
		return
	}
	teamOK(c, gin.H{"protocol": "team-project-metadata/v1", "project_metadata_enabled": true,
		"owner_scope": teamBridgeOwnerScope{AnswerUserID: owner, RelayUserID: strconv.Itoa(c.GetInt("id"))}})
}

// Client API tokens do not share the dashboard browser's session/access-token
// authentication. Use the same owned data source behind the runtime boundary.
func ListTeamWorkspaceProjects(c *gin.Context) {
	var input struct {
		Cursor string `json:"cursor"`
		Limit  int    `json:"limit"`
	}
	if !decodeTeamRequest(c, &input) {
		return
	}
	if len(input.Cursor) > 2048 || input.Limit < 0 || input.Limit > 100 {
		teamFailure(c, 400, "invalid project page")
		return
	}
	data, err := (service.TeamDashboardService{DB: model.DB}).ProjectsForOwner(c.Request.Context(), teamRuntimeOwner(c), service.TeamDashboardQuery{Cursor: input.Cursor, Limit: input.Limit})
	teamDashboardResponse(c, data, err)
}

func BindTeamProjectWorkspace(c *gin.Context) {
	var input service.TeamProjectWorkspaceInput
	if !decodeTeamRequest(c, &input) {
		return
	}
	result, err := (service.TeamContextService{DB: model.DB}).BindWorkspace(c.Request.Context(), teamRuntimeOwner(c), c.Param("project_id"), input)
	if err != nil {
		teamRuntimeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": result})
}
