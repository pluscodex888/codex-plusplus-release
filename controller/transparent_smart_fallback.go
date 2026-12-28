package controller

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

type transparentSmartFallback struct {
	request dto.Request
	body    []byte
	route   operation_setting.GLMFallbackRoute
}

// publishTransparentSmartFallbackNotice is the sideband consumed by the
// desktop runtime. It must precede the replacement stream, otherwise the
// runtime has already switched to passthrough and cannot safely consume a
// status frame. The notice is emitted only for the negotiated smart stream;
// legacy clients continue to receive the normal provider stream.
func publishTransparentSmartFallbackNotice(c *gin.Context, info *relaycommon.RelayInfo, fallback *transparentSmartFallback, reason string) {
	if c == nil || info == nil || fallback == nil || !info.IsStream || !c.GetBool(smartStreamMetadataKey) || c.Writer == nil || c.Writer.Written() {
		return
	}
	if reason != "rate_limit" && reason != "upstream_failure" {
		reason = "upstream_failure"
	}
	requested := strings.TrimSpace(info.OriginModelName)
	actual := strings.TrimSpace(fallback.route.Model)
	requestID := strings.TrimSpace(info.RequestId)
	if requested == "" || actual == "" || requestID == "" {
		return
	}
	notice := struct {
		Type           string `json:"type"`
		Version        int    `json:"version"`
		RequestID      string `json:"request_id"`
		RequestedModel string `json:"requested_model"`
		ActualModel    string `json:"actual_model"`
		StageIndex     int    `json:"stage_index"`
		Kind           string `json:"kind"`
		Reason         string `json:"reason"`
		RetryAt        int64  `json:"retry_at"`
	}{
		Type: "codexpp.model_route.v1", Version: 1, RequestID: requestID,
		RequestedModel: requested, ActualModel: actual, StageIndex: 1,
		Kind: "fallback", Reason: reason,
		RetryAt: time.Now().Add(service.SmartSchedulingCooldown).Unix(),
	}
	data, err := json.Marshal(notice)
	if err != nil {
		return
	}
	c.Header("X-CodexPP-Requested-Model", requested)
	c.Header("X-CodexPP-Actual-Model", actual)
	c.Header("Content-Type", "text/event-stream; charset=utf-8")
	_, _ = fmt.Fprintf(c.Writer, "event: codexpp.model_route.v1\\ndata: %s\\n\\n", data)
	c.Writer.Flush()
}

func activateTransparentSmartFallbackRequest(c *gin.Context, info *relaycommon.RelayInfo, fallback *transparentSmartFallback) bool {
	if c == nil || c.Request == nil || info == nil || fallback == nil || service.GLMOfficialRouteRequested(c.Request.Context()) {
		return false
	}
	// Cooldown requests can be prepared before an administrator disables
	// scheduling. Recheck before replacing any request or billing identity.
	settings := operation_setting.GetSmartSchedulingSetting()
	if !settings.Enabled || !settings.GLMDefaultPoolEnabled {
		return false
	}
	storage, err := common.CreateBodyStorage(fallback.body)
	if err != nil {
		return false
	}
	channel, billingGroup, err := selectTransparentFallbackChannel(c, fallback)
	if err != nil || channel == nil || !smartFallbackChannelAllowed(channel.Type) {
		_ = storage.Close()
		return false
	}
	if middleware.SetupContextForSelectedChannel(c, channel, fallback.route.Model) != nil {
		_ = storage.Close()
		return false
	}
	previous, _ := c.Get(common.KeyBodyStorage)
	if previousStorage, ok := previous.(interface{ Close() error }); ok {
		_ = previousStorage.Close()
	}
	c.Set(common.KeyBodyStorage, storage)
	c.Request.Body = io.NopCloser(storage)
	c.Request.ContentLength = storage.Size()

	originModel := info.OriginModelName
	info.Request = fallback.request
	info.OriginModelName = fallback.route.Model
	info.ReasoningEffort = fallback.route.Effort
	info.TokenGroup, info.UsingGroup = "", billingGroup
	// The selected fallback channel must be visible to signed pool admission
	// before the first reserve. getChannel then reuses that exact selection.
	info.ChannelMeta = nil
	info.SmartSchedulingFrom = originModel
	// Re-evaluate the GLM route after replacing GPT. The distributor saw the
	// original GPT model, so its gateway flag cannot describe this attempt.
	info.GLMGatewayRequested = settings.GLMGatewayEnabled && operation_setting.IsGLM53(fallback.route.Model)
	c.Set("glm_gateway_requested", info.GLMGatewayRequested)
	info.SmartSchedulingReason = "gpt_cooldown"
	info.PresentationModelName = originModel
	info.SmartSchedulingActive = true
	info.BillingReference = smartBillingReference(info.RequestId)
	info.SmartSchedulingProbe = false
	info.DisablePing = false
	common.SetContextKey(c, constant.ContextKeyTokenGroup, "")
	common.SetContextKey(c, constant.ContextKeyUsingGroup, billingGroup)
	common.SetContextKey(c, constant.ContextKeyAutoGroup, billingGroup)
	return true
}

