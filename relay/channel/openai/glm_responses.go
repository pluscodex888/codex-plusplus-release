package openai

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/pkg/glmbridge"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

func glmBridgeError(err error) *types.NewAPIError {
	var protocol *glmbridge.Error
	if errors.As(err, &protocol) {
		return types.WithOpenAIError(types.OpenAIError{
			Type: "upstream_protocol_error", Code: protocol.Code, Message: protocol.Message,
		}, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
	}
	return types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
}

func glmResponsesHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response, chat bool) (*dto.Usage, *types.NewAPIError) {
	if resp == nil || resp.Body == nil {
		return nil, glmBridgeError(errors.New("invalid GLM response"))
	}
	defer service.CloseResponseBodyGracefully(resp)
	filtered := *resp
	filtered.Header = relaycommon.GLMResponseHeaders(resp.Header)
	resp = &filtered
	body, err := io.ReadAll(io.LimitReader(resp.Body, 32*1024*1024+1))
	if err != nil {
		return nil, glmBridgeError(err)
	}
	if len(body) > 32*1024*1024 {
		return nil, glmBridgeError(errors.New("GLM response exceeds size limit"))
	}
	// Claude and other function-only providers also use this bridge. Capture
	// the signed CPA bytes before tool restoration or JSON normalization.
	body = service.ObserveClientHistoryPoolNativeResponse(c, body, false)
	service.ObserveTeamProviderUsage(c, body)
	if failure := glmResponseFailure(body, false); failure != nil {
		// Business failures are provider envelopes, not malformed completions.
		// Keep the original HTTP status and every structured error field.
		body, failure = glmNormalizePolicyFailure(c, body, failure)
		service.IOCopyBytesGracefully(c, resp, body)
		c.Set("glm_upstream_response_forwarded", true)
		return glmFailureUsage(body, false), failure
	}
	if info.GLMToolCodec == nil {
		return nil, glmBridgeError(errors.New("missing GLM request tool codec"))
	}
	if chat {
		body, err = info.GLMToolCodec.ChatResponse(body, helper.GetResponseID(c), info.UpstreamModelName)
		if err != nil {
			return nil, glmBridgeError(err)
		}
	}
	body, err = info.GLMToolCodec.RestoreResponse(body)
	if err != nil {
		return nil, glmBridgeError(err)
	}
	body, err = restoreResponsesClientModel(body, info, false)
	if err != nil {
		return nil, glmBridgeError(err)
	}
	if role := service.TeamRoleRelayFromContext(c.Request.Context()); chat && role != nil {
		body, err = role.RestoreResponseMetadata(body, false)
		if err != nil {
			return nil, glmBridgeError(err)
		}
	}
	failure := glmResponseFailure(body, false)
	if failure != nil {
		service.IOCopyBytesGracefully(c, resp, body)
		c.Set("glm_upstream_response_forwarded", true)
		return glmFailureUsage(body, false), failure
	}
	service.BindClientHistoryPoolNativeResponse(c, body, false)
	markCompatibilityImageBilling(c, body, false)
	// Both native Responses and Chat-only providers now have a restored
	// Responses body. Commit only a verified terminal success: Chat length /
	// content-filter finishes become incomplete after conversion, and must not
	// overwrite the last usable transcript with partial tool arguments.
	if (info.SmartSchedulingActive || info.ContextSummaryResponseObserver != nil) && (info.SmartSchedulingSessionID != "" || info.ContextSummaryResponseObserver != nil) {
		// Provider compaction items can have string content. Only the terminal
		// status is needed here; decoding unrelated items as text arrays loses
		// a valid completion and its exact-byte observer.
		var terminal struct {
			Status json.RawMessage `json:"status"`
		}
		if common.Unmarshal(body, &terminal) == nil && responseStatusIsCompleted(&dto.OpenAIResponsesResponse{Status: terminal.Status}) {
			if recordErr := service.ObserveCompletedRelayResponse(info, body, true); recordErr != nil {
				return nil, glmBridgeError(recordErr)
			}
		}
	}
	if role := service.TeamRoleRelayFromContext(c.Request.Context()); role != nil {
		role.ObserveBillingResponse(body)
	}
	service.IOCopyBytesGracefully(c, resp, body)
	return glmResponseUsage(body, false), nil
}

