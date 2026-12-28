package controller

import (
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func GetTeamEvaluationSummary(c *gin.Context) {
	id, ok := parseTeamID(c)
	if !ok {
		return
	}
	query := c.Request.URL.Query()
	for key, values := range query {
		if key != "review_id" || len(values) != 1 || len(values[0]) > 64 {
			teamFailure(c, 400, "only one review_id selector is allowed")
			return
		}
	}
	data, err := (service.TeamEvaluationService{DB: model.DB}).Summary(c.Request.Context(), c.GetInt("id"), id, c.Param("evaluation_id"), c.Param("result_id"), query.Get("review_id"))
	teamDashboardResponse(c, data, err)
}
