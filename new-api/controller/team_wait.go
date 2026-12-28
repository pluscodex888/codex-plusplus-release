package controller

import (
	"context"
	"net/http"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// GetTeamWaits only reads previously observed supervision facts. Reading a
// stalled run must never start a scan, role, model request, or recovery action.
// The independent control route remains readable after execution is disabled.
func GetTeamWaits(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
	defer cancel()
	snapshot, err := (service.TeamWaitService{DB: model.DB}).List(ctx, teamRuntimeOwner(c), c.Param("run_id"))
	if err != nil {
		teamRuntimeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": snapshot})
}
