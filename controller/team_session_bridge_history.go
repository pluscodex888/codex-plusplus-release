package controller

import (
	"io"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func ImportTeamSessionBridgeHistory(c *gin.Context) {
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, dto.TeamHistoryByteBudget+64*1024))
	if err != nil {
		if len(body) >= dto.TeamHistoryByteBudget {
			teamSessionBridgeError(c, &dto.TeamProtocolError{Code: "team_history_too_large", Message: "team history exceeds the byte budget", HTTPStatus: http.StatusRequestEntityTooLarge})
		} else {
			teamSessionBridgeError(c, &dto.TeamProtocolError{Code: "team_bridge_history_invalid", Message: "could not read history import", HTTPStatus: http.StatusBadRequest})
		}
		return
	}
	var request dto.TeamSessionBridgeHistoryImportRequest
	if common.DecodeJsonStrict(body, &request) != nil {
		teamSessionBridgeError(c, &dto.TeamProtocolError{Code: "team_bridge_history_invalid", Message: "invalid history import", HTTPStatus: http.StatusBadRequest})
		return
	}
	receipt, err := (service.TeamSessionBridgeService{DB: model.DB}).ImportHistory(c.Request.Context(), teamRuntimeOwner(c), c.Param("intent_id"), request)
	if err != nil {
		teamSessionBridgeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": receipt})
}

func GetTeamSessionBridgeHistory(c *gin.Context) {
	receipt, err := (service.TeamSessionBridgeService{DB: model.DB}).ReadHistory(c.Request.Context(), teamRuntimeOwner(c), c.Param("intent_id"))
	if err != nil {
		teamSessionBridgeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": receipt})
}
