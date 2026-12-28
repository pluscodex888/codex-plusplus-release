package controller

import (
	"net/http"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func BeginTeamToolOperation(c *gin.Context) {
	beginTeamToolOperation(c, teamRuntimeRunService(c.Request.Context()))
}

func beginTeamToolOperation(c *gin.Context, s service.TeamRunService) {
	var request dto.TeamToolOperationBeginRequest
	if !decodeTeamControl(c, &request) {
		return
	}
	result, err := s.BeginToolOperation(c.Request.Context(), teamRuntimeOwner(c), c.Param("run_id"), request)
	if err != nil {
		teamRuntimeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": result})
}

func ReadTeamToolOperationStart(c *gin.Context) {
	if len(c.Request.URL.Query()) != 0 {
		teamRuntimeError(c, &dto.TeamProtocolError{Code: "team_operation_begin_invalid", Message: "start recovery accepts no query parameters", HTTPStatus: 400})
		return
	}
	s := teamRuntimeRunService(c.Request.Context())
	result, err := s.ReadToolOperationStart(c.Request.Context(), teamRuntimeOwner(c), c.Param("run_id"), c.Param("operation_id"))
	if err != nil {
		teamRuntimeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": result})
}
