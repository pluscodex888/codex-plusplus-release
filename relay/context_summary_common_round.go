package relay

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/pkg/claudecompact"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

const contextSummaryCommonPaidRoundKey = "context_summary_common_paid_round"

type ContextSummaryCommonPaidRoundSpec struct {
	RequestID        string
	BeforeDispatch   func(context.Context, string) error
	DispatchMaxBytes int64
	// Internal native operation; never selected by a public request header.
	ClaudeNative bool
	// Capture this Claude child's actual final pool credential domain. This
	// offer has no older native alternative and cannot authorize another call.
	PoolNative *service.ClientHistoryPoolNativeSpec
}

type ContextSummaryCommonPaidRoundResult struct {
	// RawResponse is the complete accepted terminal object encoded as JSON,
	// including when the private upstream used SSE. Text is not a quality proof.
	RawResponse, Text                       []byte
	Usage                                   *dto.Usage
	Producer                                service.ContextSummaryProducerIdentity
	Info                                    *relaycommon.RelayInfo
	Dispatched, Attempted, BillingConfirmed bool
	PoolNative                              *service.ClientHistoryPoolNativeEvidence
}

// RunContextSummaryCommonPaidRound performs one independently reserved ordinary
// Responses generation. The caller freezes sources/route, owns durable lane
// deduplication and publishes only after its summary/protection checks succeed.
// No public response, server history snapshot or retry is created here.
func RunContextSummaryCommonPaidRound(c *gin.Context, parent *relaycommon.RelayInfo, request *dto.OpenAIResponsesRequest, spec ContextSummaryCommonPaidRoundSpec) (ContextSummaryCommonPaidRoundResult, *types.NewAPIError) {
	settle := settleCommonSummaryUsage
	if spec.ClaudeNative {
		settle = func(c *gin.Context, info *relaycommon.RelayInfo, usage *dto.Usage) error {
			return settleContextSummaryChildUsage(c, info, usage, "claude native")
		}
	}
	return runContextSummaryCommonPaidRoundUsing(c, parent, request, spec, nativeDualRoundDependencies{
		round: ResponsesHelper, estimate: service.EstimateRequestToken,
		beginPool: service.BeginPoolCommonSummaryRound, price: helper.ModelPriceHelper,
		preconsume: service.PreConsumeBilling, settle: settle,
		producer: service.ContextSummaryProducerIdentityForRelay,
	})
}