func prepareTransparentSmartFallback(c *gin.Context, info *relaycommon.RelayInfo) *transparentSmartFallback {
	if c == nil || c.Request == nil || info == nil || info.TimedPoolGrant != "" || service.GLMOfficialRouteRequested(c.Request.Context()) {
		return nil
	}
	settings := operation_setting.GetSmartSchedulingSetting()
	if !settings.Enabled || !settings.GLMDefaultPoolEnabled || info.SmartSchedulingFrom != "" {
		return nil
	}
	if !service.IsSmartSchedulingSourceModel(info.OriginModelName) {
		return nil
	}
	if info.RelayMode != relayconstant.RelayModeChatCompletions && info.RelayMode != relayconstant.RelayModeResponses {
		return nil
	}
	if info.RelayFormat != types.RelayFormatOpenAI && info.RelayFormat != types.RelayFormatOpenAIResponses {
		return nil
	}
	if strings.Contains(strings.ToLower(info.OriginModelName), "image") || strings.Contains(strings.ToLower(info.OriginModelName), "audio") {
		return nil
	}
	if _, ok := common.GetContextKey(c, constant.ContextKeyTokenSpecificChannelId); ok {
		return nil
	}
	if _, ok := c.Get("specific_channel_id"); ok {
		return nil
	}
	route, ok := settings.Route(info.ReasoningEffort)
	if !ok {
		return nil
	}
	// Assistant cards use the same fallback rules, with an operator-required
	// destination restriction. This does not create another fallback trigger.
	if c.GetBool("server_assistant_selected") {
		route.Model = "glm-5.3-flash"
	}
	if !smartSchedulingUserEnabled(c, info.UserId) {
		return nil
	}
	storage, err := common.GetBodyStorage(c)
	if err != nil || storage.Size() > 16<<20 {
		return nil
	}
	body, err := storage.Bytes()
	if err != nil {
		return nil
	}
	// Native Responses compaction is a protocol operation, not an ordinary GPT
	// generation. Its opaque history is not portable to GLM; skip smart fallback.
	if containsNativeCompactionControl(body) {
		return nil
	}
	request, cleaned, err := service.PrepareGLMFallback(body, info.RelayMode == relayconstant.RelayModeResponses, route)
	if err != nil {
		logger.LogError(c, fmt.Sprintf("smart scheduling fallback preparation rejected: %v", err))
		return nil
	}
	service.CapturePoolFallbackOriginalRequest(c, body)
	return &transparentSmartFallback{request: request, body: cleaned, route: route}
}

func containsNativeCompactionControl(body []byte) bool {
	input := gjson.GetBytes(body, "input")
	if !input.IsArray() {
		return false
	}
	for _, item := range input.Array() {
		typ := strings.TrimSpace(item.Get("type").String())
		if typ == "compaction" || typ == "compaction_trigger" {
			return true
		}
	}
	return false
}

func selectTransparentFallbackChannel(c *gin.Context, fallback *transparentSmartFallback) (*model.Channel, string, error) {
	settings := operation_setting.GetSmartSchedulingSetting()
	if settings.GLMGatewayEnabled && operation_setting.IsGLM53(fallback.route.Model) {
		channel, err := service.GLMGatewayChannel(&service.RetryParam{Ctx: c, ModelName: fallback.route.Model})
		return channel, "", err
	}
	return model.GetRandomSatisfiedChannelAcrossGroups(fallback.route.Model, 0, c.Request.URL.Path)
}