// This GLM-only bridge consumes full SSE frames. Native Responses and an
// explicitly selected Chat fallback share one canonical tool completion guard.
func glmResponsesStreamHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response, chat bool) (*dto.Usage, *types.NewAPIError) {
	if resp == nil || resp.Body == nil {
		return nil, glmBridgeError(errors.New("invalid GLM stream"))
	}
	defer service.CloseResponseBodyGracefully(resp)
	if info.GLMToolCodec == nil {
		return nil, glmBridgeError(errors.New("missing GLM request tool codec"))
	}
	for key, values := range relaycommon.GLMResponseHeaders(resp.Header) {
		if service.ShouldCopyUpstreamHeader(c, key, values) {
			c.Writer.Header()[key] = append([]string(nil), values...)
		}
	}
	helper.SetEventStreamHeaders(c)
	info.StreamStatus = relaycommon.NewStreamStatus()
	state := info.GLMToolCodec.NewStream()
	reader := glmbridge.NewFrameReader(resp.Body)
	chatState := info.GLMToolCodec.NewChatStream(helper.GetResponseID(c), info.UpstreamModelName)
	var failureContext responsesFailureContext
	usage := &dto.Usage{}
	var failureUsage *dto.Usage
	teamTerminalPending := false
	write := func(frame *glmbridge.Frame, data []byte, kind string) error {
		if role := service.TeamRoleRelayFromContext(c.Request.Context()); chat && role != nil {
			var err error
			data, err = role.RestoreResponseMetadata(data, true)
			if err != nil {
				return err
			}
		}
		info.SetFirstResponseTime()
		helper.ExtendWriteDeadline(c)
		if _, err := c.Writer.Write(frame.Encode(types.RedactQuotaErrorJSON(data), kind)); err != nil {
			return err
		}
		c.Writer.Flush()
		return nil
	}
	fail := func(err error, forwarded bool) (*dto.Usage, *types.NewAPIError) {
		info.StreamStatus.RecordError(err.Error())
		info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonHandlerStop, err)
		if !forwarded && c.Request.Context().Err() == nil {
			code := "glm_stream_incomplete"
			var protocol *glmbridge.Error
			if errors.As(err, &protocol) {
				code = protocol.Code
			}
			payload, _ := common.Marshal(map[string]any{"type": "error", "error": map[string]string{"type": "upstream_protocol_error", "code": code, "message": err.Error()}})
			terminal, marshalErr := failureContext.failedEvent(payload)
			if marshalErr == nil {
				_ = write(&glmbridge.Frame{}, terminal, "response.failed")
			}
		}
		if c.Writer.Written() {
			c.Set("glm_upstream_response_forwarded", true)
		}
		var provider *types.NewAPIError
		if errors.As(err, &provider) {
			return failureUsage, provider
		}
		return failureUsage, glmBridgeError(err)
	}
	for {
		if err := c.Request.Context().Err(); err != nil {
			return fail(err, false)
		}
		frame, err := reader.Next()
		if err != nil {
			if err == io.EOF {
				if chat {
					err = chatState.Finish()
				}
				if err == nil || err == io.EOF {
					err = state.Finish()
				}
			}
			if err == nil {
				info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonDone, nil)
				return usage, nil
			}
			return fail(err, false)
		}
		if frame.Data == nil {
			if err = write(frame, nil, frame.Event); err != nil {
				return fail(err, true)
			}
			continue
		}
		if teamTerminalPending {
			// After a valid terminal, only comments and the final DONE marker
			// may precede EOF. Never hide a second completion, late error or
			// truncated JSON by returning at the first terminal.
			if !bytes.Equal(bytes.TrimSpace(frame.Data), []byte("[DONE]")) {
				return fail(errors.New("team missing-usage stream has data after its terminal"), false)
			}
			continue
		}
		// The private attestation is outside the terminal response. Strip it
		// before any codec transform, retaining the original response digest.
		frame.Data = service.ObserveClientHistoryPoolNativeResponse(c, frame.Data, true)
		var original map[string]json.RawMessage
		service.ObserveTeamProviderUsage(c, frame.Data)
		parseErr := common.Unmarshal(frame.Data, &original)
		var originalKind string
		_ = common.Unmarshal(original["type"], &originalKind)
		failure := glmResponseFailure(frame.Data, true)
		providerFailed := parseErr == nil && failure != nil
		terminalFailure := originalKind == "response.failed" || originalKind == "response.incomplete"
		switch frame.Event {
		case "error", "response.error", "response.failed", "response.incomplete":
			providerFailed = true
			terminalFailure = frame.Event == "response.failed" || frame.Event == "response.incomplete"
			if failure == nil {
				// SSE event names and JSON error types are independent fields.
				// Classify using the event without overwriting the provider type.
				var provider types.OpenAIError
				if parseErr == nil && common.Unmarshal(frame.Data, &provider) == nil && (provider.Code != nil || provider.Message != "" || provider.Type != "") {
					failure = types.WithOpenAIError(provider, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
				} else {
					failure = glmBridgeError(fmt.Errorf("GLM upstream sent %s", frame.Event))
				}
			}
		}
		if providerFailed {
			failureUsage = glmFailureUsage(frame.Data, true)
			// Forward the original frame first. Compatibility failure events may
			// supplement it, but cannot replace error types, IDs or extensions.
			failureData, normalized := glmNormalizePolicyFailure(c, frame.Data, failure)
			failure = normalized
			if err = write(frame, failureData, frame.Event); err != nil {
				return fail(err, true)
			}
			failureContext.observe(failureData)
			if !terminalFailure {
				terminal, marshalErr := failureContext.failedEvent(failureData)
				if marshalErr == nil {
					if err = write(&glmbridge.Frame{}, terminal, "response.failed"); err != nil {
						return fail(err, true)
					}
				}
			}
			return fail(failure, true)
		}
		payloads := [][]byte{frame.Data}
		if chat {
			if !bytes.Equal(bytes.TrimSpace(frame.Data), []byte("[DONE]")) && (parseErr != nil || original["choices"] == nil) {
				if err = write(frame, frame.Data, frame.Event); err != nil {
					return fail(err, true)
				}
				continue
			}
			payloads, err = chatState.Push(frame.Data)
		} else if !bytes.Equal(bytes.TrimSpace(frame.Data), []byte("[DONE]")) {
			if !strings.HasPrefix(frame.Event, "response.") && !strings.HasPrefix(originalKind, "response.") {
				if err = write(frame, frame.Data, frame.Event); err != nil {
					return fail(err, true)
				}
				continue
			}
			if parseErr == nil && original != nil && original["type"] == nil && frame.Event != "" {
				original["type"], _ = common.Marshal(frame.Event)
				payloads[0], err = common.Marshal(original)
			}
		}
		if err != nil {
			return fail(err, false)
		}
		for _, payload := range payloads {
			transformed, transformErr := state.TransformEvent(payload)
			if transformErr != nil {
				return fail(transformErr, false)
			}
			for i, out := range transformed {
				out, err = restoreResponsesClientModel(out, info, true)
				if err != nil {
					return fail(err, false)
				}
				service.BindClientHistoryPoolNativeResponse(c, out, true)
				var event struct {
					Type string `json:"type"`
				}
				if common.Unmarshal(out, &event) != nil {
					return fail(errors.New("invalid transformed GLM event"), false)
				}
				failureContext.observe(out)
				envelope := frame
				if i > 0 || chat && !bytes.Equal(payload, payloads[0]) {
					envelope = &glmbridge.Frame{}
				}
				if err = write(envelope, out, event.Type); err != nil {
					return fail(err, true)
				}
				if failure := glmResponseFailure(out, true); failure != nil {
					failureUsage = glmFailureUsage(out, true)
					if event.Type == "error" || event.Type == "response.error" {
						terminal, marshalErr := failureContext.failedEvent(out)
						if marshalErr == nil {
							_ = write(&glmbridge.Frame{}, terminal, "response.failed")
						}
					}
					return fail(failure, true)
				}
				if event.Type == "response.completed" || event.Type == "response.done" {
					completed := event.Type == "response.completed"
					if event.Type == "response.done" {
						var terminal dto.ResponsesStreamResponse
						if common.Unmarshal(out, &terminal) == nil {
							completed = responseStatusIsCompleted(terminal.Response)
						}
					}
					if completed && (info.SmartSchedulingActive || info.ContextSummaryResponseObserver != nil) && (info.SmartSchedulingSessionID != "" || info.ContextSummaryResponseObserver != nil) {
						var completed struct {
							Response json.RawMessage `json:"response"`
						}
						if common.Unmarshal(out, &completed) == nil && len(completed.Response) > 0 {
							if recordErr := service.ObserveCompletedRelayResponse(info, completed.Response, true); recordErr != nil {
								return fail(recordErr, false)
							}
						}
					}
					usage = glmResponseUsage(out, true)
					if completed {
						markCompatibilityImageBilling(c, out, true)
					}
					if role := service.TeamRoleRelayFromContext(c.Request.Context()); role != nil && role.RequiresMissingUsageStreamEnd() {
						teamTerminalPending = true
						continue
					}
					info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonDone, nil)
					return usage, nil
				}
			}
		}
	}
}

