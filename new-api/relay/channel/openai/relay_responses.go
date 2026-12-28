package openai

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

func OaiResponsesHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	if info != nil && info.GLMToolCodec != nil {
		return glmResponsesHandler(c, info, resp, false)
	}
	defer service.CloseResponseBodyGracefully(resp)

	// read response body
	var responsesResponse dto.OpenAIResponsesResponse
	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		logOpenAIConversionTrace(c, "responses.response", info, "provider_to_openai", 0, "read", nil, nil, err)
		return nil, types.NewOpenAIError(err, types.ErrorCodeReadResponseBodyFailed, http.StatusInternalServerError)
	}
	responseBody = service.ObserveClientHistoryPoolNativeResponse(c, responseBody, false)
	originalResponseBody := append([]byte(nil), responseBody...)
	service.ObserveTeamProviderUsage(c, originalResponseBody)
	logOpenAIConversionTrace(c, "responses.response.input", info, "provider_to_openai", 0, "input", originalResponseBody, nil, nil)
	err = common.Unmarshal(responseBody, &responsesResponse)
	if err != nil {
		logOpenAIConversionTrace(c, "responses.response.decode", info, "provider_to_openai", 0, "decode", originalResponseBody, nil, err)
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}
	if oaiError := responsesResponse.GetOpenAIError(); oaiError != nil && oaiError.Type != "" {
		return nil, types.WithOpenAIError(*oaiError, resp.StatusCode)
	}

	markImageGenerationBilling(c, &responsesResponse)
	if info != nil && (info.SmartSchedulingActive || info.ContextSummaryResponseObserver != nil) && (info.SmartSchedulingSessionID != "" || info.ContextSummaryResponseObserver != nil) {
		if err := service.ObserveCompletedRelayResponse(info, responseBody, true); err != nil {
			logger.LogDebug(c, "failed to record smart session Responses output: "+err.Error())
		}
	}
	responseBody, err = restoreResponsesClientModel(responseBody, info, false)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}
	service.BindClientHistoryPoolNativeResponse(c, responseBody, false)

	// 写入新的 response body
	if role := service.TeamRoleRelayFromContext(c.Request.Context()); role != nil {
		role.ObserveBillingResponse(responseBody)
	}
	responseBody = clientHistoryResponseBody(info, responseBody)
	if responseBody != nil {
		service.IOCopyBytesGracefully(c, resp, responseBody)
	} else {
		// Copy safe metadata without committing HTTP headers while the native
		// inline response awaits the ordinary parent's settlement.
		for name, values := range resp.Header {
			if len(values) > 0 && service.ShouldCopyUpstreamHeader(c, name, values) {
				c.Writer.Header().Set(name, values[0])
			}
		}
		c.Writer.Header().Del("Content-Length")
	}
	logOpenAIConversionTrace(c, "responses.response.output", info, "provider_to_openai", 0, "output", originalResponseBody, responseBody, nil)

	// compute usage
	usage := dto.Usage{}
	if responsesResponse.Usage != nil {
		usage.UsageSource = responsesResponse.Usage.UsageSource
		usage.TokensEstimated = responsesResponse.Usage.TokensEstimated
		usage.CacheTokensUnknown = responsesResponse.Usage.CacheTokensUnknown
		usage.EstimatedCachedTokens = responsesResponse.Usage.EstimatedCachedTokens
		usage.PromptTokens = responsesResponse.Usage.InputTokens
		usage.CompletionTokens = responsesResponse.Usage.OutputTokens
		usage.TotalTokens = responsesResponse.Usage.TotalTokens
		if responsesResponse.Usage.InputTokensDetails != nil {
			usage.PromptTokensDetails.CachedTokens = responsesResponse.Usage.InputTokensDetails.CachedTokens
		}
	}
	// 解析 Tools 用量
	// Preserve existing accounting for other built-in tools. Search alone must
	// be based on executed output, not the echoed tool catalog.
	if info != nil && info.ResponsesUsageInfo != nil {
		for _, tool := range responsesResponse.Tools {
			kind := common.Interface2String(tool["type"])
			if relaycommon.WebSearchPriceKey(kind) != "" {
				continue
			}
			if meter := info.ResponsesUsageInfo.BuiltInTools[kind]; meter != nil {
				meter.CallCount++
			}
		}
	}
	seen := relaycommon.NativeWebSearchCounter{}
	for index, item := range responsesResponse.Output {
		seen.Observe(info, item, fmt.Sprint(index))
	}
	return &usage, nil
}

