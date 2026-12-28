package controller

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

func admitUserSessionCreation(c *gin.Context, format types.RelayFormat) *types.NewAPIError {
	switch format {
	case types.RelayFormatOpenAI, types.RelayFormatOpenAIResponses, types.RelayFormatClaude, types.RelayFormatGemini:
	default:
		// Compression, images, embeddings and other operations do not create
		// conversations. Their ordinary continuation retains the same ID.
		return nil
	}
	userID := common.GetContextKeyInt(c, constant.ContextKeyUserId)
	sessionID := smartSchedulingSessionID(c)
	if role := service.TeamRoleRelayFromContext(c.Request.Context()); role != nil && role.Authorization != nil {
		// A native worker thread is an implementation detail of the already
		// authorized parent conversation, not another user-created conversation.
		// Only the grant-verified context may choose this identity; client headers
		// and metadata cannot opt out of ordinary session admission.
		a := role.Authorization
		if a.Owner.UserID != userID || a.Run.UserID != userID || a.Run.ID != a.Metadata.RunID || a.Run.SessionID == "" {
			return types.NewErrorWithStatusCode(errors.New("团队会话授权不匹配"), types.ErrorCode("team_session_authorization_changed"), http.StatusForbidden, types.ErrOptionWithSkipRetry())
		}
		sessionID = normalizedSmartSchedulingSessionID(a.Run.SessionID)
		if sessionID == "" {
			return types.NewErrorWithStatusCode(errors.New("团队会话标识不可用"), types.ErrorCode("team_session_authorization_changed"), http.StatusForbidden, types.ErrOptionWithSkipRetry())
		}
	}
	if userID <= 0 || sessionID == "" {
		// Stateless API calls have no conversation-creation event. Never turn
		// a per-request ID into a new session, including on tool continuations.
		return nil
	}
	level, limit := "A", 4
	if !common.GetContextKeyBool(c, constant.ContextKeyUserLevelExpired) {
		switch common.GetContextKeyString(c, constant.ContextKeyUserLevel) {
		case "C":
			level, limit = "C", 8
		case "D":
			level, limit = "D", 10
		}
	}
	decision, err := model.AdmitSessionCreation(c.Request.Context(), model.DB, userID, sessionID, limit, time.Now())
	if err != nil {
		return types.NewErrorWithStatusCode(errors.New("会话新建限额暂时无法查询，请稍后重试"), types.ErrorCode("session_creation_admission_unavailable"), http.StatusServiceUnavailable, types.ErrOptionWithSkipRetry())
	}
	if decision.Allowed {
		return nil
	}
	c.Header("Retry-After", strconv.FormatInt(decision.RetryAfterSeconds, 10))
	message := fmt.Sprintf("用户等级 %s 超过每 30 分钟最多新建 %d 个会话的上限；新建会话限制 3 小时，还需等待 %d 秒。已有会话不受此限制。", level, limit, decision.RetryAfterSeconds)
	return types.NewErrorWithStatusCode(errors.New(message), types.ErrorCode("user_new_session_rate_limit"), http.StatusTooManyRequests, types.ErrOptionWithSkipRetry())
}