// Decode only image metering fields. Other provider history items can contain
// string content or future fields that are intentionally opaque to this bridge.
func markCompatibilityImageBilling(c *gin.Context, body []byte, stream bool) {
	if stream {
		var event struct {
			Response json.RawMessage `json:"response"`
		}
		if common.Unmarshal(body, &event) != nil {
			return
		}
		body = event.Response
	}
	var response struct {
		Output []struct {
			Type    string `json:"type"`
			Quality string `json:"quality"`
			Size    string `json:"size"`
		} `json:"output"`
	}
	if common.Unmarshal(body, &response) != nil {
		return
	}
	for _, item := range response.Output {
		if item.Type == dto.ResponsesOutputTypeImageGenerationCall {
			markImageGenerationBilling(c, &dto.OpenAIResponsesResponse{Output: []dto.ResponsesOutput{{Type: item.Type, Quality: item.Quality, Size: item.Size}}})
			return
		}
	}
}

// Cyber-policy warnings are the existing deliberate exception to raw-error
// passthrough. Keep its idempotent accounting and update only the message; all
// provider codes, types, parameters, IDs and unknown fields retain their values.
func glmNormalizePolicyFailure(c *gin.Context, data []byte, failure *types.NewAPIError) ([]byte, *types.NewAPIError) {
	if !service.IsCyberPolicyAPIError(failure) {
		return data, failure
	}
	failure = service.NormalizeCyberPolicyAPIError(c.Request.Context(), failure)
	var root map[string]json.RawMessage
	if common.Unmarshal(data, &root) != nil || root == nil {
		return data, failure
	}
	parent := root
	var response map[string]json.RawMessage
	if common.Unmarshal(root["response"], &response) == nil && response != nil && response["error"] != nil && strings.TrimSpace(string(response["error"])) != "null" {
		parent = response
	} else {
		response = nil
	}
	message, err := common.Marshal(failure.ToOpenAIError().Message)
	if err != nil {
		return data, failure
	}
	var detail map[string]json.RawMessage
	if common.Unmarshal(parent["error"], &detail) == nil && detail != nil {
		detail["message"] = message
		parent["error"], err = common.Marshal(detail)
	} else {
		parent["message"] = message
	}
	if err != nil {
		return data, failure
	}
	if response != nil {
		root["response"], err = common.Marshal(response)
		if err != nil {
			return data, failure
		}
	}
	updated, err := common.Marshal(root)
	if err != nil {
		return data, failure
	}
	return updated, failure
}

