package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/errorregression"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// ContextSummaryModelRequest is constructed only by an admitted server-side
// summary job. It is deliberately not a public relay request or free-model flag.
type ContextSummaryModelRequest struct {
	ChannelID                                   int
	Model, ReasoningEffort, Instructions, Input string
	MaxOutputTokens                             uint
	Deadline                                    time.Time
	// BeforeSend admits the sole attempt after preflight. Only the server job
	// supplies this callback; it is never parsed from a client request.
	BeforeSend         func() error
	InternalCapability *ContextSummaryCapability
}

type ContextSummaryModelResult struct {
	Text, ActualModel string
	ChannelID         int
	Usage             *dto.Usage
	Producer          model.ContextSummaryProducerIdentity
	// Set only after verifying a bound CPA receipt, never from HTTP status alone.
	VerifiedZeroDispatch bool
}

// Sent includes an uncertain write. Such an attempt must retain its durable
// allowance claim; OutcomeUnknown must never be treated as a not-sent retry.
type ContextSummaryModelError struct {
	Code           string
	StatusCode     int
	Sent           bool
	OutcomeUnknown bool
	Err            error
}

func (e *ContextSummaryModelError) Error() string { return e.Code + ": " + e.Err.Error() }
func (e *ContextSummaryModelError) Unwrap() error { return e.Err }

type contextSummaryTransportDependencies struct {
	channel func(int, bool) (*model.Channel, error)
	client  func(string) (*http.Client, error)
}

// RunContextSummaryModel performs one private, tool-free provider call. It never
// reserves/settles user wallet, token or subscription quota. Its caller owns the
// durable authorization, per-session allowance and platform cost ledger.
// CPA pool channels are unavailable here until they support an authenticated
// platform-funded purpose; omitting their billing capability is not a bypass.
func RunContextSummaryModel(c *gin.Context, request ContextSummaryModelRequest) (ContextSummaryModelResult, error) {
	return runContextSummaryModelUsing(c, request, contextSummaryTransportDependencies{
		channel: model.GetChannelById, client: service.GetHttpClientWithProxy,
	})
}

