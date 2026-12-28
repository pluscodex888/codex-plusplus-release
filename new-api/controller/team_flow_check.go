package controller

import (
	"context"
	"net/http"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// GetTeamFlowChecks reads persisted diagnostic state. Reading a due check is
// never a claim, a model request, or permission to bypass ordinary run gates.
func GetTeamFlowChecks(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
	defer cancel()
	snapshot, err := (service.TeamRunService{DB: model.DB}).ListFlowChecks(ctx, teamRuntimeOwner(c), c.Param("run_id"))
	if err != nil {
		teamRuntimeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": snapshot})
}
