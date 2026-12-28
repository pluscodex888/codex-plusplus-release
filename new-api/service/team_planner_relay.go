package service

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
)

type teamPlannerRelayContextKey struct{}

// This marker is created by the server worker only. No HTTP header, request
// field, model name or client-supplied run ID can enable its privileges.
type TeamPlannerRelay struct {
	Service                 TeamPlannerService
	Attempt                 model.TeamPlannerAttempt
	Owner                   TeamOwner
	mu                      sync.Mutex
	billingStarted          bool
	billingKnown            bool
	actualQuota             int64
	surchargeQuota          int64
	billingError            error
	providerTerminal        bool
	providerFailure         *teamPlannerFailureReceipt
	wireProtocol            string
	wireDigest              string
	billingSettled          bool
	billingObserved         bool
	fixedPriceUsageOptional bool
	ordinaryBillingSettled  bool
	terminalWithoutUsage    bool
	providerTerminalInvalid bool
	usage                   *dto.TeamUsageMeasurement
	wireObservedStart       time.Time
	wireObservedDurationMS  *int64
	wireObservationFinished bool
}

func WithTeamPlannerRelay(ctx context.Context, observer *TeamPlannerRelay) context.Context {
	return context.WithValue(ctx, teamPlannerRelayContextKey{}, observer)
}

func TeamPlannerRelayFromContext(ctx context.Context) *TeamPlannerRelay {
	observer, _ := ctx.Value(teamPlannerRelayContextKey{}).(*TeamPlannerRelay)
	return observer
}

// TokenAuth exposes the current token's explicit model restrictions. Team
// execution honors them even though the legacy global catalog distributor
// deliberately no longer uses token groups/model lists for ordinary routing.
func ValidateTeamModelToken(c *gin.Context, modelName string) error {
	if !c.GetBool("token_model_limit_enabled") {
		return nil
	}
	value, exists := c.Get("token_model_limit")
	allowed, ok := value.(map[string]bool)
	if !exists || !ok || !allowed[modelName] {
		return teamProtocolError("team_model_access_denied", 403, "current token does not allow the frozen team model")
	}
	return nil
}

func (o *TeamPlannerRelay) Validate(info *relaycommon.RelayInfo) error {
	if info.UserId != o.Owner.UserID || info.AnswerUserID != o.Owner.AnswerUserID || info.OriginModelName != o.Attempt.Model || info.ReasoningEffort != o.Attempt.ReasoningEffort || info.IsStream || info.IsPlayground {
		return teamProtocolError("team_planner_authorization_changed", 409, "planner identity or frozen model changed")
	}
	return nil
}

func (o *TeamPlannerRelay) ValidateOutbound(raw []byte) error {
	var body map[string]json.RawMessage
	if common.ValidateJSONNoDuplicateObjectKeys(raw) != nil || common.Unmarshal(raw, &body) != nil {
		return errors.New("invalid planner wire request")
	}
	// The GLM codec adds an empty tools array when no tools are present.
	if string(body["tools"]) == "[]" {
		delete(body, "tools")
	}
	normalized, err := common.Marshal(body)
	if err != nil {
		return err
	}
	digest, err := TeamJSONDigest(normalized)
	if err != nil || digest != o.Attempt.RequestDigest {
		return teamProtocolError("team_planner_input_changed", 409, "channel conversion changed the frozen planner request")
	}
	return nil
}

func (o *TeamPlannerRelay) ObserveProviderResponse(raw []byte) error {
	o.observeTeamUsageEnvelope(raw, "provider_responses_terminal")
	return o.observeSuccessfulTerminal(raw, false)
}

func (o *TeamPlannerRelay) ProviderCompleted() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.providerTerminal && !o.providerTerminalInvalid
}

func (o *TeamPlannerRelay) BeginWireSend(ctx context.Context, protocol string, raw []byte) error {
	digest, err := TeamJSONDigest(raw)
	if err != nil {
		return err
	}
	if err = o.Service.BeginSend(ctx, o.Attempt, protocol, digest); err != nil {
		return err
	}
	o.mu.Lock()
	o.wireProtocol, o.wireDigest = protocol, digest
	o.mu.Unlock()
	o.startRelayObservation(time.Now())
	return nil
}

func (o *TeamPlannerRelay) ObserveChatResponse(raw []byte) error {
	o.observeTeamUsageEnvelope(raw, "provider_chat_terminal")
	return o.observeSuccessfulTerminal(raw, true)
}

