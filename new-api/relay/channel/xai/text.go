package xai

import (
	"io"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/relay/channel/openai"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
)

// xAIChatStreamAccumulator keeps the canonical assistant message while the
// provider stream is forwarded.  The downstream client receives chunks, but
// smart scheduling needs one complete portable Chat message for the next
// provider. Tool-call arguments are commonly split across chunks, so they are
// joined by tool-call index before recording the response.
type xAIChatStreamAccumulator struct {
	choices map[int]*xAIChatStreamChoice
	order   []int
}

type xAIChatStreamChoice struct {
	role         string
	content      strings.Builder
	reasoning    strings.Builder
	finishReason string
	toolCalls    map[int]dto.ToolCallResponse
	toolOrder    []int
}

func (a *xAIChatStreamAccumulator) add(response *dto.ChatCompletionsStreamResponse) {
	if response == nil {
		return
	}
	if a.choices == nil {
		a.choices = make(map[int]*xAIChatStreamChoice)
	}
	for _, responseChoice := range response.Choices {
		choice, exists := a.choices[responseChoice.Index]
		if !exists {
			choice = &xAIChatStreamChoice{toolCalls: make(map[int]dto.ToolCallResponse)}
			a.choices[responseChoice.Index] = choice
			a.order = append(a.order, responseChoice.Index)
		}
		delta := responseChoice.Delta
		if delta.Role != "" {
			choice.role = delta.Role
		}
		if delta.Content != nil {
			choice.content.WriteString(*delta.Content)
		}
		if delta.ReasoningContent != nil {
			choice.reasoning.WriteString(*delta.ReasoningContent)
		}
		if delta.Reasoning != nil {
			choice.reasoning.WriteString(*delta.Reasoning)
		}
		for position, call := range delta.ToolCalls {
			index := position
			if call.Index != nil {
				index = *call.Index
			}
			current, exists := choice.toolCalls[index]
			if !exists {
				choice.toolOrder = append(choice.toolOrder, index)
				current = dto.ToolCallResponse{Index: call.Index}
			}
			if call.ID != "" {
				current.ID = call.ID
			}
			if call.Type != nil {
				current.Type = call.Type
			}
			if call.Function.Name != "" {
				current.Function.Name = call.Function.Name
			}
			current.Function.Arguments += call.Function.Arguments
			if current.Index == nil {
				current.Index = call.Index
			}
			choice.toolCalls[index] = current
		}
		if responseChoice.FinishReason != nil && *responseChoice.FinishReason != "" {
			choice.finishReason = *responseChoice.FinishReason
		}
	}
}

func (a *xAIChatStreamAccumulator) hasOutput() bool {
	for _, index := range a.order {
		choice := a.choices[index]
		if choice.content.Len() > 0 || choice.reasoning.Len() > 0 || len(choice.toolCalls) > 0 || choice.finishReason != "" {
			return true
		}
	}
	return false
}

func (a *xAIChatStreamAccumulator) canonicalBody() ([]byte, error) {
	choices := make([]map[string]any, 0, len(a.order))
	for _, index := range a.order {
		choice := a.choices[index]
		role := choice.role
		if role == "" {
			role = "assistant"
		}
		message := map[string]any{
			"role":    role,
			"content": choice.content.String(),
		}
		if choice.reasoning.Len() > 0 {
			message["reasoning_content"] = choice.reasoning.String()
		}
		if len(choice.toolCalls) > 0 {
			calls := make([]dto.ToolCallResponse, 0, len(choice.toolOrder))
			for _, toolIndex := range choice.toolOrder {
				calls = append(calls, choice.toolCalls[toolIndex])
			}
			message["tool_calls"] = calls
		}
		choices = append(choices, map[string]any{
			"message":       message,
			"finish_reason": choice.finishReason,
		})
	}
	return common.Marshal(map[string]any{
		"choices": choices,
	})
}

func streamResponseXAI2OpenAI(xAIResp *dto.ChatCompletionsStreamResponse, usage *dto.Usage) *dto.ChatCompletionsStreamResponse {
	if xAIResp == nil {
		return nil
	}
	if xAIResp.Usage != nil {
		xAIResp.Usage.CompletionTokens = usage.CompletionTokens
	}
	openAIResp := &dto.ChatCompletionsStreamResponse{
		Id:      xAIResp.Id,
		Object:  xAIResp.Object,
		Created: xAIResp.Created,
		Model:   xAIResp.Model,
		Choices: xAIResp.Choices,
		Usage:   xAIResp.Usage,
	}

	return openAIResp
}

func xAIStreamHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	usage := &dto.Usage{}
	var responseTextBuilder strings.Builder
	var toolCount int
	var containStreamUsage bool
	var canonical xAIChatStreamAccumulator
	var lastStreamData string
	sequence := 0

	helper.SetEventStreamHeaders(c)

	helper.StreamScannerHandler(c, resp, info, func(data string, sr *helper.StreamResult) {
		var xAIResp *dto.ChatCompletionsStreamResponse
		if err := common.UnmarshalJsonStr(data, &xAIResp); err != nil {
			relaycommon.LogConversionTrace(c, "xai.chat_stream.decode", info, "grok_to_openai", sequence+1, []byte(data), nil, err)
			common.SysLog("error unmarshalling stream response: " + err.Error())
			sr.Error(err)
			return
		}
		canonical.add(xAIResp)
		lastStreamData = data
		sequence++
		relaycommon.LogConversionTrace(c, "xai.chat_stream.input", info, "grok_to_openai", sequence, []byte(data), nil, nil)

		// 把 xAI 的usage转换为 OpenAI 的usage
		if xAIResp.Usage != nil {
			containStreamUsage = true
			usage.PromptTokens = xAIResp.Usage.PromptTokens
			usage.TotalTokens = xAIResp.Usage.TotalTokens
			usage.CompletionTokens = usage.TotalTokens - usage.PromptTokens
		}

		openaiResponse := streamResponseXAI2OpenAI(xAIResp, usage)
		_ = openai.ProcessStreamResponse(*openaiResponse, &responseTextBuilder, &toolCount)
		responseData, marshalErr := common.Marshal(openaiResponse)
		if marshalErr != nil {
			relaycommon.LogConversionTrace(c, "xai.chat_stream.convert", info, "grok_to_openai", sequence, []byte(data), nil, marshalErr)
			sr.Error(marshalErr)
			return
		}
		if info != nil && info.RelayFormat == types.RelayFormatOpenAI {
			responseData, marshalErr = openai.RestoreChatClientModel(responseData, info)
			if marshalErr != nil {
				sr.Error(marshalErr)
				return
			}
		}
		if err := helper.StringData(c, string(responseData)); err != nil {
			common.SysLog(err.Error())
			sr.Error(err)
		}
		relaycommon.LogConversionTrace(c, "xai.chat_stream.convert", info, "grok_to_openai", sequence, []byte(data), responseData, nil)
	})

	if !containStreamUsage {
		usage = service.ResponseText2Usage(c, responseTextBuilder.String(), info.UpstreamModelName, info.GetEstimatePromptTokens())
		usage.CompletionTokens += toolCount * 7
	}

	helper.Done(c)
	service.CloseResponseBodyGracefully(resp)
	streamCompleted := info != nil && info.StreamStatus != nil &&
		(info.StreamStatus.EndReason == relaycommon.StreamEndReasonDone ||
			info.StreamStatus.EndReason == relaycommon.StreamEndReasonEOF && strings.Contains(lastStreamData, "finish_reason"))
	if streamCompleted && canonical.hasOutput() && (info.SmartSchedulingActive || info.ContextSummaryResponseObserver != nil) && (info.SmartSchedulingSessionID != "" || info.ContextSummaryResponseObserver != nil) {
		if canonicalBody, marshalErr := canonical.canonicalBody(); marshalErr == nil {
			if recordErr := service.ObserveCompletedRelayResponse(info, canonicalBody, false); recordErr != nil {
				common.SysLog("failed to record smart session xAI Chat stream output: " + recordErr.Error())
			}
		} else {
			common.SysLog("failed to marshal smart session xAI Chat stream output: " + marshalErr.Error())
		}
	}
	return usage, nil
}

func xAIHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	defer service.CloseResponseBodyGracefully(resp)

	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		relaycommon.LogConversionTrace(c, "xai.chat.decode", info, "grok_to_openai", 0, nil, nil, err)
		return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
	}
	relaycommon.LogConversionTrace(c, "xai.chat.input", info, "grok_to_openai", 0, responseBody, nil, nil)
	var xaiResponse ChatCompletionResponse
	err = common.Unmarshal(responseBody, &xaiResponse)
	if err != nil {
		relaycommon.LogConversionTrace(c, "xai.chat.decode", info, "grok_to_openai", 0, responseBody, nil, err)
		return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
	}
	if xaiResponse.Usage != nil {
		xaiResponse.Usage.CompletionTokens = xaiResponse.Usage.TotalTokens - xaiResponse.Usage.PromptTokens
		xaiResponse.Usage.CompletionTokenDetails.TextTokens = xaiResponse.Usage.CompletionTokens - xaiResponse.Usage.CompletionTokenDetails.ReasoningTokens
	}

	// new body
	encodeJson, err := common.Marshal(xaiResponse)
	if err != nil {
		relaycommon.LogConversionTrace(c, "xai.chat.convert", info, "grok_to_openai", 0, responseBody, nil, err)
		return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
	}
	relaycommon.LogConversionTrace(c, "xai.chat.convert", info, "grok_to_openai", 0, responseBody, encodeJson, nil)

	if info != nil && (info.SmartSchedulingActive || info.ContextSummaryResponseObserver != nil) && (info.SmartSchedulingSessionID != "" || info.ContextSummaryResponseObserver != nil) {
		if recordErr := service.ObserveCompletedRelayResponse(info, encodeJson, false); recordErr != nil {
			common.SysLog("failed to record smart session xAI Chat output: " + recordErr.Error())
		}
	}
	if info != nil && info.RelayFormat == types.RelayFormatOpenAI {
		encodeJson, err = openai.RestoreChatClientModel(encodeJson, info)
		if err != nil {
			return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
		}
	}

	service.IOCopyBytesGracefully(c, resp, encodeJson)

	return xaiResponse.Usage, nil
}
