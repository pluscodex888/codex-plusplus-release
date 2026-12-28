package controller

import (
	"io"
	"net/http"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// GetTeamVisualDesignCandidateSources projects recorded provenance only. It
// neither displays an image nor approves a candidate or starts an operation.
func GetTeamVisualDesignCandidateSources(c *gin.Context) {
	reader := http.MaxBytesReader(c.Writer, c.Request.Body, 0)
	defer reader.Close()
	if _, err := io.ReadAll(reader); err != nil {
		teamRuntimeError(c, &dto.TeamProtocolError{Code: "team_visual_design_invalid", Message: "visual design reads do not accept a request body", HTTPStatus: http.StatusBadRequest})
		return
	}
	result, err := (service.TeamVisualDesignCandidateService{DB: model.DB}).ReadSources(c.Request.Context(), teamRuntimeOwner(c), c.Param("run_id"), c.Param("candidate_id"))
	if err != nil {
		teamRuntimeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": result})
}
