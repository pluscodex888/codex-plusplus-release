package service

import (
	"errors"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/poolwire"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
)

type ContextSummaryProducerIdentity = model.ContextSummaryProducerIdentity

var ErrContextSummaryProducerUnconfirmed = errors.New("context_summary_producer_unconfirmed")

// ContextSummaryProducerIdentityForRelay reads already verified, durable pool
// receipts after a completed summary. It never authorizes a stage, settles a
// charge, or calls a provider. A direct New API route is explicitly not proof
// of the physical provider behind that route.
func ContextSummaryProducerIdentityForRelay(info *relaycommon.RelayInfo) (ContextSummaryProducerIdentity, error) {
	if info == nil {
		return ContextSummaryProducerIdentity{}, ErrContextSummaryProducerUnconfirmed
	}
	owner, pooled := info.Billing.(*PoolStageBillingSettler)
	if !pooled {
		if info.PoolRoutingActive {
			return ContextSummaryProducerIdentity{Kind: "pool_receipt_pending", RequestID: info.RequestId, StageIndex: -1}, ErrContextSummaryProducerUnconfirmed
		}
		return ContextSummaryProducerIdentity{Kind: "newapi_route", StageIndex: -1}, nil
	}
	pending := ContextSummaryProducerIdentity{Kind: "pool_receipt_pending", RequestID: info.RequestId, StageIndex: -1}
	owner.mu.Lock()
	expected, registered, confirmed := owner.request, owner.registered, owner.confirmed
	owner.mu.Unlock()
	if !registered || !confirmed || expected.RequestID == "" || expected.RequestID != info.RequestId || expected.UserID != info.UserId || expected.TokenID != info.TokenId {
		return pending, ErrContextSummaryProducerUnconfirmed
	}
	// The last server-owned web continuation produced the final answer. Keep
	// the public root request unchanged, but bind provenance to that round's
	// independently verified receipt, never to the earlier tool-call response.
	if rounds := poolServerWebRounds(owner); len(rounds) > 0 {
		if CompletePoolStageRelay(info) != nil {
			return pending, ErrContextSummaryProducerUnconfirmed
		}
		last := rounds[len(rounds)-1]
		last.mu.Lock()
		id := last.request.RequestID
		last.mu.Unlock()
		child := *info
		child.Billing, child.RequestId = last, id
		return ContextSummaryProducerIdentityForRelay(&child)
	}
	request, err := model.GetPoolStageRequest(expected.RequestID)
	if err != nil {
		return pending, ErrContextSummaryProducerUnconfirmed
	}
	if request.UserID != expected.UserID || request.TokenID != expected.TokenID || request.RequestDigest != expected.RequestDigest || request.OriginalDigest != expected.OriginalDigest || request.PlanRevision != expected.PlanRevision || request.RequestNonce != expected.RequestNonce {
		return pending, ErrContextSummaryProducerUnconfirmed
	}
	pending.StageIndex = request.CurrentStage
	if request.State != "settled" || request.CurrentStage < 0 {
		return pending, ErrContextSummaryProducerUnconfirmed
	}
	// The stage saved when headers arrived can precede a negotiated late-stream
	// fallback. Read the final stage pointer, never owner.stage or PoolActual*.
	stage, err := model.GetPoolBillingStage(request.RequestID, request.CurrentStage)
	if err != nil || stage.State != "settled" || stage.ReceiptJSON == "" || stage.ReceiptDigest == "" || model.PoolStageDigest([]byte(stage.ReceiptJSON)) != stage.ReceiptDigest {
		return pending, ErrContextSummaryProducerUnconfirmed
	}
	var receipt poolwire.Claims
	if common.DecodeJsonStrict([]byte(stage.ReceiptJSON), &receipt) != nil || receipt.Version != 1 || receipt.Kind != "receipt" || receipt.Outcome != "success" ||
		receipt.RequestID != request.RequestID || receipt.RequestDigest != request.RequestDigest || receipt.PlanRevision != request.PlanRevision || receipt.StageIndex != request.CurrentStage ||
		string(receipt.RequestedPool) != request.RequestedPool || receipt.RequestedProvider != request.RequestedProvider || receipt.RequestedModel != request.RequestedModel || receipt.AllowCrossPool != request.AllowCrossPool ||
		receipt.BillingReference != stage.BillingReference || receipt.BillingReference != model.PoolStageBillingReference(request.RequestID, request.PlanRevision, stage.StageIndex) ||
		receipt.Nonce == "" || receipt.Nonce != stage.Nonce || receipt.ProviderID == "" || receipt.ProviderID != stage.ProviderID || receipt.ActualModel == "" || receipt.ActualModel != stage.ActualModel ||
		receipt.UpstreamModel == "" || receipt.UpstreamModel != stage.UpstreamModel || receipt.BillingModel != stage.BillingModel || receipt.PriceRevision != stage.PriceRevision ||
		string(receipt.ActualPool) != stage.ActualPool || receipt.UsageDigest != stage.UsageDigest || receipt.OutputCommitted != stage.OutputCommitted {
		return pending, ErrContextSummaryProducerUnconfirmed
	}
	return ContextSummaryProducerIdentity{Kind: "signed_pool_receipt", RequestID: request.RequestID, ProviderID: stage.ProviderID, ActualModel: stage.ActualModel, UpstreamModel: stage.UpstreamModel, ReceiptDigest: stage.ReceiptDigest, StageIndex: stage.StageIndex}, nil
}
