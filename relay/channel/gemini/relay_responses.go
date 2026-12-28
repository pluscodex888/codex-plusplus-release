package gemini

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/pkg/glmbridge"
	"github.com/QuantumNous/new-api/relay/channel/openai"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/relayconvert"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

func GeminiResponsesHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	defer service.CloseResponseBodyGracefully(resp)

	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		relaycommon.LogConversionTrace(c, "gemini.response.convert", info, "gemini_to_openai", 0, responseBody, nil, err)
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}
	service.ObserveTeamGeminiProviderUsage(c, responseBody)
	relaycommon.LogConversionTrace(c, "gemini.response.input", info, "gemini_to_openai", 0, responseBody, nil, nil)

	var geminiResponse dto.GeminiChatResponse
	if err := common.Unmarshal(responseBody, &geminiResponse); err != nil {
		relaycommon.LogConversionTrace(c, "gemini.response.decode", info, "gemini_to_openai", 0, responseBody, nil, err)
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}
	if len(geminiResponse.Candidates) == 0 {
		usage := buildUsageFromGeminiMetadata(geminiResponse.UsageMetadata, info.GetEstimatePromptTokens())
		if geminiResponse.PromptFeedback != nil && geminiResponse.PromptFeedback.BlockReason != nil {
			common.SetContextKey(c, constant.ContextKeyAdminRejectReason, fmt.Sprintf("gemini_block_reason=%s", *geminiResponse.PromptFeedback.BlockReason))
			return &usage, types.NewOpenAIError(
				errors.New("request blocked by Gemini API: "+*geminiResponse.PromptFeedback.BlockReason),
				types.ErrorCodePromptBlocked,
				http.StatusBadRequest,
			)
		}
		common.SetContextKey(c, constant.ContextKeyAdminRejectReason, "gemini_empty_candidates")
		return &usage, types.NewOpenAIError(
			errors.New("empty response from Gemini API"),
			types.ErrorCodeEmptyResponse,
			http.StatusInternalServerError,
		)
	}

	chatResp := responseGeminiChat2OpenAI(c, &geminiResponse)
	chatResp.Model = info.UpstreamModelName
	usage := buildUsageFromGeminiMetadata(geminiResponse.UsageMetadata, info.GetEstimatePromptTokens())
	chatResp.Usage = usage

	responsesResp, responsesUsage, err := service.ChatCompletionsResponseToResponsesResponse(chatResp, helper.GetResponseID(c))
	if err != nil {
		relaycommon.LogConversionTrace(c, "gemini.response.convert", info, "gemini_to_openai", 0, responseBody, nil, err)
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}
	if responsesUsage == nil || responsesUsage.TotalTokens == 0 {
		responsesResp.Usage = relayconvert.UsageFromChatUsage(&usage)
	}

	grounding := groundingState{}
	grounding.observe(responseBody)
	grounding.apply(responsesResp, info)
	responseBody, err = common.Marshal(responsesResp)
	if err != nil {
		relaycommon.LogConversionTrace(c, "gemini.response.convert", info, "gemini_to_openai", 0, nil, nil, err)
		return nil, types.NewOpenAIError(err, types.ErrorCodeJsonMarshalFailed, http.StatusInternalServerError)
	}
	if info != nil && info.GLMToolCodec != nil {
		responseBody, err = info.GLMToolCodec.RestoreResponse(responseBody)
		if err != nil {
			return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
		}
	}
	relaycommon.LogConversionTrace(c, "gemini.response.convert", info, "gemini_to_openai", 0, nil, responseBody, nil)
	if info != nil && (info.SmartSchedulingActive || info.ContextSummaryResponseObserver != nil) && (info.SmartSchedulingSessionID != "" || info.ContextSummaryResponseObserver != nil) {
		if recordErr := service.ObserveCompletedRelayResponse(info, responseBody, true); recordErr != nil {
			logger.LogError(c, "failed to record Gemini Responses session response: "+recordErr.Error())
		}
	}
	responseBody, err = openai.RestoreResponsesClientModel(responseBody, info, false)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeJsonMarshalFailed, http.StatusInternalServerError)
	}
	service.IOCopyBytesGracefully(c, resp, responseBody)
	return &usage, nil
}

func GeminiResponsesStreamHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	responseID := helper.GetResponseID(c)
	created := common.GetTimestamp()
	state := relayconvert.NewChatToResponsesStreamState(responseID, info.UpstreamModelName)
	state.Created = created
	finishReason := constant.FinishReasonStop
	incompleteReason := ""
	toolCallIndexByChoice := make(map[int]map[string]int)
	nextToolCallIndexByChoice := make(map[int]int)
	var streamErr *types.NewAPIError
	finishedChoices := make(map[int]bool)
	var pendingDone []relayconvert.ChatToResponsesStreamEvent
	sequence := 0
	grounding := groundingState{}
	var toolStream *glmbridge.StreamState
	if info != nil && info.GLMToolCodec != nil {
		toolStream = info.GLMToolCodec.NewStream()
	}

	sendEvent := func(event relayconvert.ChatToResponsesStreamEvent) bool {
		data, err := common.Marshal(event.Payload)
		if err != nil {
			streamErr = types.NewOpenAIError(err, types.ErrorCodeJsonMarshalFailed, http.StatusInternalServerError)
			return false
		}
		payloads := [][]byte{data}
		if toolStream != nil {
			payloads, err = toolStream.TransformEvent(data)
			if err != nil {
				streamErr = types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
				return false
			}
		}
		for _, data := range payloads {
			if info != nil {
				if normalized, normalizeErr := openai.RestoreResponsesClientModel(data, info, true); normalizeErr != nil {
					streamErr = types.NewOpenAIError(normalizeErr, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
					return false
				} else {
					data = normalized
				}
			}
			var envelope struct {
				Type     string          `json:"type"`
				Response json.RawMessage `json:"response"`
			}
			if err := common.Unmarshal(data, &envelope); err != nil {
				streamErr = types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
				return false
			}
			if err := helper.ResponseChunkData(c, dto.ResponsesStreamResponse{Type: envelope.Type}, string(data)); err != nil {
				streamErr = types.NewOpenAIError(err, types.ErrorCodeBadResponse, http.StatusInternalServerError)
				return false
			}
			sequence++
			relaycommon.LogConversionTrace(c, "gemini.stream.convert", info, "gemini_to_openai", sequence, data, data, nil)
			if envelope.Type == "response.completed" && len(envelope.Response) > 0 && info != nil && (info.SmartSchedulingActive || info.ContextSummaryResponseObserver != nil) && (info.SmartSchedulingSessionID != "" || info.ContextSummaryResponseObserver != nil) {
				if recordErr := service.ObserveCompletedRelayResponse(info, envelope.Response, true); recordErr != nil {
					logger.LogError(c, "failed to record Gemini Responses stream session response: "+recordErr.Error())
				}
			}
		}
		return true
	}
	sendChunk := func(chunk *dto.ChatCompletionsStreamResponse) bool {
		events, err := relayconvert.ChatCompletionsStreamChunkToResponsesEvents(chunk, state)
		if err != nil {
			streamErr = types.NewOpenAIError(err, types.ErrorCodeBadResponse, http.StatusInternalServerError)
			return false
		}
		for _, event := range events {
			if strings.HasSuffix(event.Type, ".done") {
				pendingDone = append(pendingDone, event)
				continue
			}
			if !sendEvent(event) {
				return false
			}
		}
		return true
	}

	usage, err := geminiStreamHandler(c, info, resp, func(data string, geminiResponse *dto.GeminiChatResponse) bool {
		service.ObserveTeamGeminiProviderUsage(c, []byte(data))
		sequence++
		relaycommon.LogConversionTrace(c, "gemini.stream.input", info, "gemini_to_openai", sequence, []byte(data), nil, nil)
		grounding.observe([]byte(data))
		response, isStop := streamResponseGeminiChat2OpenAI(geminiResponse)
		response.Id = responseID
		response.Created = created
		response.Model = info.UpstreamModelName
		// The generic Gemini Chat converter marks any function-call part as
		// tool_calls. That is not a provider terminal: later chunks can still
		// carry arguments. Only a real candidate finishReason closes a turn.
		for index, candidate := range geminiResponse.Candidates {
			choice := &response.Choices[index]
			key := int(candidate.Index)
			if candidate.FinishReason == nil || strings.TrimSpace(*candidate.FinishReason) == "" || *candidate.FinishReason == "FINISH_REASON_UNSPECIFIED" {
				if _, exists := finishedChoices[key]; !exists {
					finishedChoices[key] = false
				}
				choice.FinishReason = nil
				continue
			}
			finishedChoices[key] = true
			switch *candidate.FinishReason {
			case "STOP":
				// STOP's final finish chunk below distinguishes text and tools.
			case "MAX_TOKENS":
				choice.FinishReason = &constant.FinishReasonLength
				incompleteReason = constant.FinishReasonLength
			default:
				choice.FinishReason = &constant.FinishReasonContentFilter
				incompleteReason = constant.FinishReasonContentFilter
			}
		}

		if response.IsToolCall() {
			finishReason = constant.FinishReasonToolCalls
		}
		if incompleteReason != "" {
			finishReason = incompleteReason
			for index := range response.Choices {
				if response.Choices[index].FinishReason != nil {
					response.Choices[index].FinishReason = &finishReason
				}
			}
		}
		for choiceIdx := range response.Choices {
			choiceKey := response.Choices[choiceIdx].Index
			for toolIdx := range response.Choices[choiceIdx].Delta.ToolCalls {
				tool := &response.Choices[choiceIdx].Delta.ToolCalls[toolIdx]
				if tool.ID == "" {
					continue
				}
				indexByID := toolCallIndexByChoice[choiceKey]
				if indexByID == nil {
					indexByID = make(map[string]int)
					toolCallIndexByChoice[choiceKey] = indexByID
				}
				if idx, ok := indexByID[tool.ID]; ok {
					tool.SetIndex(idx)
					continue
				}
				idx := nextToolCallIndexByChoice[choiceKey]
				nextToolCallIndexByChoice[choiceKey] = idx + 1
				indexByID[tool.ID] = idx
				tool.SetIndex(idx)
			}
		}

		if !sendChunk(response) {
			return false
		}
		if converted, marshalErr := common.Marshal(response); marshalErr != nil {
			relaycommon.LogConversionTrace(c, "gemini.stream.convert", info, "gemini_to_openai", sequence, []byte(data), nil, marshalErr)
		} else {
			relaycommon.LogConversionTrace(c, "gemini.stream.convert", info, "gemini_to_openai", sequence, []byte(data), converted, nil)
		}
		if isStop {
			return sendChunk(helper.GenerateStopResponse(responseID, created, info.UpstreamModelName, finishReason))
		}
		return true
	})
	if err != nil {
		return usage, openai.FailResponsesStream(c, info, responseID, err)
	}
	if streamErr != nil {
		return nil, openai.FailResponsesStream(c, info, responseID, streamErr)
	}
	terminal := len(finishedChoices) > 0
	for _, finished := range finishedChoices {
		terminal = terminal && finished
	}
	streamCompleted := info != nil && info.StreamStatus != nil && !info.StreamStatus.HasErrors() &&
		(info.StreamStatus.EndReason == relaycommon.StreamEndReasonDone || info.StreamStatus.EndReason == relaycommon.StreamEndReasonEOF)
	if !terminal || !streamCompleted {
		return usage, openai.FailResponsesStream(c, info, responseID, nil)
	}

	if usage != nil {
		state.Usage = relayconvert.UsageFromChatUsage(usage)
	}
	for _, event := range append(pendingDone, relayconvert.FinalizeChatCompletionsStreamToResponses(state)...) {
		if incompleteReason != "" && openai.IsExecutableToolCompletion(event) {
			continue
		}
		if event.Payload.Response != nil {
			response := event.Payload.Response
			index := len(response.Output)
			for _, item := range grounding.apply(response, info) {
				added := item
				added.Status = "in_progress"
				for _, payload := range []dto.ResponsesStreamResponse{
					{Type: "response.output_item.added", OutputIndex: &index, Item: &added},
					{Type: "response.web_search_call.completed", OutputIndex: &index, ItemID: item.ID},
					{Type: "response.output_item.done", OutputIndex: &index, Item: &item},
				} {
					if !sendEvent(relayconvert.ChatToResponsesStreamEvent{Type: payload.Type, Payload: payload}) {
						return usage, streamErr
					}
				}
				index++
			}
			for oi, item := range response.Output {
				for ci, part := range item.Content {
					for ai, annotation := range part.Annotations {
						payload := dto.ResponsesStreamResponse{Type: "response.output_text.annotation.added", OutputIndex: &oi, ContentIndex: &ci, ItemID: item.ID, AnnotationIndex: &ai, Annotation: annotation}
						if !sendEvent(relayconvert.ChatToResponsesStreamEvent{Type: payload.Type, Payload: payload}) {
							return usage, streamErr
						}
					}
				}
			}
		}
		if !sendEvent(event) {
			return nil, streamErr
		}
	}
	if toolStream != nil {
		if err := toolStream.Finish(); err != nil {
			return usage, openai.FailResponsesStream(c, info, responseID, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError))
		}
	}
	return usage, nil
}
