package service

import (
	"crypto/rand"
	"encoding/hex"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
)

// BeginPoolCommonSummaryRound grants only a new ordinary Responses summary
// owner. It cannot inherit the parent's stage, local reuse, usage or settlement.
func BeginPoolCommonSummaryRound(parent, next *relaycommon.RelayInfo) (bool, error) {
	if !IsPoolStageRelay(parent) {
		return false, nil
	}
	if next == nil || next == parent || next.Billing != nil || next.Request == nil ||
		next.RequestId == "" || next.RequestId == parent.RequestId || strings.TrimSpace(next.RequestId) != next.RequestId || len(next.RequestId) > 128 ||
		next.UserId != parent.UserId || next.TokenId != parent.TokenId ||
		next.RelayMode != relayconstant.RelayModeResponses || next.RelayFormat != types.RelayFormatOpenAIResponses ||
		next.RequestURLPath != "/v1/responses" || !next.IsStream {
		return true, model.ErrPoolStageConflict
	}
	request, ok := next.Request.(*dto.OpenAIResponsesRequest)
	if !ok || request == nil || request.Stream == nil || !*request.Stream || request.Model == "" {
		return true, model.ErrPoolStageConflict
	}
	expectedModel := parent.OriginModelName
	if isPoolNativeCompact(parent) {
		expectedModel = strings.TrimSuffix(expectedModel, ratio_setting.CompactModelSuffix)
	}
	if next.OriginModelName != expectedModel {
		return true, model.ErrPoolStageConflict
	}
	return beginPoolContextSummaryRound(parent, next, true)
}

func beginPoolContextSummaryRound(parent, next *relaycommon.RelayInfo, commonSummary bool) (bool, error) {
	root := parent.Billing.(*PoolStageBillingSettler)
	root.mu.Lock()
	request, manifest := root.request, root.admissionManifest
	root.mu.Unlock()
	if request.RequestID != parent.RequestId || request.UserID != next.UserId || request.TokenID != next.TokenId || manifest == nil {
		return true, model.ErrPoolStageConflict
	}
	var authorization poolRequestAuthorization
	if common.DecodeJsonStrict([]byte(request.AuthorizationJSON), &authorization) != nil {
		return true, model.ErrPoolStageConflict
	}
	meta := next.Request.GetTokenCountMeta()
	if meta == nil || meta.MaxTokens < 0 || next.GetEstimatePromptTokens() < 0 {
		return true, model.ErrPoolStageConflict
	}
	authorization.IsStream, authorization.PromptTokens, authorization.MaxTokens = next.IsStream, next.GetEstimatePromptTokens(), meta.MaxTokens
	if commonSummary {
		authorization.ReasoningEffort = next.ReasoningEffort
	}
	raw, err := common.Marshal(authorization)
	if err != nil {
		return true, err
	}
	nonce := make([]byte, 24)
	if _, err = rand.Read(nonce); err != nil {
		return true, err
	}
	request.RequestID, request.RequestNonce = next.RequestId, hex.EncodeToString(nonce)
	request.RequestDigest, request.AuthorizationJSON = "", string(raw)
	request.State, request.CurrentStage, request.Version, request.UpdatedAt = "", -1, 0, 0
	request.ExpiresAt = time.Now().Add(5 * time.Minute).Unix()
	owner := &PoolStageBillingSettler{request: request, info: next, stage: -1, admissionManifest: manifest}
	next.Billing = owner
	next.PoolRoutingActive, next.PoolAssistantEnvelope = true, parent.PoolAssistantEnvelope
	next.PoolRequestedPool, next.PoolRequestedProvider, next.PoolRequestedModel = request.RequestedPool, request.RequestedProvider, request.RequestedModel
	next.PoolPlanRevision, next.PoolStageIndex = request.PlanRevision, -1
	next.PoolActualPool, next.PoolActualProvider, next.PoolActualModel = "", "", ""
	next.PoolUpstreamModel, next.PoolBillingModel = "", ""
	next.ForcePreConsume, next.SynchronousTokenBilling = true, true
	return true, nil
}