// markImageGenerationBilling carries the provider's completed Responses image
// call into New API's normal quota settlement. This is also used by the
// Claude/Chat-to-Responses compatibility path, where the public protocol is
// not itself a Responses endpoint.
func markImageGenerationBilling(c *gin.Context, response *dto.OpenAIResponsesResponse) {
	if c == nil || response == nil || !response.HasImageGenerationCall() {
		return
	}
	c.Set("image_generation_call", true)
	c.Set("image_generation_call_quality", response.GetQuality())
	c.Set("image_generation_call_size", response.GetSize())
}

func OaiResponsesStreamHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	if info != nil && info.GLMToolCodec != nil {
		return glmResponsesStreamHandler(c, info, resp, false)
	}
	if resp == nil || resp.Body == nil {
		logger.LogError(c, "invalid response or response body")
		return nil, types.NewError(fmt.Errorf("invalid response"), types.ErrorCodeBadResponse)
	}

	defer service.CloseResponseBodyGracefully(resp)

	var usage = &dto.Usage{}
	defer finishClientHistoryResponse(c, info)
	var responseTextBuilder strings.Builder
	var failureContext responsesFailureContext
	searchCalls := relaycommon.NativeWebSearchCounter{}
	recordedSmartResponse := false
	terminalSeen := false
	teamMeasuredUsage := false
	identityGuard := responsesStreamIdentityGuard{}
	identityConflict := false
	var smartLateRateLimitErr *types.NewAPIError
	var terminalErr *types.NewAPIError
	sequence := 0
	recordSmartResponse := func(data []byte) {
		// The durable summary observer is independent of legacy smart routing.
		// Configured pool requests disable that routing but still need their
		// completed output registered for authenticated cross-model history.
		if recordedSmartResponse || info == nil || (info.ContextSummaryResponseObserver == nil && (!info.SmartSchedulingActive || info.SmartSchedulingSessionID == "")) {
			return
		}
		// DTOs used for metering are not a complete provider transcript. Keep
		// opaque reasoning/tool state and unknown fields for exact continuation.
		var envelope struct {
			Response json.RawMessage `json:"response"`
		}
		if err := common.Unmarshal(data, &envelope); err != nil || len(envelope.Response) == 0 {
			return
		}
		if recordErr := service.ObserveCompletedRelayResponse(info, envelope.Response, true); recordErr != nil {
			logger.LogDebug(c, "failed to record smart session Responses stream output: "+recordErr.Error())
		} else {
			recordedSmartResponse = true
		}
	}

	helper.StreamScannerHandler(c, resp, info, func(data string, sr *helper.StreamResult) {
		data = string(service.ObserveClientHistoryPoolNativeResponse(c, []byte(data), true))
		service.ObserveTeamProviderUsage(c, []byte(data))

		// 检查当前数据是否包含 completed 状态和 usage 信息
		var streamResponse dto.ResponsesStreamResponse
		sequence++
		logOpenAIConversionTrace(c, "responses.stream", info, "provider_to_openai", sequence, "input", []byte(data), nil, nil)
		if err := common.UnmarshalJsonStr(data, &streamResponse); err != nil {
			logOpenAIConversionTrace(c, "responses.stream", info, "provider_to_openai", sequence, "decode", []byte(data), nil, err)
			logger.LogError(c, "failed to unmarshal stream response: "+err.Error())
			sr.Error(err)
			return
		}
		normalized, err := restoreResponsesClientModel([]byte(data), info, true)
		if err != nil {
			sr.Error(err)
			return
		}
		service.BindClientHistoryPoolNativeResponse(c, normalized, true)
		data = string(normalized)
		logOpenAIConversionTrace(c, "responses.stream", info, "provider_to_openai", sequence, streamResponse.Type, []byte(data), normalized, nil)
		failureContext.observe(normalized)
		if identityErr := identityGuard.observe(streamResponse); identityErr != nil {
			identityConflict = true
			terminalErr = identityErr
			terminalSeen = true
			// A negotiated smart-stream transaction can discard the complete
			// provisional attempt at its reset boundary. Ordinary streams have
			// already delivered bytes, so append a terminal failure instead of
			// allowing a JSON error envelope to follow the SSE response.
			if !c.GetBool("codexpp_smart_stream") {
				if failed := responsesIdentityFailureEvent(&failureContext, identityErr); len(failed) > 0 {
					_ = sendResponsesStreamData(c, dto.ResponsesStreamResponse{Type: "response.failed"}, string(failed))
				}
				c.Set("glm_upstream_response_forwarded", true)
			}
			sr.Stop(identityErr)
			return
		}
		terminalErr = responsesTerminalError(normalized)
		// Startup probing stops once content has been delivered. For a request
		// that is still eligible for transparent fallback, the controller has
		// transactionally buffered this response. Preserve the structured error
		// so it can discard the partial GPT generation and run GLM instead of
		// forwarding the provider's terminal SSE to the client.
		if info.SmartSchedulingActive && info.SmartSchedulingFrom == "" {
			switch streamResponse.Type {
			case "error", "response.error", "response.failed", "response.incomplete":
				if service.ObserveSmartSchedulingStreamRateLimitForSession(data, info.UserId, info.AnswerUserID, info.SmartSchedulingSessionID, info.OriginModelName, time.Now()) && info.SmartSchedulingProbe {
					smartLateRateLimitErr = service.SmartSchedulingStreamRateLimitError(data)
				}
			}
		}
		if streamResponse.Item != nil {
			index := ""
			if streamResponse.OutputIndex != nil {
				index = fmt.Sprint(*streamResponse.OutputIndex)
			}
			searchCalls.Observe(info, *streamResponse.Item, index)
		}
		if streamResponse.Response != nil {
			for index, item := range streamResponse.Response.Output {
				searchCalls.Observe(info, item, fmt.Sprint(index))
			}
		}
		// Capture metering before forwarding: a disconnected client cannot erase
		// provider usage or search executions already received by the gateway.
		if streamResponse.Response != nil && streamResponse.Response.Usage != nil {
			measured := streamResponse.Response.Usage
			usage.UsageSource = measured.UsageSource
			usage.TokensEstimated = measured.TokensEstimated
			usage.CacheTokensUnknown = measured.CacheTokensUnknown
			usage.EstimatedCachedTokens = measured.EstimatedCachedTokens
			teamMeasuredUsage = service.TeamResponsesStreamHasMeasuredUsage([]byte(data))
			usage.PromptTokens = measured.InputTokens
			usage.CompletionTokens = measured.OutputTokens
			usage.TotalTokens = measured.TotalTokens
			if measured.InputTokensDetails != nil {
				usage.PromptTokensDetails = *measured.InputTokensDetails
			}
			usage.CompletionTokenDetails = measured.CompletionTokenDetails
		}
		if err := sendClientHistoryResponsesStreamData(c, info, streamResponse, data); err != nil {
			logger.LogError(c, "failed to write responses stream event: "+err.Error())
			sr.Stop(err)
			return
		}
		if terminalErr != nil {
			terminalSeen = true
			if streamResponse.Type == "error" || streamResponse.Type == "response.error" {
				if failed, err := failureContext.failedEvent(normalized); err == nil {
					_ = sendResponsesStreamData(c, dto.ResponsesStreamResponse{Type: "response.failed"}, string(failed))
				}
			}
			sr.Stop(fmt.Errorf("responses stream terminated: %s", terminalErr.Error()))
			return
		}
		switch streamResponse.Type {
		case "response.completed":
			terminalSeen = true
			if streamResponse.Response != nil {
				recordSmartResponse(normalized)
				if streamResponse.Response.Usage != nil {
					if streamResponse.Response.Usage.InputTokens != 0 {
						usage.PromptTokens = streamResponse.Response.Usage.InputTokens
					}
					if streamResponse.Response.Usage.OutputTokens != 0 {
						usage.CompletionTokens = streamResponse.Response.Usage.OutputTokens
					}
					if streamResponse.Response.Usage.TotalTokens != 0 {
						usage.TotalTokens = streamResponse.Response.Usage.TotalTokens
					}
					if streamResponse.Response.Usage.InputTokensDetails != nil {
						usage.PromptTokensDetails.CachedTokens = streamResponse.Response.Usage.InputTokensDetails.CachedTokens
					}
				}
				markImageGenerationBilling(c, streamResponse.Response)
			}
			sr.Done()
		case "response.done":
			terminalSeen = true
			if responseStatusIsCompleted(streamResponse.Response) {
				recordSmartResponse(normalized)
				if streamResponse.Response != nil && streamResponse.Response.Usage != nil {
					usage.PromptTokens = streamResponse.Response.Usage.InputTokens
					usage.CompletionTokens = streamResponse.Response.Usage.OutputTokens
					usage.TotalTokens = streamResponse.Response.Usage.TotalTokens
				}
			}
			sr.Done()
		case "error", "response.error":
			terminalSeen = true
			// Keep the original provider event above; append a terminal event for
			// Responses clients that otherwise mistake event:error for a bare EOF.
			failed, err := failureContext.failedEvent(normalized)
			if err == nil {
				err = sendResponsesStreamData(c, dto.ResponsesStreamResponse{Type: "response.failed"}, string(failed))
			}
			if err != nil {
				sr.Stop(err)
				return
			}
			sr.Stop(fmt.Errorf("responses stream terminated with %s", streamResponse.Type))
		case "response.failed", "response.incomplete":
			terminalSeen = true
			sr.Stop(fmt.Errorf("responses stream terminated with %s", streamResponse.Type))
		case "response.output_text.delta":
			// 处理输出文本
			responseTextBuilder.WriteString(streamResponse.Delta)

		}
	})
	finishClientHistoryResponse(c, info)
	if !terminalSeen && terminalErr == nil {
		if requestErr := c.Request.Context().Err(); requestErr != nil {
			// A canceled transport without a provider terminal is not a
			// successful generation. Preserve its typed cause before the
			// controller can turn an unconfirmed settlement into bad_response.
			// Do not invent terminal bytes for a caller that has disconnected.
			if c.Writer.Written() {
				c.Set("glm_upstream_response_forwarded", true)
			}
			return usage, types.NewOpenAIError(requestErr, types.ErrorCodeBadResponseBody, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
		}
	}
	if role := service.TeamRoleRelayFromContext(c.Request.Context()); role != nil && role.HasFixedPriceUsageException() && !teamMeasuredUsage {
		// The generic line scanner does not attest complete original SSE
		// frames. Reject before the legacy token estimator can convert absent
		// supplier measurements into fixed-price charge authority. Only the
		// GLM bridge's strict FrameReader supplies the new exception.
		return usage, types.NewError(fmt.Errorf("team missing-usage stream requires complete original frame evidence"), types.ErrorCodeBadResponseBody, types.ErrOptionWithSkipRetry())
	}
	if !terminalSeen && c.Request.Context().Err() == nil {
		// A transport EOF or [DONE] alone cannot commit a Responses turn.
		// Preserve any partial output but make the missing terminal explicit.
		failure := fmt.Errorf("Responses stream ended without a terminal event")
		payload := []byte(`{"type":"error","error":{"type":"upstream_protocol_error","code":"upstream_stream_incomplete","message":"Responses stream ended without a terminal event"}}`)
		terminalErr = responsesTerminalError(payload)
		if failed, err := failureContext.failedEvent(payload); err == nil {
			_ = sendResponsesStreamData(c, dto.ResponsesStreamResponse{Type: "response.failed"}, string(failed))
		}
		if info.StreamStatus != nil {
			info.StreamStatus.RecordError(failure.Error())
			info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonHandlerStop, failure)
		}
	}
	if smartLateRateLimitErr != nil {
		c.Set("glm_upstream_response_forwarded", true)
		return usage, smartLateRateLimitErr
	}
	if terminalErr != nil {
		// Legacy consumers already received the failure SSE; prevent appended
		// JSON or replay. Negotiated transactions may discard it and fall back.
		if !identityConflict {
			c.Set("glm_upstream_response_forwarded", true)
		}
		return usage, terminalErr
	}

	if usage.CompletionTokens == 0 {
		// 计算输出文本的 token 数量
		tempStr := responseTextBuilder.String()
		if len(tempStr) > 0 {
			// 非正常结束，使用输出文本的 token 数量
			completionTokens := service.CountTextToken(tempStr, info.UpstreamModelName)
			usage.CompletionTokens = completionTokens
		}
	}

	if usage.PromptTokens == 0 && usage.CompletionTokens != 0 {
		usage.PromptTokens = info.GetEstimatePromptTokens()
	}

	usage.TotalTokens = usage.PromptTokens + usage.CompletionTokens

	return usage, nil
}