func runContextSummaryCommonPaidRoundUsing(c *gin.Context, parent *relaycommon.RelayInfo, request *dto.OpenAIResponsesRequest, spec ContextSummaryCommonPaidRoundSpec, deps nativeDualRoundDependencies) (result ContextSummaryCommonPaidRoundResult, failure *types.NewAPIError) {
	fail := func(err error, code string) *types.NewAPIError {
		return types.NewErrorWithStatusCode(err, types.ErrorCode(code), http.StatusBadGateway, types.ErrOptionWithSkipRetry())
	}
	if c == nil || c.Request == nil || parent == nil || parent.UserId <= 0 || request == nil ||
		spec.RequestID == "" || spec.RequestID == parent.RequestId || strings.TrimSpace(spec.RequestID) != spec.RequestID || len(spec.RequestID) > 128 ||
		spec.BeforeDispatch == nil || spec.DispatchMaxBytes <= 0 || spec.DispatchMaxBytes > 64<<20 ||
		spec.PoolNative != nil && !spec.ClaudeNative ||
		c.GetBool(contextSummaryCommonPaidRoundKey) || c.GetBool(contextCompactionPrivateRound) {
		return result, fail(errors.New("invalid common child invocation"), "context_summary_common_child_invalid")
	}
	if err := c.Request.Context().Err(); err != nil {
		return result, fail(err, "context_compaction_interrupted")
	}
	data, frozen, err := freezeContextSummaryCommonRequest(request, spec.DispatchMaxBytes)
	if spec.ClaudeNative {
		data, frozen, err = freezeContextSummaryClaudeRequest(request, spec.DispatchMaxBytes)
	}
	if err != nil {
		return result, fail(err, "context_summary_common_request_invalid")
	}
	storage, err := common.CreateBodyStorage(data)
	if err != nil {
		return result, fail(err, "context_summary_common_request_invalid")
	}
	defer storage.Close()
	ctx, cancel := context.WithTimeout(c.Request.Context(), 180*time.Second)
	defer cancel()
	child, next, state := newContextSummaryPaidChild(c, parent, spec.RequestID)
	child.Request = child.Request.Clone(ctx)
	if !spec.ClaudeNative {
		// This ordinary generation is a private summary task, not a turn in
		// the user's assistant conversation. Reuse existing identity fields
		// with a stable invocation-specific value; native lanes keep their
		// original session/domain. Clone prevents mutation of parent headers.
		session := "common-summary-" + contextSummaryWireHash([]byte(spec.RequestID))
		child.Request.Header.Set("Session_id", session)
		child.Request.Header.Set("X-CodexPP-Session-Id", session)
	}
	child.Request.URL.Path = "/v1/responses"
	child.Request.Body, child.Request.ContentLength = io.NopCloser(bytes.NewReader(data)), int64(len(data))
	child.Set(common.KeyBodyStorage, storage)
	child.Set(contextSummaryCommonPaidRoundKey, true)
	child.Set(ContextCompactionRequestKey, false)
	child.Set(contextCompactionNativeRound, false)
	if spec.ClaudeNative {
		child.Request.Header.Set("Anthropic-Beta", claudecompact.BetaHeader)
		child.Set("context_claude_native_compaction", true)
		if spec.PoolNative != nil {
			poolSpec := *spec.PoolNative
			poolSpec.RequestID = spec.RequestID
			poolSpec.ProjectNative, poolSpec.ProjectCandidates = nil, nil
			if installErr := service.InstallClientHistoryPoolNative(child, poolSpec); installErr != nil {
				return result, fail(installErr, "context_summary_claude_pool_capture_invalid")
			}
		}
	}
	common.SetContextKey(child, constant.ContextKeyChannelParamOverride, map[string]interface{}{})
	writer := &webRoundWriter{ResponseWriter: c.Writer, header: make(http.Header)}
	child.Writer = writer
	next.Request, next.RelayMode, next.RelayFormat = frozen, relayconstant.RelayModeResponses, types.RelayFormatOpenAIResponses
	next.RequestURLPath, next.IsStream, next.GLMGatewayPrivateRound = "/v1/responses", true, true
	next.GLMToolCodec, next.SmartSchedulingSessionID = nil, ""
	var claudeTerminal []byte
	claudeTerminalInvalid := false
	if spec.ClaudeNative {
		// The pool proof binds the adaptor's exact terminal bytes. Re-encoding
		// its JSON object would change that identity even with equal content.
		next.ContextSummaryResponseObserver = func(body []byte, responses bool) {
			if !responses || len(body) == 0 || len(body) > 64<<20 || claudeTerminal != nil {
				claudeTerminalInvalid = true
				return
			}
			claudeTerminal = bytes.Clone(body)
		}
	}
	// A compact selector is an internal derivative only on its exact operation.
	// Ordinary model IDs ending with the same text are never silently rewritten.
	if parent.RelayMode == relayconstant.RelayModeResponsesCompact && parent.RequestURLPath == "/v1/responses/compact" {
		next.OriginModelName = strings.TrimSuffix(parent.OriginModelName, ratio_setting.CompactModelSuffix)
		// ResponsesHelper rebuilds ChannelMeta from this copied context before
		// mapping. Keep its ordinary wire model aligned with the child owner.
		common.SetContextKey(child, constant.ContextKeyOriginalModel, next.OriginModelName)
	}
	next.ReasoningEffort = ""
	if frozen.Reasoning != nil {
		next.ReasoningEffort = frozen.Reasoning.Effort
	}
	result.Info = next
	meta := frozen.GetTokenCountMeta()
	tokens, err := deps.estimate(child, meta, next)
	if err != nil || tokens < 0 {
		if err == nil {
			err = errors.New("invalid common prompt token estimate")
		}
		return result, fail(err, "context_summary_common_estimate_failed")
	}
	next.SetEstimatePromptTokens(tokens)
	pooled, err := deps.beginPool(parent, next)
	if err != nil {
		return result, fail(err, "context_summary_common_billing_admission_failed")
	}
	if !pooled {
		price, priceErr := deps.price(child, next, tokens, meta)
		if priceErr != nil {
			return result, fail(priceErr, "context_summary_common_price_failed")
		}
		if !price.FreeModel {
			if preErr := deps.preconsume(child, price.QuotaToPreConsume, next); preErr != nil {
				return result, preErr
			}
		}
	}
	next.ServerWebUsageCollector = func(actual *dto.Usage) {
		if actual != nil {
			// Adaptor callbacks report a cumulative terminal measurement, not
			// another billable invocation. Keep the latest complete measurement.
			result.Usage = nil
			addContextCompactionUsage(&result.Usage, actual)
		}
	}
	err = service.InstallClientHistoryDispatchGuard(child, spec.RequestID, spec.DispatchMaxBytes, func(callContext context.Context, digest string) error {
		if markErr := spec.BeforeDispatch(callContext, digest); markErr != nil {
			return markErr
		}
		result.Dispatched = true
		return nil
	})
	if err != nil {
		if next.Billing != nil {
			next.Billing.Refund(child)
		}
		return result, fail(err, "context_summary_common_dispatch_rejected")
	}
	upstreamErr := deps.round(child, next)
	result.Attempted = state.attempted || !state.entered || service.ClientHistoryDispatchMarkStarted(child)
	// Actual work is charged even if parsing/protection later rejects its text.
	// Unknown marks or sends do not become a refund or a new dispatch permission.
	if result.Usage != nil {
		if err = deps.settle(child, next, result.Usage); err != nil {
			return result, fail(err, "context_summary_common_settlement_failed")
		}
		result.BillingConfirmed = true
	} else if !result.Attempted && next.Billing != nil {
		next.Billing.Refund(child)
	}
	if upstreamErr != nil {
		return result, types.NewErrorWithStatusCode(upstreamErr, upstreamErr.GetErrorCode(), upstreamErr.StatusCode, types.ErrOptionWithSkipRetry())
	}
	if ctx.Err() != nil {
		return result, fail(ctx.Err(), "context_compaction_interrupted")
	}
	if !result.Dispatched || !result.BillingConfirmed {
		return result, fail(errors.New("common child dispatch or billing unconfirmed"), "context_summary_common_dispatch_unconfirmed")
	}
	if writer.err != nil || writer.Status() != http.StatusOK {
		return result, fail(errors.New("common child response incomplete"), "context_summary_common_incomplete")
	}
	response, err := serverWebRoundResponse(writer.body.Bytes())
	if err != nil {
		return result, fail(err, "context_summary_common_incomplete")
	}
	result.RawResponse, err = common.Marshal(response)
	if err != nil {
		return result, fail(err, "context_summary_common_incomplete")
	}
	if spec.ClaudeNative && (claudeTerminal != nil || claudeTerminalInvalid) {
		var observed map[string]any
		decodeErr := common.DecodeJsonStrict(claudeTerminal, &observed)
		canonical, encodeErr := common.Marshal(observed)
		if claudeTerminalInvalid || decodeErr != nil || encodeErr != nil || !bytes.Equal(canonical, result.RawResponse) {
			return result, fail(errors.New("Claude terminal response identity changed"), "context_summary_claude_response_binding_invalid")
		}
		result.RawResponse = claudeTerminal
	}
	text, err := completedCompactionText(response)
	if spec.ClaudeNative {
		block, blockErr := completedClaudeCompaction(response)
		err = blockErr
		if blockErr == nil {
			text = block.Content()
		}
	}
	if err != nil {
		return result, fail(err, "context_summary_common_incomplete")
	}
	result.Text = []byte(text)
	result.Producer, err = deps.producer(next)
	if err != nil {
		return result, fail(err, "context_summary_common_producer_unconfirmed")
	}
	if result.Producer.Kind == "newapi_route" && result.Producer.ProviderID == "" {
		result.Producer.ProviderID = strconv.Itoa(next.ChannelId)
	}
	if spec.ClaudeNative {
		if proof, ok := service.ClientHistoryPoolNativeReceipt(child, next, result.RawResponse); ok {
			result.PoolNative = &proof
		}
	}
	return result, nil
}