// TeamPlannerQuotaBound uses the already-resolved ordinary price and group.
// An arbitrary pricing expression has no provable upper bound, so it fails
// closed. The planner has only text input and no server-side paid tools.
func TeamPlannerQuotaBound(info *relaycommon.RelayInfo, requestBytes int) (int, error) {
	return TeamModelQuotaBound(info, requestBytes, TeamPlannerMaxOutputTokens)
}

func TeamModelQuotaBound(info *relaycommon.RelayInfo, requestBytes, maxOutputTokens int) (int, error) {
	if info.TieredBillingSnapshot != nil {
		return 0, teamProtocolError("team_planner_price_unsupported", 409, "planner requires bounded ordinary model pricing")
	}
	p := info.PriceData
	values := []float64{p.ModelRatio, p.CompletionRatio, p.CacheRatio, p.CacheCreationRatio, p.CacheCreation5mRatio, p.CacheCreation1hRatio, p.GroupRatioInfo.GroupRatio}
	// Ordinary token pricing carries ModelPrice=-1 to mean no per-request
	// price. Validate that field only when it participates in the quote.
	if p.UsePrice {
		values = append(values, p.ModelPrice)
	}
	for _, value := range values {
		if value < 0 || math.IsNaN(value) || math.IsInf(value, 0) {
			return 0, teamProtocolError("team_planner_price_invalid", 409, "planner price is invalid")
		}
	}
	if p.FreeModel {
		return 0, nil
	}
	quota := p.ModelPrice * common.QuotaPerUnit * p.GroupRatioInfo.GroupRatio
	if !p.UsePrice {
		// One byte per token plus framing is a conservative bound for this
		// server-created UTF-8 text-only request, including serialized context.
		inputTokens := max(requestBytes+1024, info.GetEstimatePromptTokens())
		inputRatio := max(1, p.CacheRatio, p.CacheCreationRatio, p.CacheCreation5mRatio, p.CacheCreation1hRatio)
		quota = (float64(inputTokens)*inputRatio + float64(maxOutputTokens)*max(1, p.CompletionRatio)) * p.ModelRatio * p.GroupRatioInfo.GroupRatio
	}
	for _, ratio := range p.OtherRatios {
		if ratio <= 0 || math.IsNaN(ratio) || math.IsInf(ratio, 0) {
			return 0, teamProtocolError("team_planner_price_invalid", 409, "planner price ratio is invalid")
		}
		quota *= ratio
	}
	if math.IsNaN(quota) || math.IsInf(quota, 0) || quota < 0 || quota > math.MaxInt32 {
		return 0, teamProtocolError("team_planner_price_invalid", 409, "planner quote exceeds supported quota")
	}
	return max(int(math.Ceil(quota)), p.QuotaToPreConsume), nil
}

// TeamImageQuotaBound applies the frozen image count exactly once to the
// ordinary price snapshot. Size and quality are already represented in the
// RelayInfo price metadata produced from ImageRequest.GetTokenCountMeta.
func TeamImageQuotaBound(info *relaycommon.RelayInfo, requestBytes, imageN int) (int, error) {
	if imageN < 1 || imageN > 128 {
		return 0, teamProtocolError("team_image_quote_invalid", 409, "image count is outside the supported range")
	}
	quota, err := TeamModelQuotaBound(info, requestBytes, 1)
	if err != nil {
		return 0, err
	}
	if len(info.PriceData.OtherRatios) > 0 {
		if n, ok := info.PriceData.OtherRatios["n"]; ok && n > 0 {
			return quota, nil
		}
	}
	if quota > math.MaxInt32/imageN {
		return 0, teamProtocolError("team_image_quote_invalid", 409, "image quote exceeds supported quota")
	}
	return quota * imageN, nil
}

func (o *TeamPlannerRelay) Reserve(ctx context.Context, info *relaycommon.RelayInfo) (int, error) {
	if err := o.Validate(info); err != nil {
		return 0, err
	}
	quota, err := TeamPlannerQuotaBound(info, len(o.Attempt.RequestJSON))
	if err != nil {
		return 0, err
	}
	snapshot, err := teamUsageSnapshot(info, model.TeamRoleAssistant, "助手", "planner")
	if err != nil {
		return 0, err
	}
	if err = o.Service.Reserve(ctx, o.Attempt, int64(quota), snapshot); err != nil {
		return 0, err
	}
	return quota, nil
}