func runContextSummaryModelUsing(parent *gin.Context, request ContextSummaryModelRequest, deps contextSummaryTransportDependencies) (result ContextSummaryModelResult, failure error) {
	result.ChannelID, result.ActualModel = request.ChannelID, request.Model
	var wrote, received atomic.Bool
	fail := func(code string, status int, err error) (ContextSummaryModelResult, error) {
		return result, &ContextSummaryModelError{Code: code, StatusCode: status, Sent: wrote.Load(), OutcomeUnknown: wrote.Load() && !received.Load(), Err: err}
	}
	if parent == nil || parent.Request == nil || common.GetContextKeyInt(parent, constant.ContextKeyUserId) <= 0 {
		return fail("context_summary_owner_required", http.StatusUnauthorized, errors.New("authenticated summary owner is required"))
	}
	if request.ChannelID <= 0 || strings.TrimSpace(request.Model) == "" || request.Model != strings.TrimSpace(request.Model) || strings.TrimSpace(request.Instructions) == "" || strings.TrimSpace(request.Input) == "" || len(request.Input)+len(request.Instructions) > 512<<10 || request.MaxOutputTokens == 0 || request.MaxOutputTokens > 16384 {
		return fail("context_summary_request_invalid", http.StatusBadRequest, errors.New("summary input or output budget is invalid"))
	}
	if request.Deadline.IsZero() || !request.Deadline.After(time.Now()) || request.Deadline.After(time.Now().Add(180*time.Second)) {
		return fail("context_summary_deadline_invalid", http.StatusBadRequest, errors.New("summary deadline must be within 180 seconds"))
	}
	if err := parent.Request.Context().Err(); err != nil {
		return fail("context_summary_cancelled", http.StatusRequestTimeout, err)
	}
	selected, err := deps.channel(request.ChannelID, true)
	if err != nil || selected == nil || selected.Status != common.ChannelStatusEnabled {
		return fail("context_summary_channel_unavailable", http.StatusServiceUnavailable, errors.New("configured summary channel is unavailable"))
	}
	available := false
	for _, name := range selected.GetModels() {
		available = available || name == request.Model
	}
	if !available {
		return fail("context_summary_model_unavailable", http.StatusServiceUnavailable, errors.New("configured channel does not expose the requested summary model"))
	}
	if plan, configured, routeErr := prepareContextSummaryCPA(parent, selected, request); configured || routeErr != nil {
		if routeErr != nil {
			return fail("context_summary_cpa_unavailable", http.StatusServiceUnavailable, routeErr)
		}
		return runContextSummaryCPA(parent, selected, request, plan, deps)
	}
	if request.InternalCapability != nil && request.InternalCapability.Purpose == model.ContextSummaryAdvanced {
		// Advanced invocations are platform-funded only. A missing or removed
		// signed route can never fall through to a user-selected native channel.
		return fail("context_summary_cpa_unavailable", http.StatusServiceUnavailable, errors.New("advanced summary requires a configured platform CPA route"))
	}
	// A configured New API channel is not proof of the physical upstream owner.
	// A configured New API route is not a physical provider receipt, but its
	// selected channel is still the only trusted owner identity available for
	// deciding whether a native opaque checkpoint may stay on the same route.
	// Persist this identity so a later cross-channel projection can distinguish
	// same-route continuation from a foreign provider state.
	result.Producer = model.ContextSummaryProducerIdentity{Kind: "newapi_route", ProviderID: strconv.Itoa(selected.Id), StageIndex: -1}
	if err = validateContextSummaryTarget(selected.GetBaseURL()); err != nil {
		return fail("context_summary_route_unavailable", http.StatusServiceUnavailable, err)
	}
	// Inherit cancellation and deadline, never trusted TeamRun/assistant/pool
	// capabilities or arbitrary context values from the business generation.
	ctx, cancel := context.WithDeadline(context.Background(), request.Deadline)
	defer cancel()
	stop := context.AfterFunc(parent.Request.Context(), cancel)
	defer stop()
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		WroteHeaders:         func() { wrote.Store(true) },
		WroteRequest:         func(httptrace.WroteRequestInfo) { wrote.Store(true) },
		GotFirstResponseByte: func() { received.Store(true) },
	})
	envelope, err := privateContextSummaryPayload(request, contextSummaryMessageInput)
	if err != nil {
		return fail("context_summary_request_invalid", http.StatusBadRequest, err)
	}
	payload := &envelope.request
	writer := &webRoundWriter{ResponseWriter: parent.Writer, header: make(http.Header)}
	child := &gin.Context{Request: (&http.Request{Method: http.MethodPost, URL: &url.URL{Path: "/v1/responses"}, Header: make(http.Header)}).WithContext(ctx), Writer: writer}
	child.Request.Header.Set("Content-Type", "application/json")
	child.Set(contextCompactionPrivateRound, true)
	common.SetContextKey(child, constant.ContextKeyUserId, common.GetContextKeyInt(parent, constant.ContextKeyUserId))
	common.SetContextKey(child, constant.ContextKeyAnswerUserID, common.GetContextKeyString(parent, constant.ContextKeyAnswerUserID))
	common.SetContextKey(child, constant.ContextKeyOriginalModel, request.Model)
	common.SetContextKey(child, common.RequestIdKey, common.NewRequestId())
	key, index, keyErr := selected.GetNextEnabledKey()
	if keyErr != nil {
		return fail("context_summary_channel_unavailable", http.StatusServiceUnavailable, keyErr)
	}
	common.SetContextKey(child, constant.ContextKeyChannelId, selected.Id)
	common.SetContextKey(child, constant.ContextKeyChannelType, selected.Type)
	common.SetContextKey(child, constant.ContextKeyChannelCreateTime, selected.CreatedTime)
	common.SetContextKey(child, constant.ContextKeyChannelBaseUrl, selected.GetBaseURL())
	common.SetContextKey(child, constant.ContextKeyChannelKey, key)
	common.SetContextKey(child, constant.ContextKeyChannelIsMultiKey, selected.ChannelInfo.IsMultiKey)
	common.SetContextKey(child, constant.ContextKeyChannelMultiKeyIndex, index)
	common.SetContextKey(child, constant.ContextKeyChannelModelMapping, selected.GetModelMapping())
	common.SetContextKey(child, constant.ContextKeyChannelSetting, selected.GetSetting())
	common.SetContextKey(child, constant.ContextKeyChannelOtherSetting, selected.GetOtherSettings())
	common.SetContextKey(child, constant.ContextKeyChannelParamOverride, map[string]interface{}{})
	common.SetContextKey(child, constant.ContextKeyChannelHeaderOverride, map[string]interface{}{})
	if selected.OpenAIOrganization != nil {
		common.SetContextKey(child, constant.ContextKeyChannelOrganization, *selected.OpenAIOrganization)
	}
	child.Set("api_version", selected.Other)
	if selected.Type == constant.ChannelTypeVertexAi {
		child.Set("region", selected.Other)
	}
	info := relaycommon.GenRelayInfoResponses(child, payload)
	info.InitChannelMeta(child)
	info.DisablePing, info.GLMGatewayPrivateRound = true, true
	info.ReasoningEffort = request.ReasoningEffort
	info.ServerWebUsageCollector = func(usage *dto.Usage) { result.Usage = usage }
	if service.IsPoolStageCandidate(info) {
		return fail("context_summary_route_unavailable", http.StatusServiceUnavailable, errors.New("pool channel has no platform-funded summary capability"))
	}
	if err = helper.ModelMappedHelper(child, info, payload); err != nil {
		return fail("context_summary_model_unavailable", http.StatusServiceUnavailable, err)
	}
	result.ActualModel = info.UpstreamModelName
	if request.Model == "gpt-6-astra" && result.ActualModel != request.Model {
		return fail("context_summary_model_unavailable", http.StatusServiceUnavailable, errors.New("advanced summary must not map Astra to another model"))
	}
	adaptor := requestAdaptor(child, info)
	if adaptor == nil {
		return fail("context_summary_route_unavailable", http.StatusServiceUnavailable, errors.New("channel does not support summary responses"))
	}
	adaptor.Init(info)
	converted, err := adaptor.ConvertOpenAIResponsesRequest(child, info, *payload)
	if err != nil {
		return fail("context_summary_conversion_failed", http.StatusBadRequest, err)
	}
	wire, err := common.Marshal(converted)
	if err != nil {
		return fail("context_summary_conversion_failed", http.StatusBadRequest, err)
	}
	if err = validateCompactionSummaryOutbound(wire); err != nil {
		return fail("context_summary_conversion_failed", http.StatusBadRequest, err)
	}
	errorregression.Snapshot(parent.Request.Context(), "context_summary_transport_request", wire)
	endpoint, err := adaptor.GetRequestURL(info)
	if err != nil {
		return fail("context_summary_route_unavailable", http.StatusServiceUnavailable, err)
	}
	if err = validateContextSummaryTarget(endpoint); err != nil {
		return fail("context_summary_route_unavailable", http.StatusServiceUnavailable, err)
	}
	outbound, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(wire))
	if err != nil {
		return fail("context_summary_request_invalid", http.StatusBadRequest, err)
	}
	if err = adaptor.SetupRequestHeader(child, &outbound.Header, info); err != nil {
		return fail("context_summary_request_invalid", http.StatusBadRequest, err)
	}
	outbound.Header.Set("Content-Type", "application/json")
	client, err := deps.client(info.ChannelSetting.Proxy)
	if err != nil || client == nil {
		return fail("context_summary_transport_unavailable", http.StatusServiceUnavailable, errors.New("configured summary HTTP client is unavailable"))
	}
	isolated := *client
	isolated.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	if ctx.Err() != nil {
		return fail("context_summary_cancelled", http.StatusRequestTimeout, ctx.Err())
	}
	if request.BeforeSend != nil {
		if err = request.BeforeSend(); err != nil {
			return fail("context_summary_dispatch_rejected", http.StatusConflict, err)
		}
	}
	response, err := isolated.Do(outbound)
	if err != nil {
		return fail("context_summary_transport_failed", http.StatusBadGateway, err)
	}
	defer response.Body.Close()
	received.Store(true)
	providerBody, readErr := io.ReadAll(io.LimitReader(response.Body, (1<<20)+1))
	if readErr != nil {
		errorregression.Snapshot(parent.Request.Context(), "context_summary_transport_response", providerBody)
		return fail("context_summary_incomplete", http.StatusBadGateway, readErr)
	}
	errorregression.Snapshot(parent.Request.Context(), "context_summary_transport_response", providerBody)
	response.Body = io.NopCloser(bytes.NewReader(providerBody))
	if response.StatusCode != http.StatusOK {
		code, upstream := contextSummaryPrivateHTTPError(response)
		return fail(code, response.StatusCode, upstream)
	}
	// A hostile or malformed provider cannot grow a private response without a
	// bound. The normal adaptor keeps provider protocol and measured usage.
	if len(providerBody) > 1<<20 {
		return fail("context_summary_incomplete", http.StatusBadGateway, errors.New("summary provider response exceeds 1 MiB"))
	}
	var providerReceipt struct {
		Model string `json:"model"`
		Usage *struct {
			OutputDetails struct {
				ReasoningTokens int `json:"reasoning_tokens"`
			} `json:"output_tokens_details"`
		} `json:"usage"`
	}
	_ = common.Unmarshal(providerBody, &providerReceipt)
	if providerReceipt.Model != "" {
		result.ActualModel = providerReceipt.Model
	}
	response.Body = io.NopCloser(bytes.NewReader(providerBody))
	usage, upstream := adaptor.DoResponse(child, response, info)
	if measured, ok := usage.(*dto.Usage); ok {
		result.Usage = measured
		if providerReceipt.Usage != nil && providerReceipt.Usage.OutputDetails.ReasoningTokens >= 0 {
			result.Usage.CompletionTokenDetails.ReasoningTokens = providerReceipt.Usage.OutputDetails.ReasoningTokens
		}
	}
	if upstream != nil {
		return fail(fmt.Sprint(upstream.ToOpenAIError().Code), upstream.StatusCode, upstream)
	}
	if ctx.Err() != nil {
		return fail("context_summary_interrupted", http.StatusGatewayTimeout, ctx.Err())
	}
	if writer.err != nil {
		return fail("context_summary_incomplete", http.StatusBadGateway, writer.err)
	}
	terminal, err := serverWebRoundResponse(writer.body.Bytes())
	if err != nil {
		return fail("context_summary_incomplete", http.StatusBadGateway, err)
	}
	if result.Text, err = completedCompactionText(terminal); err != nil {
		return fail("context_summary_incomplete", http.StatusBadGateway, err)
	}
	if result.Usage == nil || result.Usage.TotalTokens <= 0 {
		return fail("context_summary_usage_missing", http.StatusBadGateway, errors.New("completed summary has no measured usage"))
	}
	if request.Model == "gpt-6-astra" && result.ActualModel != request.Model {
		result.Text = ""
		return fail("context_summary_model_changed", http.StatusBadGateway, errors.New("provider returned a different advanced summary model"))
	}
	return result, nil
}

