package service

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/poolwire"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
)

type poolStagePrice struct {
	DedicatedImage       bool               `json:"dedicated_image,omitempty"`
	MemberFree           bool               `json:"member_free,omitempty"`
	NominalReservedQuota int                `json:"nominal_reserved_quota,omitempty"`
	BillingGroup         string             `json:"billing_group,omitempty"`
	Mode                 string             `json:"mode"`
	QuotaPerUnit         float64            `json:"quota_per_unit"`
	PriceData            types.PriceData    `json:"price_data"`
	Raw                  PoolPriceRaw       `json:"raw"`
	ToolPrices           map[string]float64 `json:"tool_prices,omitempty"`
}

var ErrPoolStageReceiptUsagePending = errors.New("pool_stage_receipt_usage_pending")

// PoolStageBillingSettler never captures an ordinary BillingSession. Every pool
// reserve/settle/refund is handled by the durable transaction ledger instead.
type PoolStageBillingSettler struct {
	mu                    sync.Mutex
	request               model.PoolStageRequest
	info                  *relaycommon.RelayInfo
	stage                 int
	registered            bool
	confirmed             bool
	webRounds             []*PoolStageBillingSettler
	localReuseComplete    bool
	localCompletionReason string
	admissionManifest     *poolManifestSnapshot
}

func (owner *PoolStageBillingSettler) Settle(actualQuota int) error {
	owner.mu.Lock()
	requestID, stage, confirmed := owner.request.RequestID, owner.stage, owner.confirmed
	owner.mu.Unlock()
	if !confirmed {
		return errors.New("pool_stage_response_not_confirmed")
	}
	row, err := model.GetPoolBillingStage(requestID, stage)
	if err != nil {
		return err
	}
	if !row.HasBillableReceipt() && row.State != "settled" {
		return errors.New("pool_stage_terminal_receipt_missing")
	}
	quota, err := poolReceiptQuota(row)
	if err != nil {
		return err
	}
	// The existing usage pipeline and the signed, frozen receipt must agree.
	// Fixed-price stages have no token usage; their frozen quote is the
	// authoritative actual charge. Token stages still require an exact match.
	var frozen poolStagePrice
	if common.UnmarshalJsonStr(row.PriceSnapshotJSON, &frozen) != nil {
		return errors.New("pool_stage_invalid_price_snapshot")
	}
	if frozen.Mode != "per_call" && actualQuota != quota {
		return errors.New("pool_stage_usage_charge_mismatch")
	}
	// The signed receipt handler already settled this immutable terminal row.
	// Verify the same frozen charge without opening another locking transaction.
	if row.State == "settled" {
		if row.UsagePending || len(row.UsageDigest) != 64 || row.ActualQuota != quota {
			return model.ErrPoolStageConflict
		}
		return nil
	}
	return model.SettlePoolBillingStage(requestID, stage, row.Nonce, row.UsageDigest, quota)
}

// CompletePoolStageRelay does not infer billing completion from HTTP 200 or
// EOF. Missing receipts/settlement remain a durable, retry-free pending item.
func CompletePoolStageRelay(info *relaycommon.RelayInfo) error {
	owner, ok := info.Billing.(*PoolStageBillingSettler)
	if !ok {
		return nil
	}
	if err := completePoolStageOwner(owner); err != nil {
		return err
	}
	for _, child := range poolServerWebRounds(owner) {
		if err := completePoolStageOwner(child); err != nil {
			return err
		}
	}
	return nil
}

func completePoolStageOwner(owner *PoolStageBillingSettler) error {
	owner.mu.Lock()
	id, confirmed, localReuse := owner.request.RequestID, owner.confirmed, hasLocalContextSummaryCompletion(owner)
	owner.mu.Unlock()
	if localReuse {
		return nil
	}
	if !confirmed {
		return errors.New("pool_stage_response_not_confirmed")
	}
	request, err := model.GetPoolStageRequest(id)
	if err != nil {
		return err
	}
	if request.State != "settled" {
		return errors.New("pool_stage_settlement_pending")
	}
	return nil
}

func (owner *PoolStageBillingSettler) Refund(c *gin.Context) {
	for _, child := range poolServerWebRounds(owner) {
		child.Refund(c)
	}
	owner.mu.Lock()
	registered, id := owner.registered, owner.request.RequestID
	owner.mu.Unlock()
	if registered {
		if err := model.CancelPoolStageRequest(id); err != nil {
			common.SysLog("pool stage cleanup pending: " + err.Error())
		}
	}
}
func (owner *PoolStageBillingSettler) NeedsRefund() bool {
	for _, child := range poolServerWebRounds(owner) {
		if child.NeedsRefund() {
			return true
		}
	}
	owner.mu.Lock()
	registered, id := owner.registered, owner.request.RequestID
	owner.mu.Unlock()
	if !registered {
		return false
	}
	request, err := model.GetPoolStageRequest(id)
	return err == nil && request.State != "settled" && request.State != "canceled"
}
func (owner *PoolStageBillingSettler) GetPreConsumedQuota() int {
	owner.mu.Lock()
	id, stage, confirmed := owner.request.RequestID, owner.stage, owner.confirmed
	owner.mu.Unlock()
	if !confirmed {
		return 0
	}
	row, err := model.GetPoolBillingStage(id, stage)
	if err != nil {
		return 0
	}
	return row.ReservedQuota
}
func (owner *PoolStageBillingSettler) Reserve(target int) error {
	if target <= owner.GetPreConsumedQuota() {
		return nil
	}
	return errors.New("pool_stage_reserve_requires_stage_proposal")
}

