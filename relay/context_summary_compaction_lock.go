package relay

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
)

const contextSummaryCompactionLockKey = "context_summary_compaction_lock"

type contextSummaryCompactionLockBinding struct {
	store *model.ContextSummaryStore
	scope model.ContextSummaryScope
	owner string
}

// Native Codex compaction is a client-blocking transaction. The explicit
// compact endpoint is always protected; the inline trigger is protected only
// when the request is actually taking the GPT provider-owned route. Ordinary
// universal-summary work must not acquire this lock.
func nativeCompactionLockRequired(c *gin.Context, info *relaycommon.RelayInfo, request dto.Request) bool {
	if c == nil || info == nil || request == nil || c.GetBool(contextCompactionPrivateRound) || c.GetBool(contextCompactionNativeRound) {
		return false
	}
	if info.RelayMode == relayconstant.RelayModeResponsesCompact {
		return true
	}
	responsesRequest, ok := request.(*dto.OpenAIResponsesRequest)
	return ok && c.GetBool(ContextCompactionRequestKey) && gptNativePrimaryRoute(info, responsesRequest)
}

// AcquireNativeCompactionLock adds a short-lived, durable session fence after
// request/session identity has been authenticated and before the upstream
// provider is contacted. It never holds a DB transaction across the network
// call, so it only serializes admission, not model execution.
func AcquireNativeCompactionLock(c *gin.Context, info *relaycommon.RelayInfo, request dto.Request) *types.NewAPIError {
	if !nativeCompactionLockRequired(c, info, request) || model.DB == nil {
		return nil
	}
	sessionID := contextSummarySessionID(c)
	owner := strings.TrimSpace(c.GetString(common.RequestIdKey))
	if owner == "" {
		owner = strings.TrimSpace(info.RequestId)
	}
	if info.UserId <= 0 || sessionID == "" || owner == "" {
		// The existing client contract sends both authenticated user and session
		// identity. Preserve compatibility for older callers that do not yet
		// send a session id; the authenticated admission path remains the source
		// of truth for those requests.
		return nil
	}
	scope := model.ContextSummaryScope{OwnerUserID: info.UserId, SessionID: sessionID}
	store := model.NewContextSummaryStore(model.DB, nil)
	lock, err := store.AcquireContextSummaryCompactionLock(c.Request.Context(), scope, owner, model.ContextSummaryCompactionLockDefaultLease)
	if errors.Is(err, model.ErrContextSummaryCompactionBusy) {
		c.Header("X-AiOpenTool-Compaction-State", "running")
		c.Header("X-AiOpenTool-Compaction-Lock", "busy")
		c.Header("X-AiOpenTool-Compaction-Recovery", "preserve-history")
		c.Header("Retry-After", "1")
		return types.NewErrorWithStatusCode(
			fmt.Errorf("context compaction is still running for this session; wait for completion; original history is preserved"),
			types.ErrorCode("context_compaction_in_progress"), http.StatusServiceUnavailable, types.ErrOptionWithSkipRetry(),
		)
	}
	if err != nil {
		// A lock failure must be visible in diagnostics, but must not turn a
		// valid client-owned compaction into an unrelated business outage.
		c.Header("X-AiOpenTool-Compaction-Lock", "unavailable")
		return nil
	}
	if lock == nil {
		return nil
	}
	c.Set(contextSummaryCompactionLockKey, &contextSummaryCompactionLockBinding{store: store, scope: scope, owner: owner})
	c.Header("X-AiOpenTool-Compaction-State", "running")
	c.Header("X-AiOpenTool-Compaction-Lock", "acquired")
	return nil
}

// ReleaseNativeCompactionLock is idempotent and runs from the request defer.
// The client receives the normal final native compaction receipt before this
// state is cleared; no protocol body or upstream HTTP method is changed.
func ReleaseNativeCompactionLock(c *gin.Context) {
	if c == nil {
		return
	}
	value, exists := c.Get(contextSummaryCompactionLockKey)
	if !exists {
		return
	}
	delete(c.Keys, contextSummaryCompactionLockKey)
	binding, ok := value.(*contextSummaryCompactionLockBinding)
	if !ok || binding == nil || binding.store == nil {
		return
	}
	// The request has finished, so its cancellation must not cancel owner-fenced
	// cleanup and leave the next request blocked for the full compaction lease.
	// Detach only cleanup; provider execution retains the original cancellation.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(c.Request.Context()), 5*time.Second)
	defer cancel()
	if err := binding.store.ReleaseContextSummaryCompactionLock(ctx, binding.scope, binding.owner); err != nil && !errors.Is(err, model.ErrContextSummaryCompactionNotOwner) {
		// The request result is already determined; do not append a second
		// response. The durable lease will expire and be safely reclaimed.
		return
	}
}
