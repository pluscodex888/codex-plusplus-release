package controller

import (
	"net/http"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func GetTeamVisualRevokeContext(c *gin.Context) {
	if c.Request.URL.RawQuery != "" {
		teamRuntimeError(c, &dto.TeamProtocolError{Code: "team_visual_decision_invalid", Message: "visual revoke context does not accept query parameters", HTTPStatus: http.StatusBadRequest})
		return
	}
	source, raw, ok := readTeamVisualConfirmationRequest(c)
	if !ok {
		return
	}
	result, err := (service.TeamVisualConfirmationService{DB: model.DB}).ReadRevokeContext(c.Request.Context(), teamRuntimeOwner(c), source, c.Param("project_id"), c.Param("decision_id"), raw)
	if err != nil {
		teamRuntimeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": result})
}