func verifyPoolStageAssertion(assertion, kind string) (poolwire.Claims, error) {
	id, key, ok := poolSigningConfig()
	if !ok {
		return poolwire.Claims{}, ErrPoolStageNotReady
	}
	claims, err := poolwire.VerifyClaims(assertion, map[string][]byte{id: key}, time.Now())
	if err != nil || claims.Kind != kind {
		return poolwire.Claims{}, errors.New("pool_stage_assertion_invalid")
	}
	return claims, nil
}

func authorizePoolStage(claims poolwire.Claims) (model.PoolStageRequest, poolRequestAuthorization, error) {
	request, err := model.GetPoolStageRequest(claims.RequestID)
	if err != nil {
		return request, poolRequestAuthorization{}, err
	}
	var authorization poolRequestAuthorization
	if common.UnmarshalJsonStr(request.AuthorizationJSON, &authorization) != nil {
		return request, authorization, ErrPoolStageNotReady
	}
	if request.RequestDigest != claims.RequestDigest || request.PlanRevision != claims.PlanRevision || request.RequestedPool != string(claims.RequestedPool) ||
		request.RequestedProvider != claims.RequestedProvider || request.RequestedModel != claims.RequestedModel || request.AllowCrossPool != claims.AllowCrossPool ||
		claims.BillingReference != model.PoolStageBillingReference(request.RequestID, request.PlanRevision, claims.StageIndex) {
		return request, authorization, model.ErrPoolStageConflict
	}
	actualModel := request.RequestedModel
	if d := authorization.ImageDelegation; d != nil && d.TargetModel == poolwire.DedicatedImageModel {
		if actualModel != dedicatedImageRoute || authorization.ExactTarget == nil || d.BillingModel != d.TargetModel || claims.BillingModel != d.TargetModel {
			return request, authorization, model.ErrPoolStageConflict
		}
		actualModel = d.TargetModel
	}
	if target := authorization.ExactTarget; target != nil {
		if target.ProviderID == "" || target.UpstreamModel == "" || request.RequestedPool != string(poolwire.Virtual) || request.AllowCrossPool ||
			claims.ActualPool != poolwire.Virtual || claims.ProviderID != target.ProviderID || claims.UpstreamModel != target.UpstreamModel || claims.ActualModel != actualModel {
			return request, authorization, model.ErrPoolStageConflict
		}
	}
	if claims.Kind == "proposal" {
		if authorization.ModelLimitsEnabled && !poolStageModelsAllowed(authorization.AllowedModels, authorization, request.RequestedModel, claims.BillingModel) {
			return request, authorization, errors.New("pool_stage_original_token_model_forbidden")
		}
		if request.State != "active" || request.ExpiresAt <= time.Now().Unix() {
			return request, authorization, model.ErrPoolStageInactive
		}
		var token model.Token
		if err = model.DB.First(&token, "id = ? AND user_id = ?", request.TokenID, request.UserID).Error; err != nil {
			return request, authorization, err
		}
		if token.Status != common.TokenStatusEnabled || (token.ExpiredTime != -1 && token.ExpiredTime <= time.Now().Unix()) {
			return request, authorization, errors.New("pool_stage_token_unavailable")
		}
		if token.ModelLimitsEnabled {
			limits := token.GetModelLimitsMap()
			if !poolStageModelsAllowed(limits, authorization, request.RequestedModel, claims.BillingModel) {
				return request, authorization, errors.New("pool_stage_token_model_forbidden")
			}
		}
		var user model.User
		if err = model.DB.First(&user, "id = ?", request.UserID).Error; err != nil {
			return request, authorization, err
		}
		if user.Status != common.UserStatusEnabled {
			return request, authorization, errors.New("pool_stage_user_unavailable")
		}
		// Only the authenticated CPA admission gate can attest that optional
		// cross-pool routing was denied. This permits the exact original owned
		// entry, never a virtual stage, a different model, or a client opt-in.
		ownedOnly := claims.SessionFallbackOwnedOnly && request.RequestedPool == string(poolwire.Owned) &&
			claims.ActualPool == poolwire.Owned && claims.StageIndex == 0 &&
			claims.ProviderID == request.RequestedProvider && claims.UpstreamModel == request.RequestedModel &&
			claims.ActualModel == request.RequestedModel
		if held := authorization.SessionFallback; held != nil && held.NextStage > 0 && held.RetryAt > time.Now().Unix() && !ownedOnly {
			if !request.AllowCrossPool || !user.GetSetting().SmartSchedulingEnabled() || !operation_setting.GetSmartSchedulingSetting().Enabled {
				return request, authorization, errors.New("pool_stage_fallback_disabled")
			}
			// Older state may point one past the final configured layer. The
			// authenticated CPA plan may re-enter that final layer, never an
			// earlier one. Other permission and mapping checks remain intact.
			lastLayerRecovery := claims.SessionFallbackLastStage && claims.StageIndex+1 == held.NextStage
			if claims.StageIndex < held.NextStage && !lastLayerRecovery {
				return request, authorization, errors.New("pool_stage_session_fallback_required")
			}
		}
		// Recheck the user's current switch before a new virtual layer. Permit
		// idempotent reauthorization of the same stage and the first available
		// direct entry, including an entry after health-only skipped indexes.
		if request.RequestedPool == "virtual" && request.CurrentStage >= 0 && claims.StageIndex > request.CurrentStage &&
			(!request.AllowCrossPool || !user.GetSetting().SmartSchedulingEnabled() || !operation_setting.GetSmartSchedulingSetting().Enabled) {
			return request, authorization, errors.New("pool_stage_fallback_disabled")
		}
		if claims.ActualPool == poolwire.Virtual && request.RequestedPool == "owned" && (!request.AllowCrossPool || !user.GetSetting().SmartSchedulingEnabled() || !operation_setting.GetSmartSchedulingSetting().Enabled) {
			return request, authorization, errors.New("pool_stage_cross_pool_suspended")
		}
	}
	return request, authorization, nil
}

