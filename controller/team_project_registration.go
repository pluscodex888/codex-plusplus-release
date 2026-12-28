package controller

import (
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func RegisterTeamDashboardProject(c *gin.Context) {
	var input service.TeamProjectRegistrationInput
	if !decodeTeamRequest(c, &input) {
		return
	}
	registry, err := service.LoadTeamProjectRepositoryRegistry()
	if err != nil {
		teamFailure(c, 503, "project repository registry unavailable")
		return
	}
	result, err := (service.TeamProjectRepositoryService{DB: model.DB, Registry: registry}).Register(c.Request.Context(), c.GetInt("id"), input)
	teamDashboardResponse(c, result, err)
}
