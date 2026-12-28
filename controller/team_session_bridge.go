package controller

import (
	"errors"
	"io"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func teamSessionBridgeError(c *gin.Context, err error) {
	var protocol *dto.TeamProtocolError
	if !errors.As(err, &protocol) {
		protocol = &dto.TeamProtocolError{Code: "team_storage_unavailable", Message: "team state is temporarily unavailable", HTTPStatus: http.StatusServiceUnavailable, Retryable: true}
	}
	c.AbortWithStatusJSON(protocol.HTTPStatus, gin.H{"error": gin.H{"code": protocol.Code, "message": protocol.Message, "request_id": c.GetString(common.RequestIdKey), "retryable": protocol.Retryable}})
}

func PrepareTeamSessionBridge(c *gin.Context) {
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 128*1024))
	if err != nil {
		teamSessionBridgeError(c, &dto.TeamProtocolError{Code: "team_bridge_invalid", Message: "could not read bridge request", HTTPStatus: http.StatusBadRequest})
		return
	}
	var request dto.TeamSessionBridgeRequest
	if common.DecodeJsonStrict(body, &request) != nil {
		teamSessionBridgeError(c, &dto.TeamProtocolError{Code: "team_bridge_invalid", Message: "invalid bridge request", HTTPStatus: http.StatusBadRequest})
		return
	}
	receipt, err := (service.TeamSessionBridgeService{DB: model.DB}).Prepare(c.Request.Context(), teamRuntimeOwner(c), request)
	if err != nil {
		teamSessionBridgeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": receipt})
}

func GetTeamSessionBridge(c *gin.Context) {
	receipt, err := (service.TeamSessionBridgeService{DB: model.DB}).Read(c.Request.Context(), teamRuntimeOwner(c), c.Param("intent_id"))
	if err != nil {
		teamSessionBridgeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": receipt})
}

func AcknowledgeTeamSessionBridge(c *gin.Context) {
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 16*1024))
	if err != nil {
		teamSessionBridgeError(c, &dto.TeamProtocolError{Code: "team_bridge_invalid", Message: "could not read bridge acknowledgement", HTTPStatus: http.StatusBadRequest})
		return
	}
	var request dto.TeamSessionBridgeAckRequest
	if common.DecodeJsonStrict(body, &request) != nil {
		teamSessionBridgeError(c, &dto.TeamProtocolError{Code: "team_bridge_invalid", Message: "invalid bridge acknowledgement", HTTPStatus: http.StatusBadRequest})
		return
	}
	receipt, err := (service.TeamSessionBridgeService{DB: model.DB}).Acknowledge(c.Request.Context(), teamRuntimeOwner(c), c.Param("intent_id"), request.Applied, request.ObservedDigest)
	if err != nil {
		teamSessionBridgeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": receipt})
}