// ProposePoolBillingStage authenticates the existing request and obtains exact
// local prices; CPA cannot supply a charge, multiplier or substitute user ID.
func ProposePoolBillingStage(assertion string) (string, error) {
	claims, err := verifyPoolStageAssertion(assertion, "proposal")
	if err != nil {
		return "", err
	}
	request, authorization, err := authorizePoolStage(claims)
	if err != nil {
		return "", err
	}
	proposalRaw, err := common.Marshal(claims)
	if err != nil {
		return "", err
	}
	if previous, lookupErr := model.GetPoolBillingStage(request.RequestID, claims.StageIndex); lookupErr == nil {
		if previous.ProposalDigest != model.PoolStageDigest(proposalRaw) || previous.State != "reserved" {
			return "", model.ErrPoolStageConflict
		}
		// A lost grant can be retrieved without re-pricing, or debiting again.
		return poolStageGrant(claims, previous.PriceRevision)
	}
	snapshot, err := GetPoolPriceCatalog([]string{claims.BillingModel}, time.Now())
	if err != nil {
		return "", err
	}
	price := snapshot.Models[0]
	if !price.PriceKnown || (price.PriceType != "token" && price.PriceType != "per_call") {
		return "", errors.New("pool_stage_pricing_mode_not_supported")
	}
	if err := verifyPoolStageModelMapping(claims, authorization, price); err != nil {
		return "", err
	}
	if price.PriceType == "token" && (price.Raw.ModelRatio == nil || price.Raw.CompletionRatio == nil) {
		return "", errors.New("pool_stage_pricing_mode_not_supported")
	}
	if price.PriceType == "per_call" && (price.Raw.ModelPrice == nil || math.IsNaN(*price.Raw.ModelPrice) || math.IsInf(*price.Raw.ModelPrice, 0) || *price.Raw.ModelPrice < 0) {
		return "", errors.New("pool_stage_pricing_mode_not_supported")
	}
	// Empty quotes request a fresh authoritative price; supplied quotes must still match.
	if claims.PriceRevision != "" && claims.PriceRevision != price.PriceRevision {
		return "", errors.New("pool_stage_price_revision_changed")
	}
	ratio := authorization.OwnedGroupRatio
	billingGroup := authorization.OwnedUsingGroup
	if claims.ActualPool == poolwire.Virtual {
		billingGroup = model.VirtualRelayPoolGroup
		ratio = types.GroupRatioInfo{GroupRatio: model.RelayPoolRatioForModel(billingGroup, claims.BillingModel), GroupSpecialRatio: -1}
		if ratio_setting.IsGPTModel(claims.BillingModel) {
			billingGroup = "default"
		}
	} else if authorization.TimedPool {
		ratio = types.GroupRatioInfo{GroupRatio: 0, GroupSpecialRatio: -1}
	}
	if ratio.GroupRatio < 0 || math.IsNaN(ratio.GroupRatio) || math.IsInf(ratio.GroupRatio, 0) {
		return "", errors.New("pool_stage_invalid_group_ratio")
	}
	frozen := poolStagePrice{Mode: "text_tokens", QuotaPerUnit: snapshot.QuotaPerUnit, Raw: price.Raw, PriceData: types.PriceData{GroupRatioInfo: ratio}}
	if d := authorization.ImageDelegation; d != nil && d.TargetModel == poolwire.DedicatedImageModel {
		if price.PriceType != "per_call" {
			return "", errors.New("pool_stage_image_unit_price_required")
		}
		frozen.DedicatedImage = true
	}
	frozen.BillingGroup = billingGroup
	frozen.ToolPrices = poolToolPriceSnapshot(claims.BillingModel)
	if price.PriceType == "token" {
		frozen.PriceData.ModelRatio = *price.Raw.ModelRatio
		frozen.PriceData.CompletionRatio = *price.Raw.CompletionRatio
		if price.Raw.CacheRatio != nil {
			frozen.PriceData.CacheRatio = *price.Raw.CacheRatio
		}
		if price.Raw.CreateCacheRatio != nil {
			frozen.PriceData.CacheCreationRatio = *price.Raw.CreateCacheRatio
			frozen.PriceData.CacheCreation5mRatio = *price.Raw.CreateCacheRatio
			frozen.PriceData.CacheCreation1hRatio = *price.Raw.CreateCacheRatio * 6 / 3.75
		}
		estimate := float64(common.Max(authorization.PromptTokens, common.PreConsumedQuota)) + float64(authorization.MaxTokens)
		preConsumeMultiplier := ratio_setting.GPTLongContextMultiplier(claims.BillingModel, int64(authorization.PromptTokens))
		frozen.PriceData.QuotaToPreConsume = common.QuotaFromFloat(estimate * frozen.PriceData.ModelRatio * ratio.GroupRatio * preConsumeMultiplier)
	} else {
		frozen.Mode = "per_call"
		frozen.PriceData.UsePrice = true
		frozen.PriceData.ModelPrice = *price.Raw.ModelPrice
		frozen.PriceData.QuotaToPreConsume = poolFixedPriceQuota(frozen)
	}
	relaycommon.ApplyReasoningEffortBillingRatio(&relaycommon.RelayInfo{OriginModelName: claims.BillingModel, ReasoningEffort: authorization.ReasoningEffort}, &frozen.PriceData)
	if frozen.Mode == "per_call" {
		frozen.PriceData.QuotaToPreConsume = poolFixedPriceQuota(frozen)
	}
	if model.WalletMembershipBenefitsEnabled() {
		free, err := model.WalletMembershipModelFree(request.UserID, claims.ActualModel, time.Now())
		if err != nil {
			return "", err
		}
		frozen.MemberFree = free
		if free {
			if err := model.AdmitWalletMembershipFree(request.UserID, request.RequestID, time.Now()); err != nil {
				return "", err
			}
			frozen.NominalReservedQuota = frozen.PriceData.QuotaToPreConsume
			frozen.PriceData.QuotaToPreConsume = 0
		}
	}
	raw, err := common.Marshal(frozen)
	if err != nil {
		return "", err
	}
	stage := model.PoolBillingStage{BillingReference: claims.BillingReference, RequestID: request.RequestID, StageIndex: claims.StageIndex, Nonce: claims.Nonce,
		ProposalDigest: model.PoolStageDigest(proposalRaw), ActualPool: string(claims.ActualPool), ProviderID: claims.ProviderID, ActualModel: claims.ActualModel,
		UpstreamModel: claims.UpstreamModel, BillingModel: claims.BillingModel, PriceRevision: price.PriceRevision, PriceSnapshotJSON: string(raw), ReservedQuota: frozen.PriceData.QuotaToPreConsume}
	if _, err = model.ReservePoolBillingStage(stage); err != nil {
		return "", err
	}
	return poolStageGrant(claims, price.PriceRevision)
}