func glmResponseFailure(data []byte, stream bool) *types.NewAPIError {
	var root map[string]json.RawMessage
	if common.Unmarshal(data, &root) != nil {
		return glmBridgeError(errors.New("invalid GLM response JSON"))
	}
	var kind, status string
	_ = common.Unmarshal(root["type"], &kind)
	response := root
	if stream && root["response"] != nil {
		_ = common.Unmarshal(root["response"], &response)
	}
	_ = common.Unmarshal(response["status"], &status)
	rawError := response["error"]
	if rawError == nil || string(rawError) == "null" {
		rawError = root["error"]
	}
	if rawError != nil && string(rawError) != "null" {
		var provider types.OpenAIError
		if common.Unmarshal(rawError, &provider) == nil && (provider.Message != "" || provider.Code != nil || provider.Type != "") {
			return types.WithOpenAIError(provider, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
		}
		return glmBridgeError(fmt.Errorf("GLM upstream error: %s", rawError))
	}
	if kind == "error" || kind == "response.error" || strings.HasSuffix(kind, "_error") || root["code"] != nil && root["message"] != nil && root["choices"] == nil && root["output"] == nil {
		var provider types.OpenAIError
		if common.Unmarshal(data, &provider) == nil && (provider.Message != "" || provider.Code != nil || provider.Type != "") {
			return types.WithOpenAIError(provider, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
		}
	}
	if status == "failed" || status == "incomplete" || kind == "response.failed" || kind == "response.incomplete" || kind == "error" || kind == "response.error" {
		return glmBridgeError(fmt.Errorf("GLM response did not complete (%s%s)", kind, status))
	}
	return nil
}

// A failed native compact can still have measured supplier usage. Keep it for
// settlement without treating the failure as a usable summary or tool result.
// Missing or malformed counts remain unknown; the success helper's empty usage
// fallback must not turn an unmeasured failure into a confirmed zero-cost call.
func glmFailureUsage(data []byte, stream bool) *dto.Usage {
	var terminal struct {
		Status string `json:"status"`
		Usage  *struct {
			Input   *int `json:"input_tokens"`
			Output  *int `json:"output_tokens"`
			Total   *int `json:"total_tokens"`
			Details *struct {
				Cached *int `json:"cached_tokens"`
			} `json:"input_tokens_details"`
		} `json:"usage"`
	}
	raw := data
	if stream {
		var event struct {
			Response json.RawMessage `json:"response"`
		}
		if common.Unmarshal(data, &event) != nil {
			return nil
		}
		raw = event.Response
	}
	if common.Unmarshal(raw, &terminal) != nil || (terminal.Status != "failed" && terminal.Status != "incomplete") {
		return nil
	}
	u := terminal.Usage
	if u == nil || u.Input == nil || u.Output == nil || *u.Input < 0 || *u.Output < 0 || (u.Total != nil && *u.Total < 0) {
		return nil
	}
	if u.Details != nil && u.Details.Cached != nil && (*u.Details.Cached < 0 || *u.Details.Cached > *u.Input) {
		return nil
	}
	usage := glmResponseUsage(data, stream)
	if u.Total == nil {
		usage.TotalTokens = usage.PromptTokens + usage.CompletionTokens
		if usage.TotalTokens < 0 {
			return nil
		}
	}
	return usage
}

func glmResponseUsage(data []byte, stream bool) *dto.Usage {
	var response dto.OpenAIResponsesResponse
	if stream {
		var event dto.ResponsesStreamResponse
		_ = common.Unmarshal(data, &event)
		if event.Response != nil {
			response = *event.Response
		}
	} else {
		_ = common.Unmarshal(data, &response)
	}
	usage := &dto.Usage{}
	if response.Usage != nil {
		usage.UsageSource = response.Usage.UsageSource
		usage.TokensEstimated = response.Usage.TokensEstimated
		usage.CacheTokensUnknown = response.Usage.CacheTokensUnknown
		usage.EstimatedCachedTokens = response.Usage.EstimatedCachedTokens
		usage.PromptTokens = response.Usage.InputTokens
		usage.CompletionTokens = response.Usage.OutputTokens
		usage.TotalTokens = response.Usage.TotalTokens
		if response.Usage.InputTokensDetails != nil {
			usage.PromptTokensDetails.CachedTokens = response.Usage.InputTokensDetails.CachedTokens
		}
	}
	return usage
}
