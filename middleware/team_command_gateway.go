package middleware

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// TeamCommandGatewaySource must be attached explicitly to one of the fixed
// routes below. Optional, proof-free requests retain their original body and
// behavior; partial or invalid command proofs can never fall back to that path.
func TeamCommandGatewaySource(required bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		present := false
		for name := range c.Request.Header {
			if strings.HasPrefix(strings.ToLower(name), strings.ToLower(dto.TeamCommandGatewayHeaderPrefix)) {
				present = true
				break
			}
		}
		if !required && !present {
			c.Next()
			return
		}
		abort := func(err error) {
			var protocol *dto.TeamProtocolError
			if !errors.As(err, &protocol) {
				protocol = &dto.TeamProtocolError{Code: "team_storage_unavailable", Message: "team state is temporarily unavailable", HTTPStatus: 503, Retryable: true}
			}
			c.AbortWithStatusJSON(protocol.HTTPStatus, gin.H{"error": gin.H{"code": protocol.Code, "message": protocol.Message, "request_id": c.GetString(common.RequestIdKey), "retryable": protocol.Retryable}})
		}
		invalid := func() {
			abort(&dto.TeamProtocolError{Code: "team_command_gateway_required", Message: "authenticated command gateway source is required", HTTPStatus: 401})
		}
		if c.Request.Method != http.MethodPost || !teamCommandGatewayRoute(c.FullPath(), required) {
			invalid()
			return
		}
		bodyReader := c.Request.Body
		if bodyReader == nil {
			bodyReader = http.NoBody
		}
		bodyLimit := int64(dto.TeamCommandGatewayBodyLimit)
		if required {
			bodyLimit = 32 * 1024
		}
		if c.FullPath() == "/api/team/runs/:run_id/tasks/:task_id/budget-recovery" {
			bodyLimit = dto.TeamTaskBudgetRecoveryBodyLimit
		}
		reader := http.MaxBytesReader(c.Writer, bodyReader, bodyLimit)
		body, err := io.ReadAll(reader)
		_ = reader.Close()
		if err != nil {
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				abort(&dto.TeamProtocolError{Code: "team_command_gateway_body_too_large", Message: "command gateway request exceeds the byte budget", HTTPStatus: 413})
			} else {
				invalid()
			}
			return
		}
		owner := service.TeamOwner{UserID: c.GetInt("id"), AnswerUserID: common.GetContextKeyString(c, constant.ContextKeyAnswerUserID)}
		verifier := service.TeamCommandGatewayVerifier{DB: model.DB}
		source, err := verifier.Verify(c.Request.Context(), owner, c.Request, body)
		if err != nil {
			abort(err)
			return
		}
		c.Request = c.Request.WithContext(service.WithTeamCommandGatewaySource(c.Request.Context(), *source))
		c.Request.Body = io.NopCloser(bytes.NewReader(body))
		c.Next()
	}
}

func teamCommandGatewayRoute(route string, required bool) bool {
	if required {
		return route == "/api/team/command-runtime-registrations" || route == "/api/team/runs/:run_id/handoffs/:candidate_id/recover-ack" || route == "/api/team/runs/:run_id/handoffs/:candidate_id/recover-ack/validate" || route == "/api/team/runs/:run_id/tasks/:task_id/budget-recovery"
	}
	switch route {
	case "/api/team/runs", "/api/team/runs/:run_id/grants", "/api/team/runs/:run_id/flow-checks/:check_id/claim", "/api/team/runs/:run_id/operations/admit", "/api/team/runs/:run_id/operations/begin", "/api/team/runs/:run_id/results", "/api/team/runs/:run_id/reconcile", "/api/team/runs/:run_id/handoffs/:candidate_id/ack":
		return true
	default:
		return false
	}
}

// GetTeamCommandGatewaySource returns only the independently verified command
// context slot. A visual source, request header or body cannot populate it.
func GetTeamCommandGatewaySource(c *gin.Context) (dto.TeamCommandGatewaySource, bool) {
	return service.GetTeamCommandGatewaySource(c.Request.Context())
}