// This is the existing ordinary summary payload contract, not a general user
// request endpoint. Refuse inherited continuation, tools and extensions.
// Media is limited to the common plan's explicitly bound inline evidence;
// remote references, file bytes and video are never resolved by this child.
// instead of silently dropping them from the invocation's planned payload.
func freezeContextSummaryCommonRequest(request *dto.OpenAIResponsesRequest, limit int64) ([]byte, *dto.OpenAIResponsesRequest, error) {
	invalid := errors.New("common child requires a frozen summary request with bound evidence")
	raw, err := common.Marshal(request)
	if err != nil || int64(len(raw)) > limit {
		return nil, nil, invalid
	}
	var fields map[string]any
	if common.DecodeJsonStrict(raw, &fields) != nil {
		return nil, nil, invalid
	}
	for name := range fields {
		switch name {
		case "model", "input", "instructions", "max_output_tokens", "reasoning", "service_tier", "stream", "store", "tools":
		default:
			return nil, nil, invalid
		}
	}
	if strings.TrimSpace(request.Model) == "" || request.Stream == nil || !*request.Stream || request.MaxOutputTokens == nil ||
		*request.MaxOutputTokens == 0 || *request.MaxOutputTokens > contextCompactionOutputTokens || fields["store"] != false {
		return nil, nil, invalid
	}
	if instructions, ok := fields["instructions"].(string); !ok || strings.TrimSpace(instructions) == "" {
		return nil, nil, invalid
	}
	if tools, exists := fields["tools"]; exists {
		items, ok := tools.([]any)
		if !ok || len(items) != 0 {
			return nil, nil, invalid
		}
	}
	input, ok := fields["input"].([]any)
	if !ok || len(input) == 0 {
		return nil, nil, invalid
	}
	item, ok := input[0].(map[string]any)
	if !ok || len(item) != 2 || item["role"] != "user" {
		return nil, nil, invalid
	}
	switch content := item["content"].(type) {
	case string:
		if strings.TrimSpace(content) == "" || len(input) > 1 && !validClientCommonMediaInput(content, input[1:]) {
			return nil, nil, invalid
		}
	case []any:
		if len(input) != 1 || !validClientCommonMediaMessage(content) {
			return nil, nil, invalid
		}
	default:
		return nil, nil, invalid
	}
	var cloned dto.OpenAIResponsesRequest
	if common.DecodeJsonStrict(raw, &cloned) != nil {
		return nil, nil, invalid
	}
	return raw, &cloned, nil
}

func settleCommonSummaryUsage(c *gin.Context, info *relaycommon.RelayInfo, usage *dto.Usage) error {
	return settleContextSummaryChildUsage(c, info, usage, "common")
}