// verifyPoolStageModelMapping is deliberately fail-closed.  The CPA may
// report a canonical model and a different billing model only when New API
// can prove that exact pair from a server-owned channel mapping or from the
// signed runtime manifest.  A model-name prefix/brand match is never proof.
func verifyPoolStageModelMapping(claims poolwire.Claims, authorization poolRequestAuthorization, price PoolModelPrice) error {
	if claims.ActualModel == claims.BillingModel {
		return nil
	}
	if claims.ActualModel == "" || claims.BillingModel == "" || price.Model != claims.BillingModel || !price.PriceKnown || price.PriceRevision == "" {
		return errors.New("pool_stage_billing_model_mapping_unproven")
	}
	// A signed manifest may carry an exact canonical -> billing pair and the
	// price revision that was used to derive it.  Manifest entries without the
	// optional proof fields remain valid v1 entries but cannot authorize an
	// alias billing pair.
	if snapshot := poolManifest.Load(); snapshot != nil && snapshot.manifest.Ready && snapshot.manifest.ExpiresAt > time.Now().Unix() {
		entry, ok := snapshot.entries[poolManifestEntryKey(poolwire.ManifestEntry{Pool: claims.ActualPool, Provider: claims.ProviderID, Model: claims.ActualModel})]
		// Keep accepting the in-memory key used by pre-provenance v1 snapshots;
		// refreshed signed manifests always use the exact pool/provider key above.
		if !ok {
			entry, ok = snapshot.entries[claims.ActualModel]
		}
		if ok && entry.Pool == claims.ActualPool && entry.Provider == claims.ProviderID && entry.Model == claims.ActualModel && entry.BillingModel == claims.BillingModel && entry.PriceRevision == price.PriceRevision {
			return nil
		}
	}
	// For an owned stage, the selected New API channel is the only mutable
	// mapping authority.  Read it by the authenticated channel ID captured at
	// admission; never accept a channel or mapping ID supplied by CPA.
	if claims.ActualPool != poolwire.Owned || authorization.ChannelID <= 0 {
		return errors.New("pool_stage_billing_model_mapping_unproven")
	}
	channel, err := model.GetChannelById(authorization.ChannelID, true)
	if err != nil || channel == nil || channel.Status != common.ChannelStatusEnabled {
		return errors.New("pool_stage_billing_model_mapping_unproven")
	}
	var mapping map[string]string
	if common.UnmarshalJsonStr(channel.GetModelMapping(), &mapping) != nil || strings.TrimSpace(mapping[claims.ActualModel]) != claims.BillingModel {
		return errors.New("pool_stage_billing_model_mapping_unproven")
	}
	// ModelMapping is one-hop.  Refuse a chain or cycle rather than silently
	// pricing a second alias that was not part of this admission snapshot.
	if next := strings.TrimSpace(mapping[claims.BillingModel]); next != "" {
		return errors.New("pool_stage_billing_model_mapping_unproven")
	}
	knownModel := false
	for _, configured := range channel.GetModels() {
		if strings.TrimSpace(configured) == claims.ActualModel || strings.TrimSpace(configured) == claims.BillingModel {
			knownModel = true
			break
		}
	}
	if !knownModel {
		return errors.New("pool_stage_billing_model_mapping_unproven")
	}
	return nil
}

