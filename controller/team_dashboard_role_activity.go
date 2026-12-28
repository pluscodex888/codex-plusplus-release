package controller

import (
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func GetTeamDashboardRoleActivity(c *gin.Context) {
	q, ok := teamDashboardQuery(c)
	if !ok {
		return
	}
	data, err := (service.TeamDashboardService{DB: model.DB}).RoleActivity(c.Request.Context(), c.GetInt("id"), c.Param("project_id"), c.Param("run_id"), c.Param("role_key"), q)
	teamDashboardResponse(c, data, err)
}
