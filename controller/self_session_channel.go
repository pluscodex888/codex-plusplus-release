package controller

import (
	"io"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// SelfSessionChannel fixes operation and source at route registration. Identity
// and grade come from UserAuth and the current server-side grade snapshot.
func SelfSessionChannel(operation string) gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.GetInt("id") <= 0 {
			answerUserRoutingFailure(c, http.StatusUnauthorized, "AUTH_REQUIRED")
			return
		}
		if len(c.Request.URL.Query()) != 0 {
			answerUserRoutingFailure(c, http.StatusBadRequest, "INVALID_ROUTING_QUERY")
			return
		}
		call := service.UserRoutingCall{Operation: operation, Method: c.Request.Method, SessionID: c.Param("session_id"), SourceID: "managed-relay", IdempotencyKey: c.GetHeader("Idempotency-Key")}
		if call.Method != http.MethodGet {
			origin := c.GetHeader("Origin")
			if origin != "" && origin != common.GetEnvOrDefaultString("PANEL_TRUSTED_ORIGIN", "") {
				answerUserRoutingFailure(c, http.StatusForbidden, "INVALID_ROUTING_ORIGIN")
				return
			}
			if !strings.HasPrefix(strings.ToLower(c.GetHeader("Content-Type")), "application/json") {
				answerUserRoutingFailure(c, http.StatusUnsupportedMediaType, "INVALID_REQUEST")
				return
			}
			body, err := io.ReadAll(io.LimitReader(c.Request.Body, (32<<10)+1))
			if err != nil || len(body) > 32<<10 {
				answerUserRoutingFailure(c, http.StatusRequestEntityTooLarge, "REQUEST_TOO_LARGE")
				return
			}
			call.Payload = body
			if operation == "register" {
				var identity struct {
					SessionID string `json:"session_id"`
				}
				if common.Unmarshal(body, &identity) != nil || identity.SessionID != call.SessionID {
					answerUserRoutingFailure(c, http.StatusBadRequest, "SESSION_ID_MISMATCH")
					return
				}
			}
		}
		if _, err := call.ProxyPath(); err != nil {
			answerUserRoutingFailure(c, http.StatusBadRequest, "INVALID_ROUTING_OPERATION")
			return
		}
		view, err := model.CurrentUserRoutingView(c.GetInt("id"))
		if err != nil {
			answerUserRoutingFailure(c, http.StatusServiceUnavailable, "ROUTING_STATUS_UNAVAILABLE")
			return
		}
		call.CredentialGroup, err = managedRoutingCredentialGroup(view.UserID)
		if err != nil {
			answerUserRoutingFailure(c, http.StatusServiceUnavailable, "ROUTING_STATUS_UNAVAILABLE")
			return
		}
		status, result, err := service.FetchUserRoutingV2(c.Request.Context(), view, call)
		if err != nil {
			answerUserRoutingUpstreamFailure(c, call.Operation, err)
			return
		}
		c.Header("Cache-Control", "no-store")
		c.JSON(status, result)
	}
}