func poolStageGrant(claims poolwire.Claims, priceRevision string) (string, error) {
	keyID, key, ok := poolSigningConfig()
	if !ok {
		return "", ErrPoolStageNotReady
	}
	claims.Kind, claims.KeyID, claims.PriceRevision = "grant", keyID, priceRevision
	claims.IssuedAt = time.Now().Unix()
	claims.ExpiresAt = claims.IssuedAt + 60
	return poolwire.SignClaims(claims, key)
}

func AcceptPoolBillingReceipt(assertion string) (string, error) {
	claims, err := verifyPoolStageAssertion(assertion, "receipt")
	if err != nil {
		return "", err
	}
	return acceptPoolBillingReceiptClaims(claims)
}

// RecoverPoolBillingReceipt cannot create a request or grant. It reuses the
// exact signed original usage and the same nonce/price/settlement guards.
func RecoverPoolBillingReceipt(assertion string) (string, error) {
	id, key, ok := poolSigningConfig()
	if !ok {
		return "", ErrPoolStageNotReady
	}
	claims, err := poolwire.VerifyRecoveryReceipt(assertion, map[string][]byte{id: key}, time.Now())
	if err != nil {
		return "", errors.New("pool_stage_assertion_invalid")
	}
	return acceptPoolBillingReceiptClaims(claims)
}

