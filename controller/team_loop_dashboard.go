package controller

import (
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"time"
)

func GetTeamLoopDashboard(c *gin.Context) {
	for key, values := range c.Request.URL.Query() {
		if key != "cursor" || len(values) != 1 {
			teamFailure(c, 400, "invalid loop dashboard query")
			return
		}
	}
	value, err := (service.TeamLoopObservationService{DB: model.DB}).Dashboard(c.Request.Context(), c.GetInt("id"), c.Param("project_id"), c.Query("cursor"), time.Now().Unix())
	teamDashboardResponse(c, value, err)
}