// Ordinary relay error handling can log malformed provider bodies. Summary
// errors must retain only classification; even an upstream echo of the source
// or a credential must never enter normal logs or the durable job status.
func contextSummaryPrivateHTTPError(response *http.Response) (string, error) {
	code := "upstream_http_error"
	raw, err := io.ReadAll(io.LimitReader(response.Body, (1<<20)+1))
	if err == nil && len(raw) <= 1<<20 {
		var value struct {
			Error struct {
				Code any    `json:"code"`
				Type string `json:"type"`
			} `json:"error"`
		}
		if json.Unmarshal(raw, &value) == nil {
			candidate := ""
			if text, ok := value.Error.Code.(string); ok {
				candidate = text
			}
			if candidate == "" {
				candidate = value.Error.Type
			}
			valid := candidate != "" && len(candidate) <= 128
			for _, r := range candidate {
				if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-' || r == '.' || r == ':') {
					valid = false
					break
				}
			}
			if valid {
				code = candidate
			}
		}
	}
	return code, fmt.Errorf("summary upstream HTTP %d (%s)", response.StatusCode, code)
}

// Direct provider routes only. A private/public CPA hostname must be rejected
// by the server channel allowlist as well; URL shape alone is not authority.
func validateContextSummaryTarget(raw string) error {
	endpoint, err := url.Parse(raw)
	if err != nil || endpoint == nil || endpoint.Scheme != "https" || endpoint.Hostname() == "" || endpoint.User != nil || endpoint.Fragment != "" {
		return errors.New("summary requires an operator-configured HTTPS provider endpoint")
	}
	host := strings.ToLower(endpoint.Hostname())
	if host == "localhost" || host == "cli-proxy-api" || host == "cliproxyapi" || host == "host.docker.internal" || !strings.Contains(host, ".") {
		return errors.New("internal relay requires a separate platform-funded summary capability")
	}
	if address := net.ParseIP(host); address != nil && (address.IsPrivate() || address.IsLoopback() || address.IsUnspecified() || address.IsLinkLocalUnicast()) {
		return errors.New("internal relay requires a separate platform-funded summary capability")
	}
	return nil
}