// CorrectUncommittedPoolBillingReceipt is a narrow correction lane for a
// signed receipt whose exact upstream evidence proves no output was committed.
// It cannot accept usage, change stage identity/pricing, or correct settled rows.
func CorrectUncommittedPoolBillingReceipt(assertion string) (string, error) {
	id, key, ok := poolSigningConfig()
	if !ok {
		return "", ErrPoolStageNotReady
	}
	claims, err := poolwire.VerifyRecoveryCorrection(assertion, map[string][]byte{id: key}, time.Now())
	if err != nil {
		return "", errors.New("pool_stage_assertion_invalid")
	}
	request, _, err := authorizePoolStage(claims)
	if err != nil {
		return "", err
	}
	stage, err := model.GetPoolBillingStage(request.RequestID, claims.StageIndex)
	if err != nil {
		return "", err
	}
	if stage.Nonce != claims.Nonce || stage.ProviderID != claims.ProviderID || stage.ActualModel != claims.ActualModel || stage.UpstreamModel != claims.UpstreamModel || stage.BillingModel != claims.BillingModel || stage.PriceRevision != claims.PriceRevision || stage.ActualPool != string(claims.ActualPool) {
		return "", model.ErrPoolStageConflict
	}
	var price poolStagePrice
	if common.UnmarshalJsonStr(stage.PriceSnapshotJSON, &price) != nil || price.Mode != "text_tokens" {
		return "", model.ErrPoolStageConflict
	}
	if stage.PendingUsageReceiptDigest == "" || model.PoolStageDigest([]byte(stage.PendingUsageReceiptJSON)) != stage.PendingUsageReceiptDigest {
		return "", model.ErrPoolStageConflict
	}
	var original poolwire.Claims
	if common.DecodeJsonStrict([]byte(stage.PendingUsageReceiptJSON), &original) != nil || original.Kind != "receipt" || original.Outcome != "late_failure" || !original.OutputCommitted || original.Usage != nil || original.UsageDigest != "" {
		return "", model.ErrPoolStageConflict
	}
	if original.IssuedAt > claims.IssuedAt || original.IssuedAt > time.Now().Unix()+5 || time.Now().Unix()-original.IssuedAt >= 72*60*60 {
		return "", model.ErrPoolStageInactive
	}
	if original.RequestID != claims.RequestID || original.RequestDigest != claims.RequestDigest || original.PlanRevision != claims.PlanRevision || original.RequestedPool != claims.RequestedPool || original.RequestedProvider != claims.RequestedProvider || original.RequestedModel != claims.RequestedModel || original.StageIndex != claims.StageIndex || original.ActualPool != claims.ActualPool || original.ProviderID != claims.ProviderID || original.ActualModel != claims.ActualModel || original.UpstreamModel != claims.UpstreamModel || original.BillingModel != claims.BillingModel || original.BillingReference != claims.BillingReference || original.PriceRevision != claims.PriceRevision || original.AllowCrossPool != claims.AllowCrossPool || original.Nonce != claims.Nonce {
		return "", model.ErrPoolStageConflict
	}
	raw, err := common.Marshal(claims)
	if err != nil {
		return "", err
	}
	if err = model.CorrectUncommittedPoolStageReceipt(request.RequestID, claims.StageIndex, claims.Nonce, claims.CorrectionOf, model.PoolStageDigest(raw), claims.EvidenceDigest, string(raw)); err != nil {
		return "", err
	}
	saved, err := model.GetPoolBillingStage(request.RequestID, claims.StageIndex)
	if err != nil {
		return "", err
	}
	return saved.State, nil
}

func acceptPoolBillingReceiptClaims(claims poolwire.Claims) (string, error) {
	request, authorization, err := authorizePoolStage(claims)
	if err != nil {
		return "", err
	}
	stage, err := model.GetPoolBillingStage(request.RequestID, claims.StageIndex)
	if err != nil {
		return "", err
	}
	if stage.Nonce != claims.Nonce || stage.ProviderID != claims.ProviderID || stage.ActualModel != claims.ActualModel || stage.UpstreamModel != claims.UpstreamModel ||
		stage.BillingModel != claims.BillingModel || stage.PriceRevision != claims.PriceRevision || stage.ActualPool != string(claims.ActualPool) {
		return "", model.ErrPoolStageConflict
	}
	var frozen poolStagePrice
	if common.UnmarshalJsonStr(stage.PriceSnapshotJSON, &frozen) != nil {
		return "", errors.New("pool_stage_invalid_price_snapshot")
	}
	settle := claims.Outcome == "success" || claims.OutputCommitted
	if frozen.Mode == "per_call" && claims.Usage == nil {
		// Fixed-price providers may omit token usage. Keep a deterministic
		// settlement identity without fabricating provider usage counters. If a
		// provider sends a digest without usage, it must be this exact stage
		// identity; an arbitrary digest is not evidence of usage.
		expectedDigest := poolFixedPriceUsageDigest(stage.BillingReference)
		if claims.UsageDigest != "" && claims.UsageDigest != expectedDigest {
			return "", errors.New("pool_stage_receipt_usage_digest_mismatch")
		}
		if settle && claims.UsageDigest == "" {
			claims.UsageDigest = expectedDigest
		}
	}
	raw, err := common.Marshal(claims)
	if err != nil {
		return "", err
	}
	if settle && frozen.Mode == "text_tokens" && claims.Usage == nil {
		if err = model.RecordPoolStageReceiptPendingUsage(request.RequestID, claims.StageIndex, claims.Nonce, claims.Outcome, model.PoolStageDigest(raw), claims.UsageDigest, claims.OutputCommitted, string(raw)); err != nil {
			return "", err
		}
		saved, readErr := model.GetPoolBillingStage(request.RequestID, claims.StageIndex)
		if readErr != nil {
			return "", readErr
		}
		if !saved.UsagePending && saved.State == "settled" {
			return saved.State, nil // A later verified receipt already settled it.
		}
		if saved.State == "receipt_failure" || saved.State == "refunded" {
			// A late provider failure can reach this branch before usage is
			// reconciled. The receipt is already durable and must advance the
			// authenticated session cursor now; waiting for the usage supplement
			// would make the next client request start from the failed layer again.
			recordPoolSessionFailure(request, authorization, claims, time.Now())
		}
		// Persistence is not money settlement. The CPA must not interpret this
		// response as an accepted paid success; retain its original late failure.
		return "settlement_pending", ErrPoolStageReceiptUsagePending
	}
	quota := 0
	if settle {
		validation := stage
		validation.ReceiptJSON = string(raw)
		if quota, err = poolReceiptQuota(validation); err != nil {
			return "", err
		}
	}
	if stage.UsagePending {
		if !poolUsageSupplementMatches(stage, claims) {
			return "", model.ErrPoolStageConflict
		}
		err = model.CompletePoolStageReceiptUsage(request.RequestID, claims.StageIndex, claims.Nonce, stage.ReceiptDigest, model.PoolStageDigest(raw), claims.UsageDigest, string(raw))
	} else {
		err = model.RecordPoolStageReceipt(request.RequestID, claims.StageIndex, claims.Nonce, claims.Outcome, model.PoolStageDigest(raw), claims.UsageDigest, claims.OutputCommitted, string(raw))
	}
	if err != nil {
		return "", err
	}
	// Money and terminal evidence must be durable before CPA publishes success.
	// The existing usage pipeline subsequently verifies the exact same charge.
	if settle {
		if err = model.SettlePoolBillingStage(request.RequestID, claims.StageIndex, claims.Nonce, claims.UsageDigest, quota); err != nil {
			return "", err
		}
	}
	saved, err := model.GetPoolBillingStage(request.RequestID, claims.StageIndex)
	if err != nil {
		return "", err
	}
	if saved.State == "receipt_failure" || saved.State == "refunded" {
		recordPoolSessionFailure(request, authorization, claims, time.Now())
	}
	return saved.State, nil
}

