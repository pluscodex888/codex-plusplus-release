package controller

import (
	"context"
	"errors"
	"io"
	"net/http"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// The resolver is lazy: ordinary roles do not read runtime configuration or
// require command provenance. Command capabilities resolve only their frozen
// registration using the current authenticated request context.
func teamRuntimeRunService(ctx context.Context) service.TeamRunService {
	if _, ok := service.GetTeamCommandGatewaySource(ctx); !ok {
		return service.TeamRunService{DB: model.DB}
	}
	registry := service.TeamCommandRuntimeRegistry{DB: model.DB}
	return service.NewTeamRunServiceWithCommandTestRuntime(model.DB, registry.Resolve)
}

// Registration precedes context adoption and therefore does not depend on a
// future project UUID, run, task or capabilities digest. It records identity;
// the existing grant/admit/begin path still owns execution permission.
func RegisterTeamCommandRuntime(c *gin.Context) {
	source, ok := service.GetTeamCommandGatewaySource(c.Request.Context())
	if !ok {
		teamRuntimeError(c, &dto.TeamProtocolError{Code: "team_command_gateway_required", Message: "authenticated command gateway source is required", HTTPStatus: http.StatusUnauthorized})
		return
	}
	bodyReader := c.Request.Body
	if bodyReader == nil {
		bodyReader = http.NoBody
	}
	reader := http.MaxBytesReader(c.Writer, bodyReader, 32*1024)
	defer reader.Close()
	body, err := io.ReadAll(reader)
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			teamRuntimeError(c, &dto.TeamProtocolError{Code: "team_command_gateway_body_too_large", Message: "command gateway request exceeds the byte budget", HTTPStatus: http.StatusRequestEntityTooLarge})
		} else {
			teamRuntimeError(c, &dto.TeamProtocolError{Code: "team_command_runtime_invalid", Message: "invalid command runtime registration", HTTPStatus: http.StatusBadRequest})
		}
		return
	}
	request, err := service.ParseTeamCommandRuntimeRegistrationRequest(body)
	if err != nil {
		teamRuntimeError(c, err)
		return
	}
	result, err := (service.TeamCommandRuntimeRegistry{DB: model.DB}).Register(c.Request.Context(), teamRuntimeOwner(c), source, *request)
	if err != nil {
		teamRuntimeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": result})
}
