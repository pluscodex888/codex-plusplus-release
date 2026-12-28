package controller

import (
	"net/http"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func GetTeamContextReceipt(c *gin.Context) {
	snapshot, err := (service.TeamContextService{DB: model.DB}).ReadSnapshot(c.Request.Context(), teamRuntimeOwner(c), c.Param("receipt_id"))
	if err != nil {
		teamRuntimeError(c, err)
		return
	}
	body, err := snapshot.ResponseJSON()
	if err != nil {
		teamRuntimeError(c, err)
		return
	}
	c.Data(http.StatusOK, "application/json; charset=utf-8", body)
}