func poolUsageSupplementMatches(stage model.PoolBillingStage, next poolwire.Claims) bool {
	var original poolwire.Claims
	if next.Usage == nil || stage.PendingUsageReceiptDigest != stage.ReceiptDigest || model.PoolStageDigest([]byte(stage.PendingUsageReceiptJSON)) != stage.PendingUsageReceiptDigest || common.DecodeJsonStrict([]byte(stage.PendingUsageReceiptJSON), &original) != nil || original.Usage != nil {
		return false
	}
	if original.UsageDigest != "" && original.UsageDigest != next.UsageDigest {
		return false
	}
	// Reconciliation may arrive after the first assertion expired or the key
	// rotated. Both signatures were verified at acceptance; only time/key and
	// newly supplied usage may differ, never terminal or routing identity.
	original.KeyID, next.KeyID = "", ""
	original.IssuedAt, next.IssuedAt, original.ExpiresAt, next.ExpiresAt = 0, 0, 0, 0
	original.UsageDigest, next.UsageDigest, next.Usage = "", "", nil
	return original == next
}

func poolReceiptQuota(stage model.PoolBillingStage) (int, error) {
	quota, err := poolReceiptNominalQuota(stage)
	if err != nil {
		return 0, err
	}
	var frozen poolStagePrice
	if err = common.UnmarshalJsonStr(stage.PriceSnapshotJSON, &frozen); err != nil {
		return 0, err
	}
	if frozen.MemberFree {
		return 0, nil
	}
	return quota, nil
}

