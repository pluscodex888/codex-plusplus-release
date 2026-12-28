package controller

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

func answerUserRoutingFailure(c *gin.Context, status int, code string) {
	c.Header("Cache-Control", "no-store")
	if status == http.StatusServiceUnavailable && errors.Is(c.Request.Context().Err(), context.Canceled) {
		common.SysLog(fmt.Sprintf("user-routing.v2 result=unavailable reason=request_cancelled request_id=%s route=%s", c.GetString(common.RequestIdKey), c.FullPath()))
		c.Status(499)
		return
	}
	c.JSON(status, gin.H{"success": false, "request_id": "req_" + uuid.NewString(), "api_version": "user-routing/v2", "data": nil,
		"error": gin.H{"code": code, "message": code, "retryable": status == 503, "retry_after_seconds": nil}})
}

func answerUserRoutingUpstreamFailure(c *gin.Context, operation string, err error) {
	common.SysLog(fmt.Sprintf("user-routing.v2 result=unavailable reason=%s request_id=%s operation=%s", service.RoutingStatusFailureReason(err), c.GetString(common.RequestIdKey), operation))
	status := http.StatusServiceUnavailable
	if errors.Is(c.Request.Context().Err(), context.DeadlineExceeded) {
		status = http.StatusGatewayTimeout
	}
	answerUserRoutingFailure(c, status, "ROUTING_STATUS_UNAVAILABLE")
}

// Managed desktop operations follow the saved token pool, including legacy
// clients that cannot send a pool identifier. Lookup failures must not switch
// an account silently back to the default pool.
func managedRoutingCredentialGroup(userID int) (string, error) {
	token, err := model.GetAnswerManagedToken(userID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "default", nil
	}
	if err != nil {
		return "", err
	}
	group := strings.ToLower(strings.TrimSpace(token.Group))
	if group == "" {
		group = "default"
	}
	return group, nil
}

// AnswerUserRouting reads an existing identity mapping. A status query must not
// provision a user, token, balance or entitlement as a side effect.
func AnswerUserRouting(c *gin.Context) {
	body, err := io.ReadAll(io.LimitReader(c.Request.Body, (512<<10)+1))
	if err != nil || len(body) > 512<<10 {
		answerUserRoutingFailure(c, 400, "INVALID_REQUEST")
		return
	}
	if !verifyAnswerInternalSignature(c, body) {
		answerUserRoutingFailure(c, 401, "AUTH_REQUIRED")
		return
	}
	var call service.UserRoutingCall
	if err = common.DecodeJsonStrict(body, &call); err != nil {
		answerUserRoutingFailure(c, 400, "INVALID_REQUEST")
		return
	}
	if strings.TrimSpace(call.ExternalUserID) == "" || len(call.ExternalUserID) > 128 {
		answerUserRoutingFailure(c, 401, "AUTH_REQUIRED")
		return
	}
	if _, err = call.ProxyPath(); err != nil {
		status := 400
		if err.Error() == "ADMIN_REQUIRED" {
			status = 403
		}
		answerUserRoutingFailure(c, status, err.Error())
		return
	}
	var user model.User
	err = model.DB.WithContext(c.Request.Context()).Select("id", "status").Where("identity_provider = ? AND external_user_id = ?", "answer", call.ExternalUserID).First(&user).Error
	if errors.Is(err, gorm.ErrRecordNotFound) || err == nil && user.Status != common.UserStatusEnabled {
		answerUserRoutingFailure(c, 403, "ROUTING_ACCOUNT_NOT_AVAILABLE")
		return
	}
	if err != nil {
		answerUserRoutingFailure(c, 503, "ROUTING_STATUS_UNAVAILABLE")
		return
	}
	view, err := model.CurrentUserRoutingView(user.Id)
	if err != nil {
		answerUserRoutingFailure(c, 503, "ROUTING_STATUS_UNAVAILABLE")
		return
	}
	call.CredentialGroup, err = managedRoutingCredentialGroup(user.Id)
	if err != nil {
		answerUserRoutingFailure(c, http.StatusServiceUnavailable, "ROUTING_STATUS_UNAVAILABLE")
		return
	}
	status, response, err := service.FetchUserRoutingV2(c.Request.Context(), view, call)
	if err != nil {
		answerUserRoutingUpstreamFailure(c, call.Operation, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(status, response)
}