// Preserve raw JSON fields, including provider extensions and large numeric IDs.
type responsesFailureContext struct {
	Response       json.RawMessage `json:"response"`
	SequenceNumber int64           `json:"sequence_number"`
}

func (s *responsesFailureContext) observe(data []byte) {
	var next responsesFailureContext
	if common.Unmarshal(data, &next) != nil {
		return
	}
	if next.SequenceNumber > s.SequenceNumber {
		s.SequenceNumber = next.SequenceNumber
	}
	if len(next.Response) != 0 && string(next.Response) != "null" {
		s.Response = next.Response
	}
}

func (s *responsesFailureContext) failedEvent(data []byte) ([]byte, error) {
	var event map[string]json.RawMessage
	if err := common.Unmarshal(data, &event); err != nil {
		return nil, err
	}
	response := map[string]json.RawMessage{}
	_ = common.Unmarshal(s.Response, &response)
	if response == nil {
		response = map[string]json.RawMessage{}
	}
	providerError := json.RawMessage(data)
	for _, candidate := range []json.RawMessage{response["error"], event["error"]} {
		if strings.HasPrefix(strings.TrimSpace(string(candidate)), "{") {
			providerError = candidate
			break
		}
	}
	if len(response["id"]) == 0 || string(response["id"]) == `""` || string(response["id"]) == "null" {
		response["id"], _ = common.Marshal("resp_proxy_error_" + uuid.NewString())
	}
	response["object"] = json.RawMessage(`"response"`)
	response["status"] = json.RawMessage(`"failed"`)
	response["error"] = providerError
	if response["output"] == nil {
		response["output"] = json.RawMessage(`[]`)
	}
	if response["created_at"] == nil {
		response["created_at"] = json.RawMessage(`0`)
	}
	return common.Marshal(map[string]any{
		"type": "response.failed", "response": response, "sequence_number": s.SequenceNumber + 1,
	})
}

