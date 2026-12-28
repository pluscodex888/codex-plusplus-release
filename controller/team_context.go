package controller

import (
	"errors"
	"io"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func teamRuntimeOwner(c *gin.Context) service.TeamOwner {
	return service.TeamOwner{UserID: c.GetInt("id"), AnswerUserID: common.GetContextKeyString(c, constant.ContextKeyAnswerUserID)}
}

func teamRuntimeError(c *gin.Context, err error) {
	var protocol *dto.TeamProtocolError
	if !errors.As(err, &protocol) {
		common.SysLog("team runtime storage failure request_id=" + c.GetString(common.RequestIdKey) + ": " + err.Error())
		protocol = &dto.TeamProtocolError{Code: "team_storage_unavailable", Message: "team state is temporarily unavailable", HTTPStatus: http.StatusServiceUnavailable, Retryable: true}
	}
	c.AbortWithStatusJSON(protocol.HTTPStatus, gin.H{"error": gin.H{"code": protocol.Code, "message": protocol.Message, "request_id": c.GetString(common.RequestIdKey), "retryable": protocol.Retryable}})
}

func SubmitTeamContext(c *gin.Context) {
	reader := http.MaxBytesReader(c.Writer, c.Request.Body, dto.TeamContextByteBudget)
	defer reader.Close()
	body, err := io.ReadAll(reader)
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			teamRuntimeError(c, &dto.TeamProtocolError{Code: "team_context_too_large", Message: "team context exceeds the byte budget", HTTPStatus: 413})
		} else {
			teamRuntimeError(c, &dto.TeamProtocolError{Code: "team_context_invalid", Message: "could not read context envelope", HTTPStatus: 400})
		}
		return
	}
	s := service.TeamContextService{DB: model.DB}
	var receipt *dto.TeamContextReceipt
	if c.Param("project_id") == "" {
		receipt, err = s.Adopt(c.Request.Context(), teamRuntimeOwner(c), body)
	} else {
		var envelope dto.TeamContextEnvelope
		if common.DecodeJsonStrict(body, &envelope) != nil || envelope.ProjectID != c.Param("project_id") {
			teamRuntimeError(c, &dto.TeamProtocolError{Code: "team_context_invalid", Message: "project context does not match the route", HTTPStatus: 400})
			return
		}
		receipt, err = s.Submit(c.Request.Context(), teamRuntimeOwner(c), body)
	}
	if err != nil {
		teamRuntimeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": receipt})
}
