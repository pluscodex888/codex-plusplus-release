package service

import (
	"errors"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
)

var errPoolLocalReuseClosed = errors.New("pool_stage_local_reuse_closed")

const clientHistoryChildrenCompletion = "client_history_independent_children"
const clientHistoryParentClosedKey = "client_history_parent_closed"

type clientHistoryParentCompletion struct {
	info            *relaycommon.RelayInfo
	owner           *BillingSession
	requestID       string
	userID, tokenID int
	free            bool
}

// Called while owner.mu is held. A zero-charge completion must retain its
// reason so reuse cannot be confused with a newly platform-funded invocation.
func hasLocalContextSummaryCompletion(owner *PoolStageBillingSettler) bool {
	return owner.localReuseComplete && (owner.localCompletionReason == "verified_summary_reuse" || owner.localCompletionReason == "platform_funded_advanced_summary" || owner.localCompletionReason == clientHistoryChildrenCompletion)
}

// SettleClientHistoryParent runs on the original relay goroutine before outer
// dispatch, after the host has chosen independent summary children. It releases
// only the untouched parent reservation; child usage has its own owner/receipt.
// This is neither verified result reuse nor platform-funded generation.
func SettleClientHistoryParent(c *gin.Context, info *relaycommon.RelayInfo) error {
	invalid := errors.New("client_history_parent_not_unissued")
	if c == nil || c.Request == nil || info == nil || info.RequestId == "" || info.UserId <= 0 || info.TokenId <= 0 ||
		common.GetContextKeyString(c, common.RequestIdKey) != info.RequestId ||
		c.GetBool("context_summary_outer_user_dispatch_started") || c.GetBool("context_compaction_private_round") ||
		info.RetryIndex != 0 || info.HasSendResponse() {
		return invalid
	}
	if owner, pooled := info.Billing.(*PoolStageBillingSettler); pooled {
		if owner == nil {
			return invalid
		}
		return settleLocalContextSummary(c, info, clientHistoryChildrenCompletion)
	}
	owner, validOwner := info.Billing.(*BillingSession)
	if existing, exists := c.Get(clientHistoryParentClosedKey); exists {
		closed, ok := existing.(clientHistoryParentCompletion)
		if !ok || closed.info != info || closed.requestID != info.RequestId || closed.userID != info.UserId || closed.tokenID != info.TokenId ||
			closed.owner != owner || closed.free != (info.Billing == nil && info.PriceData.FreeModel) {
			return invalid
		}
		return nil
	}
	if info.Billing == nil {
		// FreeModel is the authenticated pricing result, not an inference from a
		// missing billing owner. Never hide an outstanding legacy reservation.
		if !info.PriceData.FreeModel || info.FinalPreConsumedQuota != 0 || info.SubscriptionPreConsumed != 0 {
			return invalid
		}
		c.Set(clientHistoryParentClosedKey, clientHistoryParentCompletion{info: info, requestID: info.RequestId, userID: info.UserId, tokenID: info.TokenId, free: true})
		return nil
	}
	if !validOwner || owner == nil || owner.relayInfo != info || !owner.canSettleUnissuedContextSummary() {
		return invalid
	}
	if err := SettleBilling(c, info, 0); err != nil {
		return err
	}
	c.Set(clientHistoryParentClosedKey, clientHistoryParentCompletion{info: info, owner: owner, requestID: info.RequestId, userID: info.UserId, tokenID: info.TokenId})
	return nil
}

// SettleVerifiedSummaryReuse is called only after durable summary ownership,
// source coverage and completed invocation reuse have been verified. A pool
// request that never entered outbound preparation has no reservation or
// upstream receipt to settle. Close that local owner without fabricating one.
// Ordinary billing still releases this request's existing reservation at zero.
func SettleVerifiedSummaryReuse(c *gin.Context, info *relaycommon.RelayInfo) error {
	return settleLocalContextSummary(c, info, "verified_summary_reuse")
}

func settleLocalContextSummary(c *gin.Context, info *relaycommon.RelayInfo, reason string) error {
	if reason != "verified_summary_reuse" && reason != "platform_funded_advanced_summary" && reason != clientHistoryChildrenCompletion {
		return errors.New("context_summary_local_settlement_reason_invalid")
	}
	owner, ok := info.Billing.(*PoolStageBillingSettler)
	if !ok {
		return SettleBilling(c, info, 0)
	}
	owner.mu.Lock()
	defer owner.mu.Unlock()
	// A repeated close must still belong to this exact parent and remain local.
	// Do not let a copied/changed owner inherit another request's completion.
	if reason == clientHistoryChildrenCompletion && (owner.info != info || info.RequestId == "" || owner.request.RequestID != info.RequestId ||
		owner.request.UserID != info.UserId || owner.request.TokenID != info.TokenId || owner.registered || owner.confirmed ||
		owner.request.RequestDigest != "" || len(owner.webRounds) != 0) {
		return errors.New("pool_stage_summary_reuse_not_local")
	}
	if hasLocalContextSummaryCompletion(owner) {
		if owner.localCompletionReason == reason {
			return nil
		}
		return errors.New("context_summary_local_completion_reason_conflict")
	}
	if owner.info != info || info.RequestId == "" || owner.request.RequestID != info.RequestId ||
		owner.request.UserID != info.UserId || owner.request.TokenID != info.TokenId ||
		owner.registered || owner.confirmed || owner.request.RequestDigest != "" || len(owner.webRounds) != 0 {
		return errors.New("pool_stage_summary_reuse_not_local")
	}
	owner.localReuseComplete = true
	owner.localCompletionReason = reason
	return nil
}