// Restore the public model alias while retaining unknown provider and tool fields.
func restoreResponsesClientModel(data []byte, info *relaycommon.RelayInfo, stream bool) ([]byte, error) {
	if info == nil || (!info.ShouldExposePresentationModel() && (info.ChannelMeta == nil || !info.IsModelMapped || info.OriginModelName == "")) {
		return data, nil
	}
	var document map[string]json.RawMessage
	if err := common.Unmarshal(data, &document); err != nil {
		return nil, err
	}
	response := document
	if stream {
		raw, exists := document["response"]
		if !exists || string(raw) == "null" {
			return data, nil
		}
		response = nil
		if err := common.Unmarshal(raw, &response); err != nil {
			return nil, err
		}
	}
	if _, exists := response["model"]; !exists {
		return data, nil
	}
	actual := ""
	_ = common.Unmarshal(response["model"], &actual)
	modelName := actual
	if info.ShouldExposePresentationModel() {
		modelName = info.ClientModelName(actual)
	} else if info.OriginModelName != "" {
		modelName = info.OriginModelName
	}
	if modelName == "" || modelName == actual {
		return data, nil
	}
	model, err := common.Marshal(modelName)
	if err != nil {
		return nil, err
	}
	response["model"] = model
	if stream {
		raw, err := common.Marshal(response)
		if err != nil {
			return nil, err
		}
		document["response"] = raw
	}
	return common.Marshal(document)
}

