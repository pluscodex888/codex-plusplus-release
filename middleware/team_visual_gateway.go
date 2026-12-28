package middleware

import (
	"bytes"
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

const teamVisualGatewaySourceContextKey = "private.team.visual.gateway.source.v1"
const teamVisualGatewayDeviceContextKey = "private.team.visual.gateway.source.v2"

// TeamVisualGatewaySource is opt-in for a statically registered new visual
// write route. Do not install it on old requests or treat its result as approval.
// registeredRoute must be a trusted server constant, never client input.
func TeamVisualGatewaySource(registeredRoute string) gin.HandlerFunc {
	return teamVisualGatewaySourceGate(registeredRoute, false)
}

// TeamVisualGatewayDeviceSource requires v2 current-device provenance only.
// It does not install any display, human confirmation or execution authority.
func TeamVisualGatewayDeviceSource(registeredRoute string) gin.HandlerFunc {
	return teamVisualGatewaySourceGate(registeredRoute, true)
}

func teamVisualGatewaySourceGate(registeredRoute string, deviceRequired bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		abort := func(err error) {
			var protocol *dto.TeamProtocolError
			if !errors.As(err, &protocol) {
				protocol = &dto.TeamProtocolError{Code: "team_storage_unavailable", Message: "team state is temporarily unavailable", HTTPStatus: 503, Retryable: true}
			}
			c.AbortWithStatusJSON(protocol.HTTPStatus, gin.H{"error": gin.H{"code": protocol.Code, "message": protocol.Message, "request_id": c.GetString(common.RequestIdKey), "retryable": protocol.Retryable}})
		}
		if registeredRoute == "" || c.FullPath() != registeredRoute || c.Request.Method != http.MethodPost {
			abort(&dto.TeamProtocolError{Code: "team_visual_gateway_required", Message: "authenticated visual gateway source is required", HTTPStatus: 401})
			return
		}
		if c.Request.Body == nil {
			c.Request.Body = http.NoBody
		}
		reader := http.MaxBytesReader(c.Writer, c.Request.Body, dto.TeamVisualGatewayBodyLimit)
		body, err := io.ReadAll(reader)
		_ = reader.Close()
		if err != nil {
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				abort(&dto.TeamProtocolError{Code: "team_visual_gateway_body_too_large", Message: "visual gateway request exceeds the byte budget", HTTPStatus: 413})
			} else {
				abort(&dto.TeamProtocolError{Code: "team_visual_gateway_required", Message: "authenticated visual gateway source is required", HTTPStatus: 401})
			}
			return
		}
		owner := service.TeamOwner{UserID: c.GetInt("id"), AnswerUserID: common.GetContextKeyString(c, constant.ContextKeyAnswerUserID)}
		verifier := service.TeamVisualGatewayVerifier{DB: model.DB}
		if deviceRequired {
			source, verifyErr := verifier.VerifyDevice(c.Request.Context(), owner, c.Request, body)
			if verifyErr != nil {
				abort(verifyErr)
				return
			}
			c.Set(teamVisualGatewayDeviceContextKey, *source)
		} else {
			source, verifyErr := verifier.Verify(c.Request.Context(), owner, c.Request, body)
			if verifyErr != nil {
				abort(verifyErr)
				return
			}
			c.Set(teamVisualGatewaySourceContextKey, *source)
		}
		c.Request.Body = io.NopCloser(bytes.NewReader(body))
		c.Next()
	}
}

// GetTeamVisualGatewayDeviceSource returns a copy of the verified v2 facts.
// A v1 gate cannot populate this slot, even if the body claims a device/approval.
func GetTeamVisualGatewayDeviceSource(c *gin.Context) (dto.TeamVisualGatewayDeviceSource, bool) {
	value, exists := c.Get(teamVisualGatewayDeviceContextKey)
	if !exists {
		return dto.TeamVisualGatewayDeviceSource{}, false
	}
	source, ok := value.(dto.TeamVisualGatewayDeviceSource)
	return source, ok
}

// GetTeamVisualGatewaySource returns a copy of a server-only context fact. No
// decoder, request body or forwarded client header can populate this slot.
func GetTeamVisualGatewaySource(c *gin.Context) (dto.TeamVisualGatewaySource, bool) {
	value, exists := c.Get(teamVisualGatewaySourceContextKey)
	if !exists {
		return dto.TeamVisualGatewaySource{}, false
	}
	source, ok := value.(dto.TeamVisualGatewaySource)
	return source, ok
}
