package controller

import (
	"github.com/QuantumNous/new-api/dto"
	"github.com/gin-gonic/gin"
	"io"
	"net/http"
)

func RecoverTeamTaskBudget(c *gin.Context) {
	reader := http.MaxBytesReader(c.Writer, c.Request.Body, dto.TeamTaskBudgetRecoveryBodyLimit)
	defer reader.Close()
	body, err := io.ReadAll(reader)
	if err != nil {
		teamRuntimeError(c, &dto.TeamProtocolError{Code: "team_control_invalid", HTTPStatus: 400, Message: "invalid budget recovery request"})
		return
	}
	response, err := teamRuntimeRunService(c.Request.Context()).RecoverTaskBudget(c.Request.Context(), teamRuntimeOwner(c), c.Param("run_id"), c.Param("task_id"), body)
	if err != nil {
		teamRuntimeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": response})
}