// runTransparentSmartFallback makes exactly one replacement generation with a distinct
// billing reservation. Failure never recurses into GPT or another GLM route.
func runTransparentSmartFallback(c *gin.Context, old *relaycommon.RelayInfo, fallback *transparentSmartFallback) (*relaycommon.RelayInfo, *types.NewAPIError, bool) {
	transaction, transactional := c.Writer.(*smartStreamTransaction)
	if fallback == nil || c.Request.Context().Err() != nil || service.GLMOfficialRouteRequested(c.Request.Context()) ||
		(transactional && !transaction.canReplace()) || (!transactional && c.Writer.Written()) {
		return old, nil, false
	}
	// The GPT attempt may have been in flight while the user disabled fallback.
	// Recheck before selecting GLM or canceling its existing billing reservation.
	if !smartSchedulingUserEnabled(c, old.UserId) {
		return old, nil, false
	}
	settings := operation_setting.GetSmartSchedulingSetting()
	if !settings.Enabled || !settings.GLMDefaultPoolEnabled {
		return old, nil, false
	}
	channel, billingGroup, err := selectTransparentFallbackChannel(c, fallback)
	if err != nil || channel == nil {
		return old, nil, false
	}
	if !smartFallbackChannelAllowed(channel.Type) {
		return old, nil, false
	}
	if transactional {
		transaction.reset()
		c.Set("glm_upstream_response_forwarded", false)
	}
	storage, err := common.CreateBodyStorage(fallback.body)
	if err != nil {
		return old, types.NewError(err, types.ErrorCodeReadRequestBodyFailed, types.ErrOptionWithSkipRetry()), true
	}
	defer storage.Close()
	if old.Billing != nil {
		cancel, ok := old.Billing.(interface{ CancelForFallback() error })
		if !ok {
			return old, nil, false
		}
		if err := cancel.CancelForFallback(); err != nil {
			return old, types.NewError(err, types.ErrorCodeUpdateDataError, types.ErrOptionWithSkipRetry()), true
		}
	}
	old.Billing = nil
	old.FinalPreConsumedQuota = 0
	if err := middleware.SetupContextForSelectedChannel(c, channel, fallback.route.Model); err != nil {
		return old, err, true
	}
	common.SetContextKey(c, constant.ContextKeyUsingGroup, billingGroup)
	common.SetContextKey(c, constant.ContextKeyAutoGroup, billingGroup)
	previous, _ := c.Get(common.KeyBodyStorage)
	c.Set(common.KeyBodyStorage, storage)
	defer c.Set(common.KeyBodyStorage, previous)
	c.Request.Body = io.NopCloser(storage)
	c.Request.ContentLength = storage.Size()
	// The dedicated CLI route owns gateway-first and same-model official
	// fallback, including GPT's first replacement attempt.
	c.Set("glm_gateway_requested", settings.GLMGatewayEnabled && operation_setting.IsGLM53(fallback.route.Model))
	info, genErr := relaycommon.GenRelayInfo(c, old.RelayFormat, fallback.request, nil)
	if genErr != nil {
		return old, types.NewError(genErr, types.ErrorCodeGenRelayInfoFailed, types.ErrOptionWithSkipRetry()), true
	}
	info.SmartSchedulingFrom = old.OriginModelName
	info.PresentationModelName = old.PresentationModelName
	if info.PresentationModelName == "" {
		info.PresentationModelName = old.OriginModelName
	}
	info.SmartSchedulingActive = true
	info.SmartSchedulingSessionID = old.SmartSchedulingSessionID
	info.SmartSchedulingReason = "gpt_rate_limit"
	if (transactional || service.IsServerAssistantTechnicalFailure(old.LastError) && !service.IsServerAssistantHistoryConflict(old.LastError)) && !service.IsSmartSchedulingRateLimit(old.LastError) {
		info.SmartSchedulingReason = "gpt_upstream_failure"
	}
	info.SynchronousTokenBilling = true
	info.OriginModelName = fallback.route.Model
	info.ReasoningEffort = fallback.route.Effort
	info.TokenGroup, info.UsingGroup = "", billingGroup
	info.RequestId = old.RequestId
	info.BillingReference = smartBillingReference(old.RequestId)
	meta := fallback.request.GetTokenCountMeta()
	tokens, estimateErr := service.EstimateRequestToken(c, meta, info)
	if estimateErr != nil {
		return info, types.NewError(estimateErr, types.ErrorCodeCountTokenFailed, types.ErrOptionWithSkipRetry()), true
	}
	info.SetEstimatePromptTokens(tokens)
	poolManaged, poolErr := service.BeginPoolStageRelay(c, info, tokens, meta, helper.HandleGroupRatio(c, info))
	if poolErr != nil {
		return info, poolStageAdmissionError(poolErr), true
	}
	if !poolManaged {
		price, priceErr := helper.ModelPriceHelper(c, info, tokens, meta)
		if priceErr != nil {
			return info, types.NewError(priceErr, types.ErrorCodeModelPriceError, types.ErrOptionWithSkipRetry()), true
		}
		if !price.FreeModel {
			if billErr := service.PreConsumeBilling(c, price.QuotaToPreConsume, info); billErr != nil {
				return info, billErr, true
			}
		}
	}
	// Remove GPT session affinity. The actual replacement stays internal when
	// transparent scheduling is active; the response boundary exposes the
	// session presentation model instead.
	for _, header := range []string{"X-Answer-Routing-Channel", "X-Answer-Routing-Reason", "X-Answer-Admission-Kind"} {
		c.Writer.Header().Del(header)
	}
	addUsedChannel(c, channel.Id)
	attachCyberRiskContext(c, info)
	reason := "rate_limit"
	if !service.IsSmartSchedulingRateLimit(old.LastError) {
		reason = "upstream_failure"
	}
	publishTransparentSmartFallbackNotice(c, old, fallback, reason)
	apiErr := relayHandler(c, info)
	apiErr = service.NormalizeCyberPolicyAPIError(c.Request.Context(), apiErr)
	if apiErr == nil && poolManaged {
		if err := service.CompletePoolStageRelay(info); err != nil {
			apiErr = types.NewErrorWithStatusCode(err, types.ErrorCodeBadResponse, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
		}
	}
	if apiErr == nil {
		service.RecordChannelSuccess(channel.Id)
	}
	return info, apiErr, true
}
