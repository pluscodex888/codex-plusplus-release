package controller

import (
	"time"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func prepareTeamReportSuccessor(c *gin.Context, runID, taskID, clientID, token string, request dto.TeamReportCorrectionSuccessorRequest) (*dto.TeamExecutionGrant, error) {
	s := teamRuntimeRunService(c.Request.Context())
	owner := teamRuntimeOwner(c)
	run, err := s.Read(c.Request.Context(), owner, runID)
	if err != nil {
		return nil, err
	}
	var task model.TeamTask
	if err = model.DB.WithContext(c.Request.Context()).Where("id = ? AND run_id = ?", taskID, runID).First(&task).Error; err != nil {
		return nil, err
	}
	if err = service.ValidateTeamModelToken(c, task.Model); err != nil {
		return nil, err
	}
	quote, err := quoteTeamRoleTask(c, run, task, dto.TeamContextByteBudget)
	if err != nil {
		return nil, err
	}
	return s.ContinueReportCorrection(c.Request.Context(), owner, runID, taskID, clientID, token, c.GetString("team_control_body_digest"), request, quote)
}

// Uses the ordinary grant endpoint and pricing/token identity. No client can
// supply a new model, price, deadline or replacement role bundle.
func prepareTeamReportCorrection(c *gin.Context, runID, taskID, clientID, token string, request dto.TeamReportCorrectionRequest) (*dto.TeamExecutionGrant, error) {
	owner := teamRuntimeOwner(c)
	source, present := service.GetTeamCommandGatewaySource(c.Request.Context())
	if !present || source.Gateway.UserID != owner.UserID || source.Gateway.AnswerUserID != owner.AnswerUserID || source.Gateway.BodySHA256 != c.GetString("team_control_body_digest") || source.Device.AuthorizationExpiresAtMS <= time.Now().UnixMilli() {
		return nil, &dto.TeamProtocolError{Code: "team_command_gateway_required", Message: "authenticated command gateway source is required", HTTPStatus: 401}
	}
	s := teamRuntimeRunService(c.Request.Context())
	run, err := s.Read(c.Request.Context(), owner, runID)
	if err != nil {
		return nil, err
	}
	var task model.TeamTask
	if err = model.DB.WithContext(c.Request.Context()).Where("id = ? AND run_id = ?", taskID, runID).First(&task).Error; err != nil {
		return nil, err
	}
	if err = service.ValidateTeamModelToken(c, task.Model); err != nil {
		return nil, err
	}
	quote, err := quoteTeamRoleTask(c, run, task, dto.TeamContextByteBudget)
	if err != nil {
		return nil, err
	}
	return s.CorrectRoleReport(c.Request.Context(), owner, runID, taskID, clientID, token, c.GetString("team_control_body_digest"), request, quote)
}