// Mark before pre-consumption: even a partial ordinary billing error must not
// be treated as a confirmed refund by the planner ledger.
func (o *TeamPlannerRelay) BillingStarted() {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.billingStarted = true
}

func (o *TeamPlannerRelay) ObserveBilling(info *relaycommon.RelayInfo) {
	o.mu.Lock()
	o.billingStarted = true
	if o.billingObserved {
		o.billingError = errors.New("team billing observer cannot be rebound")
		o.mu.Unlock()
		return
	}
	o.billingObserved = true
	session, ordinary := info.Billing.(*BillingSession)
	_, priceErr := TeamModelQuotaBound(info, 0, 1)
	o.fixedPriceUsageOptional = ordinary && session != nil && info.PriceData.UsePrice && !info.PriceData.FreeModel && info.TieredBillingSnapshot == nil && priceErr == nil
	o.mu.Unlock()
	info.Billing = &teamPlannerBilling{inner: info.Billing, observer: o, free: info.PriceData.FreeModel}
}

func (o *TeamPlannerRelay) BillingOutcome() (bool, int64) {
	o.mu.Lock()
	defer o.mu.Unlock()
	known := (!o.billingStarted || o.billingKnown) && o.billingError == nil
	if o.terminalWithoutUsage {
		known = known && o.ordinaryBillingSettled
	}
	return known, o.actualQuota + o.surchargeQuota
}

func (o *TeamPlannerRelay) recordBilling(quota int, err error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if err != nil {
		o.billingError = err
		return
	}
	o.actualQuota, o.billingKnown = int64(quota), true
}

// Ordinary policy fees remain authoritative. They are recorded separately
// from the generation settlement so a refund cannot erase an actual charge.
func (o *TeamPlannerRelay) ObserveSurcharge(quota int, err error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if err != nil {
		o.billingError = err
		return
	}
	if quota < 0 {
		o.billingError = errors.New("invalid planner surcharge")
		return
	}
	o.surchargeQuota += int64(quota)
}

func observeTeamPlannerSurcharge(c *gin.Context, quota int, err error) {
	if c == nil || c.Request == nil {
		return
	}
	if planner := TeamPlannerRelayFromContext(c.Request.Context()); planner != nil {
		planner.ObserveSurcharge(quota, err)
	}
	if role := TeamRoleRelayFromContext(c.Request.Context()); role != nil {
		role.Billing.ObserveSurcharge(quota, err)
	}
}

type teamPlannerBilling struct {
	inner    relaycommon.BillingSettler
	observer *TeamPlannerRelay
	free     bool
}

func (b *teamPlannerBilling) Settle(quota int) error {
	var err error
	if b.inner != nil {
		err = b.inner.Settle(quota)
	} else if !b.free || quota != 0 {
		err = errors.New("planner billing session missing")
	}
	b.observer.recordBilling(quota, err)
	ordinarySettled := false
	if session, ok := b.inner.(*BillingSession); ok && session != nil && err == nil {
		session.mu.Lock()
		ordinarySettled = session.settled && !session.refunding && !session.refunded && !session.fundingRefunded
		session.mu.Unlock()
	}
	b.observer.mu.Lock()
	b.observer.billingSettled = err == nil
	b.observer.ordinaryBillingSettled = ordinarySettled
	b.observer.mu.Unlock()
	return err
}

func (b *teamPlannerBilling) Refund(c *gin.Context) {
	if b.inner == nil {
		if b.free {
			b.observer.recordBilling(0, nil)
		}
		return
	}
	session, ok := b.inner.(*BillingSession)
	if !ok {
		b.observer.recordBilling(0, errors.New("planner billing cannot synchronously reconcile"))
		return
	}
	session.mu.Lock()
	defer session.mu.Unlock()
	if session.settled || session.fundingSettled {
		// Settle already recorded its exact outcome; never undo a paid result.
		return
	}
	err := session.refundLocked()
	b.observer.recordBilling(0, err)
}

func (b *teamPlannerBilling) NeedsRefund() bool { return b.inner != nil && b.inner.NeedsRefund() }
func (b *teamPlannerBilling) GetPreConsumedQuota() int {
	if b.inner == nil {
		return 0
	}
	return b.inner.GetPreConsumedQuota()
}
func (b *teamPlannerBilling) Reserve(target int) error {
	if target > b.GetPreConsumedQuota() {
		return errors.New("planner cannot grow its frozen quota reservation")
	}
	return nil
}
