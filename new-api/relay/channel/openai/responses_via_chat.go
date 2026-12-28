package openai

import (
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/relayconvert"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

func OaiChatToResponsesHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	if info != nil && info.GLMToolCodec != nil {
		return glmResponsesHandler(c, info, resp, true)
	}
	if resp == nil || resp.Body == nil {
		return nil, types.NewOpenAIError(fmt.Errorf("invalid response"), types.ErrorCodeBadResponse, http.StatusInternalServerError)
	}
	defer service.CloseResponseBodyGracefully(resp)

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		logOpenAIConversionTrace(c, "chat_to_responses.response", info, "provider_to_openai", 0, "read", nil, nil, err)
		return nil, types.NewOpenAIError(err, types.ErrorCodeReadResponseBodyFailed, http.StatusInternalServerError)
	}
	chatBody := append([]byte(nil), body...)
	service.ObserveTeamProviderUsage(c, chatBody)

	var chatResp dto.OpenAITextResponse
	if err := common.Unmarshal(body, &chatResp); err != nil {
		logOpenAIConversionTrace(c, "chat_to_responses.response", info, "provider_to_openai", 0, "decode", chatBody, nil, err)
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}
	if oaiError := chatResp.GetOpenAIError(); oaiError != nil && oaiError.Type != "" {
		return nil, types.WithOpenAIError(*oaiError, resp.StatusCode)
	}

	responseID := helper.GetResponseID(c)
	responsesResp, usage, err := service.ChatCompletionsResponseToResponsesResponse(&chatResp, responseID)
	if err != nil {
		logOpenAIConversionTrace(c, "chat_to_responses.response", info, "provider_to_openai", 0, "convert", chatBody, nil, err)
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}
	if usage == nil || usage.TotalTokens == 0 {
		text := service.ExtractOutputTextFromResponses(responsesResp)
		usage = service.ResponseText2Usage(c, text, info.UpstreamModelName, info.GetEstimatePromptTokens())
		responsesResp.Usage = relayconvert.UsageFromChatUsage(usage)
	}
	responsesResp.Model = info.ClientModelName(responsesResp.Model)

	responseBody, err := common.Marshal(responsesResp)
	if err != nil {
		logOpenAIConversionTrace(c, "chat_to_responses.response", info, "provider_to_openai", 0, "encode", chatBody, nil, err)
		return nil, types.NewOpenAIError(err, types.ErrorCodeJsonMarshalFailed, http.StatusInternalServerError)
	}
	logOpenAIConversionTrace(c, "chat_to_responses.response", info, "provider_to_openai", 0, "complete", chatBody, responseBody, nil)
	if info != nil && (info.SmartSchedulingActive || info.ContextSummaryResponseObserver != nil) && (info.SmartSchedulingSessionID != "" || info.ContextSummaryResponseObserver != nil) {
		if recordErr := service.ObserveCompletedRelayResponse(info, responseBody, true); recordErr != nil {
			logger.LogDebug(c, "failed to record smart session converted Responses output: "+recordErr.Error())
		}
	}

	service.IOCopyBytesGracefully(c, resp, responseBody)
	return usage, nil
}

func OaiChatToResponsesStreamHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	if info != nil && info.GLMToolCodec != nil {
		return glmResponsesStreamHandler(c, info, resp, true)
	}
	if resp == nil || resp.Body == nil {
		return nil, types.NewOpenAIError(fmt.Errorf("invalid response"), types.ErrorCodeBadResponse, http.StatusInternalServerError)
	}
	defer service.CloseResponseBodyGracefully(resp)

	responseID := helper.GetResponseID(c)
	state := relayconvert.NewChatToResponsesStreamState(responseID, info.UpstreamModelName)
	state.Model = info.ClientModelName(info.UpstreamModelName)
	streamErr := (*types.NewAPIError)(nil)
	completedResponse := false
	finishedChoice := false
	incompleteChoice := false
	finishReason := ""
	var completedPayload *dto.OpenAIResponsesResponse
	var pendingDone []relayconvert.ChatToResponsesStreamEvent
	sequence := 0

	sendEvent := func(event relayconvert.ChatToResponsesStreamEvent) bool {
		data, err := common.Marshal(event.Payload)
		if err != nil {
			streamErr = types.NewOpenAIError(err, types.ErrorCodeJsonMarshalFailed, http.StatusInternalServerError)
			return false
		}
		if err := helper.ResponseChunkData(c, dto.ResponsesStreamResponse{Type: event.Type}, string(data)); err != nil {
			streamErr = types.NewOpenAIError(err, types.ErrorCodeBadResponse, http.StatusInternalServerError)
			return false
		}
		sequence++
		logOpenAIConversionTrace(c, "chat_to_responses.sse", info, "provider_to_openai", sequence, event.Type, nil, data, nil)
		if event.Type == "response.completed" && event.Payload.Response != nil {
			completedResponse = true
			completedPayload = event.Payload.Response
		}
		return true
	}

	helper.StreamScannerHandler(c, resp, info, func(data string, sr *helper.StreamResult) {
		if streamErr != nil {
			sr.Stop(streamErr)
			return
		}

		service.ObserveTeamProviderUsage(c, []byte(data))
		var errorResp dto.OpenAITextResponse
		if err := common.UnmarshalJsonStr(data, &errorResp); err == nil {
			if oaiError := errorResp.GetOpenAIError(); oaiError != nil && oaiError.Type != "" {
				streamErr = types.WithOpenAIError(*oaiError, resp.StatusCode)
				sr.Stop(streamErr)
				return
			}
		}

		var chunk dto.ChatCompletionsStreamResponse
		if err := common.UnmarshalJsonStr(data, &chunk); err != nil {
			logOpenAIConversionTrace(c, "chat_to_responses.sse", info, "provider_to_openai", sequence+1, "decode", []byte(data), nil, err)
			logger.LogError(c, "failed to unmarshal chat stream response: "+err.Error())
			streamErr = types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
			sr.Stop(streamErr)
			return
		}
		logOpenAIConversionTrace(c, "chat_to_responses.sse", info, "provider_to_openai", sequence+1, "input", []byte(data), nil, nil)
		if len(chunk.Choices) > 1 || len(chunk.Choices) == 1 && chunk.Choices[0].Index != 0 {
			streamErr = types.NewOpenAIError(fmt.Errorf("Responses conversion requires one Chat choice with index zero"), types.ErrorCodeBadResponseBody, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
			sr.Stop(streamErr)
			return
		}
		for _, choice := range chunk.Choices {
			if choice.FinishReason == nil || strings.TrimSpace(*choice.FinishReason) == "" {
				continue
			}
			if finishReason != "" && finishReason != *choice.FinishReason {
				streamErr = types.NewOpenAIError(fmt.Errorf("Chat finish reason changed after completion"), types.ErrorCodeBadResponseBody, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
				sr.Stop(streamErr)
				return
			}
			switch *choice.FinishReason {
			case "stop", "tool_calls", "function_call", "length", "content_filter":
				finishedChoice = true
				finishReason = *choice.FinishReason
				incompleteChoice = incompleteChoice || *choice.FinishReason == "length" || *choice.FinishReason == "content_filter"
			default:
				streamErr = types.NewOpenAIError(fmt.Errorf("invalid chat finish reason %q", *choice.FinishReason), types.ErrorCodeBadResponseBody, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
				sr.Stop(streamErr)
				return
			}
		}

		events, err := relayconvert.ChatCompletionsStreamChunkToResponsesEvents(&chunk, state)
		if err != nil {
			streamErr = types.NewOpenAIError(err, types.ErrorCodeBadResponse, http.StatusInternalServerError)
			sr.Stop(streamErr)
			return
		}
		for _, event := range events {
			// Do not make a tool executable before the transport has finished
			// cleanly. A later scanner error must not turn a partial stream into
			// a successful tool result.
			if strings.HasSuffix(event.Type, ".done") {
				pendingDone = append(pendingDone, event)
				continue
			}
			if !sendEvent(event) {
				sr.Stop(streamErr)
				return
			}
		}
	})

	if streamErr != nil {
		return nil, FailResponsesStream(c, info, responseID, streamErr)
	}
	streamCompleted := info != nil && info.StreamStatus != nil && !info.StreamStatus.HasErrors() &&
		(info.StreamStatus.EndReason == relaycommon.StreamEndReasonDone || info.StreamStatus.EndReason == relaycommon.StreamEndReasonEOF)
	if !finishedChoice || !streamCompleted {
		return nil, FailResponsesStream(c, info, responseID, nil)
	}

	usage := state.Usage
	if usage == nil || usage.TotalTokens == 0 {
		usage = service.ResponseText2Usage(c, state.UsageText(), info.UpstreamModelName, info.GetEstimatePromptTokens())
		state.Usage = relayconvert.UsageFromChatUsage(usage)
	}

	for _, event := range append(pendingDone, relayconvert.FinalizeChatCompletionsStreamToResponses(state)...) {
		if incompleteChoice && IsExecutableToolCompletion(event) {
			continue
		}
		if !sendEvent(event) {
			return nil, streamErr
		}
	}
	if completedResponse && streamCompleted && completedPayload != nil &&
		info != nil && (info.SmartSchedulingActive || info.ContextSummaryResponseObserver != nil) && (info.SmartSchedulingSessionID != "" || info.ContextSummaryResponseObserver != nil) {
		if canonicalBody, marshalErr := common.Marshal(completedPayload); marshalErr != nil {
			logger.LogDebug(c, "failed to marshal smart session Chat-to-Responses stream output: "+marshalErr.Error())
		} else if recordErr := service.ObserveCompletedRelayResponse(info, canonicalBody, true); recordErr != nil {
			logger.LogDebug(c, "failed to record smart session Chat-to-Responses stream output: "+recordErr.Error())
		}
	}
	if completedPayload != nil {
		if canonicalBody, marshalErr := common.Marshal(completedPayload); marshalErr != nil {
			logOpenAIConversionTrace(c, "chat_to_responses.response", info, "provider_to_openai", sequence, "complete", nil, nil, marshalErr)
		} else {
			logOpenAIConversionTrace(c, "chat_to_responses.response", info, "provider_to_openai", sequence, "complete", nil, canonicalBody, nil)
		}
	}

	return usage, nil
}

// IsExecutableToolCompletion identifies events that can cause a Responses
// client to execute a tool. Incomplete/filtered generations must not emit them.
func IsExecutableToolCompletion(event relayconvert.ChatToResponsesStreamEvent) bool {
	if event.Type == "response.function_call_arguments.done" || event.Type == "response.custom_tool_call_input.done" {
		return true
	}
	return event.Type == "response.output_item.done" && event.Payload.Item != nil &&
		(event.Payload.Item.Type == "function_call" || event.Payload.Item.Type == "custom_tool_call")
}

// FailResponsesStream preserves a failed terminal contract for
// Responses clients after a provider stream ends without a usable completion.
// Shared by Chat and Gemini conversions so neither emits executable tool-done
// events or commits a canonical response after a truncated stream.
func FailResponsesStream(c *gin.Context, info *relaycommon.RelayInfo, responseID string, apiErr *types.NewAPIError) *types.NewAPIError {
	if apiErr == nil {
		apiErr = types.WithOpenAIError(types.OpenAIError{Type: "upstream_protocol_error", Code: "upstream_stream_incomplete", Message: "Upstream stream ended before a valid terminal response"}, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
	}
	provider := apiErr.ToOpenAIError()
	if info != nil && info.StreamStatus != nil {
		info.StreamStatus.RecordError(apiErr.Error())
		info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonHandlerStop, apiErr)
	}
	if c != nil && c.Request != nil && c.Request.Context().Err() == nil {
		data, err := common.Marshal(map[string]any{
			"type": "response.failed", "response": map[string]any{
				"id": responseID, "status": "failed", "error": provider, "output": []any{},
			},
		})
		if err == nil {
			_ = helper.ResponseChunkData(c, dto.ResponsesStreamResponse{Type: "response.failed"}, string(data))
		}
	}
	if c != nil && c.Writer.Written() {
		// Existing relay error handling suppresses an additional JSON envelope
		// when the conversion boundary already supplied the terminal SSE.
		c.Set("glm_upstream_response_forwarded", true)
	}
	return apiErr
}
