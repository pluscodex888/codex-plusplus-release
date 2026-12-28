package controller

import (
	"net/http"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// POST carries the original frozen request; this handler is strictly read-only.
// In particular it must never share StartTeamRun's planner enqueue side effect.
func LookupTeamRun(c *gin.Context) {
	var request dto.TeamStartRequest
	if !decodeTeamControl(c, &request) {
		return
	}
	result, err := (service.TeamRunService{DB: model.DB}).LookupStart(c.Request.Context(), teamRuntimeOwner(c), request)
	if err != nil {
		teamRuntimeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": result})
}
