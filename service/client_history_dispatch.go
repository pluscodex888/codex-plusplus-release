package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"sync"

	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
)

const clientHistoryDispatchKey = "client_history_v5_dispatch_guard"
const clientHistoryPrivateRoundKey = "context_compaction_private_round"

var ErrClientHistoryDispatch = errors.New("client_history_dispatch_rejected")

// Only an internal private round may install this guard. A restart never
// grants a resend; mark must consume the durable invocation's one-time fence.
type clientHistoryDispatchGuard struct {
	mu          sync.Mutex
	requestID   string
	maxBytes    int64
	mark        func(context.Context, string) error
	used        bool
	markStarted bool
}

func InstallClientHistoryDispatchGuard(c *gin.Context, requestID string, maxBytes int64, mark func(context.Context, string) error) error {
	if c == nil || c.Request == nil || !c.GetBool(clientHistoryPrivateRoundKey) || requestID == "" || len(requestID) > 128 || maxBytes <= 0 || maxBytes > 64<<20 || mark == nil || HasClientHistoryDispatchGuard(c) {
		return ErrClientHistoryDispatch
	}
	c.Set(clientHistoryDispatchKey, &clientHistoryDispatchGuard{requestID: requestID, maxBytes: maxBytes, mark: mark})
	return nil
}

// Presence includes malformed state: invalid guards must not enable redirects,
// ordinary fallback or unstarted-pool retries by masquerading as no guard.
func HasClientHistoryDispatchGuard(c *gin.Context) bool {
	if c == nil {
		return false
	}
	_, exists := c.Get(clientHistoryDispatchKey)
	return exists
}

// Gin.Copy copies its key map but shares pointer values. Clear only the child
// key before preparing an unrelated round; never reset the shared parent gate.
func ClearClientHistoryDispatchGuard(c *gin.Context) {
	if c != nil {
		delete(c.Keys, clientHistoryDispatchKey)
	}
}

// MarkStarted means the durable CAS was entered, possibly returning an uncertain
// commit error. It does NOT claim HTTP dispatch or success and must not be used
// as a zero-usage/refund proof. The normal real-attempt tracker remains separate.
func ClientHistoryDispatchMarkStarted(c *gin.Context) bool {
	if c == nil {
		return false
	}
	value, _ := c.Get(clientHistoryDispatchKey)
	guard, _ := value.(*clientHistoryDispatchGuard)
	if guard == nil {
		return false
	}
	guard.mu.Lock()
	defer guard.mu.Unlock()
	return guard.markStarted
}

func clientHistoryDispatchCanceled(c *gin.Context, req *http.Request) error {
	if err := c.Request.Context().Err(); err != nil {
		return err
	}
	return req.Context().Err()
}

// GuardClientHistoryDispatch runs immediately before the final HTTP send, after
// pool signing and all body transforms. The SHA covers the WHOLE NewAPI->target
// body, including multipart envelopes; it does not assert CPA->model bytes are
// identical. Ordinary requests incur no read, buffering or replay-policy change.
func GuardClientHistoryDispatch(c *gin.Context, info *relaycommon.RelayInfo, req *http.Request) error {
	if !HasClientHistoryDispatchGuard(c) {
		return nil
	}
	value, _ := c.Get(clientHistoryDispatchKey)
	guard, ok := value.(*clientHistoryDispatchGuard)
	if !ok || guard == nil || info == nil || c.Request == nil || req == nil || req.Body == nil || req.Method != http.MethodPost ||
		!c.GetBool(clientHistoryPrivateRoundKey) || info.RequestId != guard.requestID {
		return ErrClientHistoryDispatch
	}
	guard.mu.Lock()
	defer guard.mu.Unlock()
	if guard.used || guard.mark == nil || guard.maxBytes <= 0 || guard.maxBytes > 64<<20 {
		return ErrClientHistoryDispatch
	}
	guard.used = true
	if err := clientHistoryDispatchCanceled(c, req); err != nil {
		return err
	}
	original := req.Body
	wire, readErr := io.ReadAll(io.LimitReader(original, guard.maxBytes+1))
	closeErr := original.Close()
	if readErr != nil {
		return readErr
	}
	if closeErr != nil {
		return closeErr
	}
	if err := clientHistoryDispatchCanceled(c, req); err != nil {
		return err
	}
	if len(wire) == 0 || int64(len(wire)) > guard.maxBytes || req.ContentLength > 0 && req.ContentLength != int64(len(wire)) {
		return ErrClientHistoryDispatch
	}
	sum := sha256.Sum256(wire)
	digest := hex.EncodeToString(sum[:])
	if err := matchClientHistoryPoolDispatch(c, info, req, digest); err != nil {
		return err
	}
	if err := clientHistoryDispatchCanceled(c, req); err != nil {
		return err
	}
	guard.markStarted = true
	if err := guard.mark(req.Context(), digest); err != nil {
		return err
	}
	if err := clientHistoryDispatchCanceled(c, req); err != nil {
		return err
	}
	req.Body = io.NopCloser(bytes.NewReader(wire))
	req.ContentLength = int64(len(wire))
	// POST with a nonempty body and no GetBody cannot be transparently replayed
	// by net/http after a reused-connection failure. Redirects are also disabled
	// by the caller, and this request may not enter pool/raw-envelope retries.
	req.GetBody = nil
	return nil
}

func matchClientHistoryPoolDispatch(c *gin.Context, info *relaycommon.RelayInfo, req *http.Request, digest string) error {
	owner, pool := info.Billing.(*PoolStageBillingSettler)
	if !pool {
		if info.PoolRoutingActive {
			return ErrClientHistoryDispatch
		}
		return nil
	}
	if owner == nil || model.DB == nil {
		return ErrClientHistoryDispatch
	}
	owner.mu.Lock()
	registered, expected := owner.registered, owner.request
	owner.mu.Unlock()
	if !registered || expected.RequestID != info.RequestId || expected.UserID != info.UserId || expected.TokenID != info.TokenId || expected.RequestDigest != digest {
		return ErrClientHistoryDispatch
	}
	var durable model.PoolStageRequest
	if err := model.DB.WithContext(req.Context()).Where("request_id = ? AND user_id = ? AND token_id = ?", expected.RequestID, expected.UserID, expected.TokenID).Take(&durable).Error; err != nil {
		return err
	}
	if durable.RequestDigest != digest || durable.OriginalDigest != expected.OriginalDigest || durable.RequestNonce != expected.RequestNonce || durable.PlanRevision != expected.PlanRevision || durable.State != "active" {
		return ErrClientHistoryDispatch
	}
	return clientHistoryDispatchCanceled(c, req)
}