// Keep ordinary prices and signed usage intact for upstream cost auditing.
func poolReceiptNominalQuota(stage model.PoolBillingStage) (int, error) {
	var receipt poolwire.Claims
	var frozen poolStagePrice
	if common.UnmarshalJsonStr(stage.ReceiptJSON, &receipt) != nil || common.UnmarshalJsonStr(stage.PriceSnapshotJSON, &frozen) != nil {
		return 0, errors.New("pool_stage_receipt_usage_unknown")
	}
	if frozen.DedicatedImage {
		return deliveredImageQuota(frozen, receipt.Usage)
	}
	surcharge, err := poolToolSurcharge(frozen, receipt.Usage)
	if err != nil {
		return 0, err
	}
	if frozen.Mode == "per_call" {
		if receipt.UsageDigest == "" && !receipt.OutputCommitted && receipt.Outcome != "success" {
			return 0, errors.New("pool_stage_receipt_usage_unknown")
		}
		amount := decimal.NewFromFloat(frozen.PriceData.ModelPrice).Mul(decimal.NewFromFloat(frozen.QuotaPerUnit)).Mul(decimal.NewFromFloat(frozen.PriceData.GroupRatioInfo.GroupRatio)).Add(surcharge)
		for _, ratio := range frozen.PriceData.OtherRatios {
			amount = amount.Mul(decimal.NewFromFloat(ratio))
		}
		return decimalToQuota(amount), nil
	}
	if receipt.Usage == nil || frozen.Mode != "text_tokens" {
		return 0, errors.New("pool_stage_receipt_usage_unknown")
	}
	usage := receipt.Usage
	for _, value := range []int64{usage.Input, usage.Output, usage.CacheRead, usage.CacheWrite} {
		if value < 0 || value > math.MaxInt32 {
			return 0, errors.New("pool_stage_usage_out_of_range")
		}
	}
	if usage.CacheRead+usage.CacheWrite > usage.Input {
		return 0, errors.New("pool_stage_cache_semantics_invalid")
	}
	if usage.CacheRead > 0 && frozen.Raw.CacheRatio == nil || usage.CacheWrite > 0 && frozen.Raw.CreateCacheRatio == nil {
		return 0, errors.New("pool_stage_cache_price_unknown")
	}
	// Input is the OpenAI-compatible total including read/write cache tokens.
	// Native Anthropic split TTL and audio are not synthesized from these counters.
	amount := decimal.NewFromInt(usage.Input - usage.CacheRead - usage.CacheWrite)
	amount = amount.Add(decimal.NewFromInt(usage.CacheRead).Mul(decimal.NewFromFloat(frozen.PriceData.CacheRatio)))
	amount = amount.Add(decimal.NewFromInt(usage.CacheWrite).Mul(decimal.NewFromFloat(frozen.PriceData.CacheCreationRatio)))
	amount = amount.Add(decimal.NewFromInt(usage.Output).Mul(decimal.NewFromFloat(frozen.PriceData.CompletionRatio)))
	amount = amount.Mul(decimal.NewFromFloat(frozen.PriceData.ModelRatio)).Mul(decimal.NewFromFloat(frozen.PriceData.GroupRatioInfo.GroupRatio))
	amount = amount.Mul(decimal.NewFromFloat(ratio_setting.GPTLongContextMultiplier(stage.BillingModel, usage.Input)))
	amount = amount.Add(surcharge)
	for _, ratio := range frozen.PriceData.OtherRatios {
		amount = amount.Mul(decimal.NewFromFloat(ratio))
	}
	quota := decimalToQuota(amount)
	if usage.Input+usage.Output == 0 && surcharge.IsZero() {
		return 0, nil
	}
	if frozen.PriceData.ModelRatio*frozen.PriceData.GroupRatioInfo.GroupRatio != 0 && quota == 0 {
		quota = 1
	}
	return quota, nil
}

func deliveredImageQuota(frozen poolStagePrice, usage *poolwire.Usage) (int, error) {
	if frozen.Mode != "per_call" || usage == nil || len(usage.Images) == 0 || len(usage.Images) > 512 {
		return 0, errors.New("pool_stage_image_receipt_count_required")
	}
	frozen.PriceData.AddOtherRatio("n", float64(len(usage.Images)))
	return poolFixedPriceQuota(frozen), nil
}

func poolFixedPriceQuota(frozen poolStagePrice) int {
	amount := decimal.NewFromFloat(frozen.PriceData.ModelPrice).
		Mul(decimal.NewFromFloat(frozen.QuotaPerUnit)).
		Mul(decimal.NewFromFloat(frozen.PriceData.GroupRatioInfo.GroupRatio))
	for _, ratio := range frozen.PriceData.OtherRatios {
		amount = amount.Mul(decimal.NewFromFloat(ratio))
	}
	return decimalToQuota(amount)
}

func poolFixedPriceUsageDigest(reference string) string {
	return model.PoolStageDigest([]byte("pool-per-call-usage\x00" + reference))
}

// ReconcilePoolStageReceipts never replays generation. It only settles receipts
// already in the durable ledger, or marks missing receipts pending for review.
func ReconcilePoolStageReceipts(now time.Time, limit int) (int, error) {
	requests, err := model.ListReconcilablePoolStageRequests(now, limit)
	if err != nil {
		return 0, err
	}
	completed := 0
	var failures []error
	for _, request := range requests {
		if request.CurrentStage < 0 {
			if err = model.CancelPoolStageRequest(request.RequestID); err != nil {
				failures = append(failures, fmt.Errorf("pool receipt %s: %w", request.RequestID, err))
			}
			continue
		}
		stage, stageErr := model.GetPoolBillingStage(request.RequestID, request.CurrentStage)
		if stageErr != nil {
			failures = append(failures, fmt.Errorf("pool receipt %s: %w", request.RequestID, stageErr))
			continue
		}
		if stage.UsagePending {
			continue // Await verified evidence; no estimate, refund or generation.
		}
		if stage.HasBillableReceipt() {
			quota, quotaErr := poolReceiptQuota(stage)
			if quotaErr != nil {
				failures = append(failures, fmt.Errorf("pool receipt %s: %w", request.RequestID, quotaErr))
				continue
			}
			if err = model.SettlePoolBillingStage(request.RequestID, request.CurrentStage, stage.Nonce, stage.UsageDigest, quota); err != nil {
				failures = append(failures, fmt.Errorf("pool receipt %s: %w", request.RequestID, err))
				continue
			}
			completed++
		} else if err = model.CancelPoolStageRequest(request.RequestID); err != nil {
			failures = append(failures, fmt.Errorf("pool receipt %s: %w", request.RequestID, err))
		}
	}
	return completed, errors.Join(failures...)
}