// restoreChatClientModel applies the same presentation rule to Chat
// Completions JSON and SSE chunks. Keeping this at the canonical response
// boundary prevents a GLM/DeepSeek replacement from leaking through only one
// of the protocol conversion paths.
func restoreChatClientModel(data []byte, info *relaycommon.RelayInfo) ([]byte, error) {
	if info == nil || (!info.ShouldExposePresentationModel() && (info.ChannelMeta == nil || !info.IsModelMapped || info.OriginModelName == "")) {
		return data, nil
	}
	var document map[string]json.RawMessage
	if err := common.Unmarshal(data, &document); err != nil {
		return nil, err
	}
	if _, exists := document["model"]; !exists {
		return data, nil
	}
	actual := ""
	_ = common.Unmarshal(document["model"], &actual)
	modelName := actual
	if info.ShouldExposePresentationModel() {
		modelName = info.ClientModelName(actual)
	} else if info.OriginModelName != "" {
		modelName = info.OriginModelName
	}
	if modelName == "" || modelName == actual {
		return data, nil
	}
	encoded, err := common.Marshal(modelName)
	if err != nil {
		return nil, err
	}
	document["model"] = encoded
	return common.Marshal(document)
}

// RestoreChatClientModel applies the canonical model-presentation rule to a
// Chat Completions JSON document. Provider-specific Chat adapters (for
// example xAI/Grok) use this at their response boundary so JSON and SSE paths
// expose the same model identity as the native OpenAI adapter.
func RestoreChatClientModel(data []byte, info *relaycommon.RelayInfo) ([]byte, error) {
	return restoreChatClientModel(data, info)
}

// RestoreResponsesClientModel applies the same presentation rule to a
// Responses JSON document or a Responses SSE event envelope. Provider
// adapters that emit Responses directly use this at their final boundary.
func RestoreResponsesClientModel(data []byte, info *relaycommon.RelayInfo, stream bool) ([]byte, error) {
	return restoreResponsesClientModel(data, info, stream)
}
