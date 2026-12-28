package controller

import (
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// TokenUserRoutingQuery is a read-only relay-key boundary. It reads New API's
// local identity projection and never synchronously calls Answer to refresh it.
func TokenUserRoutingQuery(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	parts := strings.Fields(c.GetHeader("Authorization"))
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		answerUserRoutingFailure(c, 401, "AUTH_REQUIRED")
		return
	}
	token, err := model.GetTokenByKey(strings.TrimPrefix(parts[1], "sk-"), false)
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		answerUserRoutingFailure(c, 503, "ROUTING_STATUS_UNAVAILABLE")
		return
	}
	if err != nil || token == nil || (token.Status != common.TokenStatusEnabled && token.Status != common.TokenStatusExhausted) ||
		(token.ExpiredTime != -1 && token.ExpiredTime < common.GetTimestamp()) {
		answerUserRoutingFailure(c, 401, "AUTH_REQUIRED")
		return
	}
	if ips := token.GetIpLimits(); len(ips) > 0 {
		ip := net.ParseIP(c.ClientIP())
		if ip == nil || !common.IsIpInCIDRList(ip, ips) {
			answerUserRoutingFailure(c, 403, "TOKEN_IP_NOT_ALLOWED")
			return
		}
	}
	user, err := model.GetUserCache(token.UserId)
	if err != nil || user == nil {
		answerUserRoutingFailure(c, 503, "ROUTING_STATUS_UNAVAILABLE")
		return
	}
	if user.Status != common.UserStatusEnabled || (model.AnswerIdentityRequiresLinkedUsers() && user.AnswerUserID == "") {
		answerUserRoutingFailure(c, 403, "ROUTING_ACCOUNT_NOT_AVAILABLE")
		return
	}
	var input struct {
		Operation string            `json:"operation"`
		SessionID string            `json:"session_id"`
		Query     map[string]string `json:"query"`
		Payload   json.RawMessage   `json:"payload"`
	}
	body, err := io.ReadAll(io.LimitReader(c.Request.Body, (512<<10)+1))
	if err != nil || len(body) > 512<<10 || len(c.Request.URL.Query()) != 0 || common.DecodeJsonStrict(body, &input) != nil {
		answerUserRoutingFailure(c, 400, "INVALID_REQUEST")
		return
	}
	method := http.MethodGet
	switch input.Operation {
	case "capabilities", "me/level", "channels", "options", "status", "events":
	case "restore":
		method = http.MethodPost
	default:
		answerUserRoutingFailure(c, 403, "READ_ONLY_OPERATION_REQUIRED")
		return
	}
	call := service.UserRoutingCall{Operation: input.Operation, Method: method, SessionID: input.SessionID,
		SourceID: "managed-relay", Query: input.Query, Payload: input.Payload, CredentialGroup: token.Group}
	if strings.TrimSpace(call.CredentialGroup) == "" {
		call.CredentialGroup = user.Group
	}
	if _, err := call.ProxyPath(); err != nil {
		answerUserRoutingFailure(c, 400, "INVALID_ROUTING_OPERATION")
		return
	}
	view, err := model.CurrentUserRoutingView(token.UserId)
	if err != nil {
		answerUserRoutingFailure(c, 503, "ROUTING_STATUS_UNAVAILABLE")
		return
	}
	status, result, err := service.FetchUserRoutingV2(c.Request.Context(), view, call)
	if err != nil {
		answerUserRoutingUpstreamFailure(c, call.Operation, err)
		return
	}
	c.JSON(status, result)
}
