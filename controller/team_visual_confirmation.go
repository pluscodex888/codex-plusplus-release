package controller

import (
	"errors"
	"io"
	"net/http"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// The source can only come from the dedicated v2 middleware's private typed
// context. Preserve the exact request bytes for both source and replay checks.
func readTeamVisualConfirmationRequest(c *gin.Context) (dto.TeamVisualGatewayDeviceSource, []byte, bool) {
	source, ok := middleware.GetTeamVisualGatewayDeviceSource(c)
	if !ok {
		teamRuntimeError(c, &dto.TeamProtocolError{Code: "team_visual_gateway_required", Message: "authenticated visual gateway source is required", HTTPStatus: http.StatusUnauthorized})
		return dto.TeamVisualGatewayDeviceSource{}, nil, false
	}
	if c.Request.Body == nil {
		c.Request.Body = http.NoBody
	}
	reader := http.MaxBytesReader(c.Writer, c.Request.Body, dto.TeamVisualGatewayBodyLimit)
	defer reader.Close()
	raw, err := io.ReadAll(reader)
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			teamRuntimeError(c, &dto.TeamProtocolError{Code: "team_visual_gateway_body_too_large", Message: "visual gateway request exceeds the byte budget", HTTPStatus: http.StatusRequestEntityTooLarge})
		} else {
			teamRuntimeError(c, &dto.TeamProtocolError{Code: "team_visual_display_invalid", Message: "could not read visual display input", HTTPStatus: http.StatusBadRequest})
		}
		return dto.TeamVisualGatewayDeviceSource{}, nil, false
	}
	return source, raw, true
}

func CreateTeamVisualDisplayChallenge(c *gin.Context) {
	source, raw, ok := readTeamVisualConfirmationRequest(c)
	if !ok {
		return
	}
	result, err := (service.TeamVisualConfirmationService{DB: model.DB}).CreateDisplayChallenge(c.Request.Context(), teamRuntimeOwner(c), source, c.Param("run_id"), c.Param("candidate_id"), raw)
	if err != nil {
		teamRuntimeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": result})
}

func RecordTeamVisualDisplayReceipt(c *gin.Context) {
	source, raw, ok := readTeamVisualConfirmationRequest(c)
	if !ok {
		return
	}
	result, err := (service.TeamVisualConfirmationService{DB: model.DB}).RecordDisplayReceipt(c.Request.Context(), teamRuntimeOwner(c), source, c.Param("challenge_id"), raw)
	if err != nil {
		teamRuntimeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": result})
}
