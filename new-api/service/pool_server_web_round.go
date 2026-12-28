package service

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
)

// BeginPoolServerWebRound gives a server-owned continuation its own immutable
// wire digest and billing transaction. The caller's root identity and frozen
// authorization remain intact; normal signed proposals still recheck quota,
// token permissions and the user's scheduling preference before sending.
func BeginPoolServerWebRound(parent, next *relaycommon.RelayInfo, round int) error {
	if !IsPoolStageRelay(parent) {
		return nil
	}
	root := parent.Billing.(*PoolStageBillingSettler)
	if next == nil || next == parent || next.Billing != root || round < 0 || round >= 10 {
		return model.ErrPoolStageConflict
	}
	root.mu.Lock()
	if hasLocalContextSummaryCompletion(root) {
		root.mu.Unlock()
		return errPoolLocalReuseClosed
	}
	request := root.request
	admissionManifest := root.admissionManifest
	children := append([]*PoolStageBillingSettler(nil), root.webRounds...)
	root.mu.Unlock()
	if request.RequestID != parent.RequestId || request.UserID != next.UserId || request.TokenID != next.TokenId ||
		parent.UserId != next.UserId || parent.TokenId != next.TokenId {
		return model.ErrPoolStageConflict
	}
	if round == 0 {
		if len(children) != 0 {
			return model.ErrPoolStageConflict
		}
		return nil
	}
	if round != len(children)+1 {
		return model.ErrPoolStageConflict
	}
	// A continuation is new work, never a retry of an unconfirmed earlier turn.
	if err := CompletePoolStageRelay(parent); err != nil {
		return err
	}
	var authorization poolRequestAuthorization
	if common.DecodeJsonStrict([]byte(request.AuthorizationJSON), &authorization) != nil || next.Request == nil {
		return errors.New("pool_server_web_authorization_invalid")
	}
	meta := next.Request.GetTokenCountMeta()
	if meta == nil || meta.MaxTokens < 0 || next.GetEstimatePromptTokens() < 0 {
		return errors.New("pool_server_web_authorization_invalid")
	}
	authorization.IsStream = next.IsStream
	authorization.PromptTokens = next.GetEstimatePromptTokens()
	authorization.MaxTokens = meta.MaxTokens
	raw, err := common.Marshal(authorization)
	if err != nil {
		return err
	}
	nonce := make([]byte, 24)
	if _, err = rand.Read(nonce); err != nil {
		return err
	}
	request.RequestID = common.NewRequestId()
	request.RequestNonce = hex.EncodeToString(nonce)
	request.RequestDigest = ""
	request.AuthorizationJSON = string(raw)
	request.State, request.CurrentStage, request.Version, request.UpdatedAt = "", -1, 0, 0
	request.ExpiresAt = time.Now().Add(5 * time.Minute).Unix()
	owner := &PoolStageBillingSettler{request: request, info: next, stage: -1, admissionManifest: admissionManifest}
	root.mu.Lock()
	defer root.mu.Unlock()
	if hasLocalContextSummaryCompletion(root) {
		return errPoolLocalReuseClosed
	}
	if len(root.webRounds) != len(children) {
		return model.ErrPoolStageConflict
	}
	root.webRounds = append(root.webRounds, owner)
	next.RequestId, next.Billing = request.RequestID, owner
	next.PoolStageIndex = -1
	next.PoolActualPool, next.PoolActualProvider, next.PoolActualModel = "", "", ""
	next.PoolUpstreamModel, next.PoolBillingModel = "", ""
	next.BillingReference, next.BillingSource = "", ""
	next.FinalPreConsumedQuota, next.SubscriptionId = 0, 0
	return nil
}

func poolServerWebRounds(owner *PoolStageBillingSettler) []*PoolStageBillingSettler {
	owner.mu.Lock()
	defer owner.mu.Unlock()
	return append([]*PoolStageBillingSettler(nil), owner.webRounds...)
}
