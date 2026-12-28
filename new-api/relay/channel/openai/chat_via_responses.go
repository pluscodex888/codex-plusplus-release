package openai

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/pkg/glmbridge"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/relayconvert"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/sjson"
)

// OaiGLMChatFallbackToChatHandler normalizes a Zhipu Responses fallback (the
// provider returned a Chat completion despite the Responses request) through
// the same GLM codec used by the native Responses path, then renders the
// canonical Chat response for the client.
func OaiGLMChatFallbackToChatHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	if resp == nil || resp.Body == nil || info == nil || info.GLMToolCodec == nil {
		return nil, glmBridgeError(errors.New("invalid GLM Chat fallback response"))
	}
	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		return nil, glmBridgeError(err)
	}
	responsesBody, err := glmbridge.ChatResponse(body, helper.GetResponseID(c), info.UpstreamModelName)
	if err != nil {
		return nil, glmBridgeError(err)
	}
	responsesBody, err = info.GLMToolCodec.RestoreResponse(responsesBody)
	if err != nil {
		return nil, glmBridgeError(err)
	}
	savedCodec := info.GLMToolCodec
	info.GLMToolCodec = nil
	defer func() { info.GLMToolCodec = savedCodec }()
	resp.Body = io.NopCloser(bytes.NewReader(responsesBody))
	return OaiResponsesToChatHandler(c, info, resp)
}

// OaiGLMChatFallbackToChatBufferedStreamHandler converts a fallback Chat SSE
// stream into Responses events before using the canonical Responses→Chat
// buffered renderer.
func OaiGLMChatFallbackToChatBufferedStreamHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	if err := wrapGLMChatFallbackStream(c, info, resp); err != nil {
		return nil, glmBridgeError(err)
	}
	savedCodec := info.GLMToolCodec
	info.GLMToolCodec = nil
	defer func() { info.GLMToolCodec = savedCodec }()
	return OaiResponsesToChatBufferedStreamHandler(c, info, resp)
}

// OaiGLMChatFallbackToChatStreamHandler converts a fallback Chat SSE stream
// into Responses events before using the canonical Responses→Chat stream
// renderer.
func OaiGLMChatFallbackToChatStreamHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	if err := wrapGLMChatFallbackStream(c, info, resp); err != nil {
		return nil, glmBridgeError(err)
	}
	savedCodec := info.GLMToolCodec
	info.GLMToolCodec = nil
	defer func() { info.GLMToolCodec = savedCodec }()
	return OaiResponsesToChatStreamHandler(c, info, resp)
}

func OaiResponsesToChatHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	if resp == nil || resp.Body == nil {
		return nil, types.NewOpenAIError(fmt.Errorf("invalid response"), types.ErrorCodeBadResponse, http.StatusInternalServerError)
	}

	defer service.CloseResponseBodyGracefully(resp)

	var responsesResp dto.OpenAIResponsesResponse
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		logOpenAIConversionTrace(c, "responses_to_chat.response", info, "provider_to_openai", 0, "read", nil, nil, err)
		return nil, types.NewOpenAIError(err, types.ErrorCodeReadResponseBodyFailed, http.StatusInternalServerError)
	}
	rawBody := append([]byte(nil), body...)
	if info != nil && info.GLMToolCodec != nil {
		body, err = info.GLMToolCodec.RestoreResponse(body)
		if err != nil {
			logOpenAIConversionTrace(c, "responses_to_chat.response", info, "provider_to_openai", 0, "restore", rawBody, nil, err)
			return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusBadGateway)
		}
	}

	if err := common.Unmarshal(body, &responsesResp); err != nil {
		logOpenAIConversionTrace(c, "responses_to_chat.response", info, "provider_to_openai", 0, "decode", body, nil, err)
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}

	if oaiError := responsesResp.GetOpenAIError(); oaiError != nil && oaiError.Type != "" {
		return nil, types.WithOpenAIError(*oaiError, resp.StatusCode)
	}
	markImageGenerationBilling(c, &responsesResp)

	chatId := helper.GetResponseID(c)
	chatResp, usage, err := service.ResponsesResponseToChatCompletionsResponse(&responsesResp, chatId)
	if err != nil {
		logOpenAIConversionTrace(c, "responses_to_chat.response", info, "provider_to_openai", 0, "convert", body, nil, err)
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}

	if usage == nil || usage.TotalTokens == 0 {
		text := service.ExtractOutputTextFromResponses(&responsesResp)
		usage = service.ResponseText2Usage(c, text, info.UpstreamModelName, info.GetEstimatePromptTokens())
		chatResp.Usage = *usage
	}
	chatResp.Model = info.ClientModelName(chatResp.Model)

	var responseBody []byte
	switch info.RelayFormat {
	case types.RelayFormatClaude:
		claudeResp := service.ResponseOpenAI2Claude(chatResp, info)
		responseBody, err = common.Marshal(claudeResp)
	case types.RelayFormatGemini:
		geminiResp := service.ResponseOpenAI2Gemini(chatResp, info)
		responseBody, err = common.Marshal(geminiResp)
	default:
		responseBody, err = common.Marshal(chatResp)
	}
	if err != nil {
		logOpenAIConversionTrace(c, "responses_to_chat.response", info, "provider_to_openai", 0, "encode", body, nil, err)
		return nil, types.NewOpenAIError(err, types.ErrorCodeJsonMarshalFailed, http.StatusInternalServerError)
	}
	logOpenAIConversionTrace(c, "responses_to_chat.response", info, "provider_to_openai", 0, "complete", body, responseBody, nil)
	if info != nil && (info.SmartSchedulingActive || info.ContextSummaryResponseObserver != nil) && (info.SmartSchedulingSessionID != "" || info.ContextSummaryResponseObserver != nil) {
		if recordErr := service.ObserveCompletedRelayResponse(info, responseBody, false); recordErr != nil {
			logger.LogDebug(c, "failed to record smart session converted Chat output: "+recordErr.Error())
		}
	}

	service.IOCopyBytesGracefully(c, resp, responseBody)
	return usage, nil
}

func OaiResponsesToChatBufferedStreamHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	if resp == nil || resp.Body == nil {
		return nil, types.NewOpenAIError(fmt.Errorf("invalid response"), types.ErrorCodeBadResponse, http.StatusInternalServerError)
	}
	defer service.CloseResponseBodyGracefully(resp)
	if info != nil && info.GLMToolCodec != nil {
		if err := wrapGLMResponsesStream(resp, info.GLMToolCodec); err != nil {
			return nil, types.NewOpenAIError(err, types.ErrorCodeReadResponseBodyFailed, http.StatusBadGateway)
		}
	}

	accumulator := relayconvert.NewResponsesBufferedAccumulator()
	var finalResponse *dto.OpenAIResponsesResponse
	var streamErr *types.NewAPIError
	completedResponse := false
	sequence := 0

	frames := glmbridge.NewFrameReader(resp.Body)
	for {
		frame, err := frames.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponse, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
		}
		data, err := responsesFrameData(frame)
		if err != nil {
			return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
		}
		if len(data) == 0 || bytes.Equal(data, []byte("[DONE]")) {
			if bytes.Equal(data, []byte("[DONE]")) {
				break
			}
			continue
		}
		sequence++
		eventName := "event"
		var eventEnvelope struct {
			Type string `json:"type"`
		}
		if common.Unmarshal(data, &eventEnvelope) == nil && eventEnvelope.Type != "" {
			eventName = eventEnvelope.Type
		}
		logOpenAIConversionTrace(c, "responses_to_chat.sse", info, "provider_to_openai", sequence, eventName, frame.Data, nil, nil)

		var streamResp dto.ResponsesStreamResponse
		if err := common.Unmarshal(data, &streamResp); err != nil {
			logOpenAIConversionTrace(c, "responses_to_chat.sse", info, "provider_to_openai", sequence, eventName, frame.Data, nil, err)
			logger.LogError(c, "failed to unmarshal buffered responses stream event: "+err.Error())
			streamErr = types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
			break
		}
		accumulator.ProcessEvent(&streamResp)
		switch streamResp.Type {
		case "response.completed", "response.done", "response.incomplete":
			finalResponse = streamResp.Response
			if finalResponse != nil {
				if provider := finalResponse.GetOpenAIError(); provider != nil && (provider.Type != "" || provider.Code != nil || provider.Message != "") {
					streamErr = types.WithOpenAIError(*provider, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
					break
				}
			}
			completedResponse = (streamResp.Type == "response.completed" && streamResp.Response != nil && (len(streamResp.Response.Status) == 0 || responseStatusIsCompleted(streamResp.Response))) ||
				(streamResp.Type == "response.done" && responseStatusIsCompleted(streamResp.Response))
			if streamResp.Type == "response.incomplete" {
				completedResponse = false
				if finalResponse == nil {
					finalResponse = &dto.OpenAIResponsesResponse{}
				}
				finalResponse.Status = []byte(`"incomplete"`)
			} else if !completedResponse {
				streamErr = types.WithOpenAIError(types.OpenAIError{Type: "upstream_protocol_error", Code: "upstream_stream_incomplete", Message: "Responses stream did not provide a successful terminal response"}, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
			}
		case "response.failed", "response.error", "error":
			if streamResp.Response != nil {
				if provider := streamResp.Response.GetOpenAIError(); provider != nil && (provider.Type != "" || provider.Code != nil || provider.Message != "") {
					streamErr = types.WithOpenAIError(*provider, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
					break
				}
			}
			streamErr = responsesTerminalError(data)
		}
		if streamErr != nil || finalResponse != nil {
			break
		}
	}
	if streamErr != nil {
		return nil, streamErr
	}
	if finalResponse == nil {
		return nil, types.WithOpenAIError(types.OpenAIError{Type: "upstream_protocol_error", Code: "upstream_stream_incomplete", Message: "Responses stream ended without a terminal response"}, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
	}
	markImageGenerationBilling(c, finalResponse)
	accumulator.SupplementResponseOutput(finalResponse)
	if completedResponse && info != nil && (info.SmartSchedulingActive || info.ContextSummaryResponseObserver != nil) && (info.SmartSchedulingSessionID != "" || info.ContextSummaryResponseObserver != nil) {
		if canonicalBody, marshalErr := common.Marshal(finalResponse); marshalErr != nil {
			logger.LogDebug(c, "failed to marshal smart session buffered Responses-to-Chat output: "+marshalErr.Error())
		} else if recordErr := service.ObserveCompletedRelayResponse(info, canonicalBody, true); recordErr != nil {
			logger.LogDebug(c, "failed to record smart session buffered Responses-to-Chat output: "+recordErr.Error())
		}
	}

	chatId := helper.GetResponseID(c)
	chatResp, usage, err := service.ResponsesResponseToChatCompletionsResponse(finalResponse, chatId)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}
	if usage == nil || usage.TotalTokens == 0 {
		text := service.ExtractOutputTextFromResponses(finalResponse)
		usage = service.ResponseText2Usage(c, text, info.UpstreamModelName, info.GetEstimatePromptTokens())
		chatResp.Usage = *usage
	}
	chatResp.Model = info.ClientModelName(chatResp.Model)

	var responseBody []byte
	switch info.RelayFormat {
	case types.RelayFormatClaude:
		claudeResp := service.ResponseOpenAI2Claude(chatResp, info)
		responseBody, err = common.Marshal(claudeResp)
	case types.RelayFormatGemini:
		geminiResp := service.ResponseOpenAI2Gemini(chatResp, info)
		responseBody, err = common.Marshal(geminiResp)
	default:
		responseBody, err = common.Marshal(chatResp)
	}
	if err != nil {
		logOpenAIConversionTrace(c, "responses_to_chat.response", info, "provider_to_openai", sequence, "encode", nil, nil, err)
		return nil, types.NewOpenAIError(err, types.ErrorCodeJsonMarshalFailed, http.StatusInternalServerError)
	}
	canonicalResponseBody, _ := common.Marshal(finalResponse)
	logOpenAIConversionTrace(c, "responses_to_chat.response", info, "provider_to_openai", sequence, "complete", canonicalResponseBody, responseBody, nil)

	service.IOCopyBytesGracefully(c, resp, responseBody)
	return usage, nil
}

func OaiResponsesToChatStreamHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	if resp == nil || resp.Body == nil {
		return nil, types.NewOpenAIError(fmt.Errorf("invalid response"), types.ErrorCodeBadResponse, http.StatusInternalServerError)
	}

	defer service.CloseResponseBodyGracefully(resp)
	if info != nil && info.GLMToolCodec != nil {
		if err := wrapGLMResponsesStream(resp, info.GLMToolCodec); err != nil {
			return nil, types.NewOpenAIError(err, types.ErrorCodeReadResponseBodyFailed, http.StatusBadGateway)
		}
	}

	responseId := helper.GetResponseID(c)
	createAt := time.Now().Unix()
	state := relayconvert.NewResponsesToChatStreamState(info.ClientModelName(info.UpstreamModelName), false)
	state.ID = responseId
	state.Created = createAt
	streamErr := (*types.NewAPIError)(nil)
	completedResponse := false
	var canonical chatStreamTranscriptAccumulator
	sequence := 0

	if info.RelayFormat == types.RelayFormatClaude && info.ClaudeConvertInfo == nil {
		info.ClaudeConvertInfo = &relaycommon.ClaudeConvertInfo{LastMessagesType: relaycommon.LastMessageTypeNone}
	}

	sendChatChunk := func(chunk dto.ChatCompletionsStreamResponse) bool {
		if len(chunk.Choices) == 0 && chunk.Usage == nil {
			return true
		}
		canonical.add(&chunk)
		sequence++
		convertedChunk, marshalChunkErr := common.Marshal(&chunk)
		if marshalChunkErr != nil {
			streamErr = types.NewOpenAIError(marshalChunkErr, types.ErrorCodeJsonMarshalFailed, http.StatusInternalServerError)
			return false
		}
		logOpenAIConversionTrace(c, "responses_to_chat.sse", info, "provider_to_openai", sequence, "chunk", nil, convertedChunk, nil)
		if info.RelayFormat == types.RelayFormatOpenAI {
			chunkData, err := common.Marshal(&chunk)
			if err != nil {
				streamErr = types.NewOpenAIError(err, types.ErrorCodeJsonMarshalFailed, http.StatusInternalServerError)
				return false
			}
			chunkData, err = RestoreChatClientModel(chunkData, info)
			if err != nil {
				streamErr = types.NewOpenAIError(err, types.ErrorCodeBadResponse, http.StatusInternalServerError)
				return false
			}
			if err := helper.StringData(c, string(chunkData)); err != nil {
				streamErr = types.NewOpenAIError(err, types.ErrorCodeBadResponse, http.StatusInternalServerError)
				return false
			}
			return true
		}

		chunkData, err := common.Marshal(&chunk)
		if err != nil {
			streamErr = types.NewOpenAIError(err, types.ErrorCodeJsonMarshalFailed, http.StatusInternalServerError)
			return false
		}
		if err := HandleStreamFormat(c, info, string(chunkData), false, false); err != nil {
			streamErr = types.NewOpenAIError(err, types.ErrorCodeBadResponse, http.StatusInternalServerError)
			return false
		}
		return true
	}

	helper.StreamScannerHandler(c, resp, info, func(data string, sr *helper.StreamResult) {
		if streamErr != nil {
			sr.Stop(streamErr)
			return
		}

		var streamResp dto.ResponsesStreamResponse
		sequence++
		eventName := "event"
		var eventEnvelope struct {
			Type string `json:"type"`
		}
		if common.Unmarshal([]byte(data), &eventEnvelope) == nil && eventEnvelope.Type != "" {
			eventName = eventEnvelope.Type
		}
		logOpenAIConversionTrace(c, "responses_to_chat.sse", info, "provider_to_openai", sequence, eventName, []byte(data), nil, nil)
		if err := common.UnmarshalJsonStr(data, &streamResp); err != nil {
			logOpenAIConversionTrace(c, "responses_to_chat.sse", info, "provider_to_openai", sequence, eventName, []byte(data), nil, err)
			logger.LogError(c, "failed to unmarshal responses stream event: "+err.Error())
			sr.Error(err)
			return
		}

		if streamResp.Type == "response.error" || streamResp.Type == "response.failed" {
			if streamResp.Response != nil {
				if oaiErr := streamResp.Response.GetOpenAIError(); oaiErr != nil && oaiErr.Type != "" {
					streamErr = types.WithOpenAIError(*oaiErr, http.StatusInternalServerError)
					sr.Stop(streamErr)
					return
				}
			}
			streamErr = types.NewOpenAIError(fmt.Errorf("responses stream error: %s", streamResp.Type), types.ErrorCodeBadResponse, http.StatusInternalServerError)
			sr.Stop(streamErr)
			return
		}
		if streamResp.Type == "response.completed" ||
			(streamResp.Type == "response.done" && responseStatusIsCompleted(streamResp.Response)) {
			completedResponse = true
		}
		markImageGenerationBilling(c, streamResp.Response)
		if streamResp.Type == "response.incomplete" {
			completedResponse = false
		}

		chunks, err := relayconvert.ResponsesStreamEventToChatChunks(&streamResp, state)
		if err != nil {
			streamErr = types.NewOpenAIError(err, types.ErrorCodeBadResponse, http.StatusInternalServerError)
			sr.Stop(streamErr)
			return
		}
		for _, chunk := range chunks {
			if !sendChatChunk(chunk) {
				sr.Stop(streamErr)
				return
			}
		}
	})

	if streamErr != nil {
		return nil, streamErr
	}

	usage := state.Usage
	if usage.TotalTokens == 0 {
		usage = service.ResponseText2Usage(c, state.UsageText(), info.UpstreamModelName, info.GetEstimatePromptTokens())
		state.Usage = usage
	}

	if info.RelayFormat == types.RelayFormatClaude && info.ClaudeConvertInfo != nil {
		info.ClaudeConvertInfo.Usage = usage
	}
	for _, chunk := range relayconvert.FinalizeResponsesToChatStream(state) {
		if !sendChatChunk(chunk) {
			return nil, streamErr
		}
	}
	if info.RelayFormat == types.RelayFormatOpenAI && info.ShouldIncludeUsage && usage != nil {
		if err := helper.ObjectData(c, helper.GenerateFinalUsageResponse(responseId, state.Created, state.Model, *usage)); err != nil {
			return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponse, http.StatusInternalServerError)
		}
	}

	if info.RelayFormat == types.RelayFormatOpenAI {
		helper.Done(c)
	}
	streamCompleted := info != nil && info.StreamStatus != nil &&
		(info.StreamStatus.EndReason == relaycommon.StreamEndReasonDone ||
			info.StreamStatus.EndReason == relaycommon.StreamEndReasonEOF)
	if completedResponse && streamCompleted && canonical.hasOutput() &&
		info != nil && (info.SmartSchedulingActive || info.ContextSummaryResponseObserver != nil) && (info.SmartSchedulingSessionID != "" || info.ContextSummaryResponseObserver != nil) {
		if canonicalBody, marshalErr := canonical.body(); marshalErr != nil {
			logger.LogDebug(c, "failed to marshal smart session Responses-to-Chat stream output: "+marshalErr.Error())
		} else if recordErr := service.ObserveCompletedRelayResponse(info, canonicalBody, false); recordErr != nil {
			logger.LogDebug(c, "failed to record smart session Responses-to-Chat stream output: "+recordErr.Error())
		}
	}
	if canonical.hasOutput() {
		if canonicalBody, marshalErr := canonical.body(); marshalErr != nil {
			logOpenAIConversionTrace(c, "responses_to_chat.response", info, "provider_to_openai", sequence, "complete", nil, nil, marshalErr)
		} else {
			logOpenAIConversionTrace(c, "responses_to_chat.response", info, "provider_to_openai", sequence, "complete", nil, canonicalBody, nil)
		}
	}
	return usage, nil
}

// wrapGLMResponsesStream restores namespaced/custom tool identities before the
// regular Responses-to-Chat converter sees the events. The wrapper preserves
// complete SSE frames and keeps tool completion events buffered until the
// codec has validated the terminal response.
func wrapGLMResponsesStream(resp *http.Response, codec *glmbridge.Codec) error {
	if resp == nil || resp.Body == nil || codec == nil {
		return nil
	}
	original := resp.Body
	reader, writer := io.Pipe()
	resp.Body = reader
	go func() {
		defer original.Close()
		frames := glmbridge.NewFrameReader(original)
		state := codec.NewStream()
		for {
			frame, err := frames.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				_ = writer.CloseWithError(err)
				return
			}
			if frame.Data == nil {
				if _, err = writer.Write(frame.Encode(nil, frame.Event)); err != nil {
					return
				}
				continue
			}
			data, err := responsesFrameData(frame)
			if err != nil {
				_ = writer.CloseWithError(err)
				return
			}
			if len(data) == 0 {
				continue
			}
			payloads, err := state.TransformEvent(data)
			if err != nil {
				_ = writer.CloseWithError(err)
				return
			}
			for _, payload := range payloads {
				var event struct {
					Type string `json:"type"`
				}
				if err := common.Unmarshal(payload, &event); err != nil {
					_ = writer.CloseWithError(err)
					return
				}
				if _, err := writer.Write(frame.Encode(payload, event.Type)); err != nil {
					return
				}
			}
		}
		if err := state.Finish(); err != nil {
			_ = writer.CloseWithError(err)
			return
		}
		_ = writer.Close()
	}()
	return nil
}

// The SSE event field supplies the type only when JSON does not specify one.
// Decode complete frames before normalization so malformed or truncated tool
// events cannot disappear ahead of a later successful terminal response.
func responsesFrameData(frame *glmbridge.Frame) ([]byte, error) {
	data := bytes.TrimSpace(frame.Data)
	if len(data) == 0 || bytes.Equal(data, []byte("[DONE]")) {
		return data, nil
	}
	if data[0] != '{' {
		return nil, errors.New("Responses SSE data must be a JSON object")
	}
	var event struct {
		Type string `json:"type"`
	}
	if err := common.Unmarshal(data, &event); err != nil {
		return nil, err
	}
	if event.Type == "" && frame.Event != "" {
		return sjson.SetBytes(data, "type", frame.Event)
	}
	return data, nil
}

// wrapGLMChatFallbackStream turns provider Chat SSE frames into canonical
// Responses SSE frames and restores namespaced tool names before the regular
// Responses-to-Chat stream state consumes them.
func wrapGLMChatFallbackStream(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) error {
	if resp == nil || resp.Body == nil || info == nil || info.GLMToolCodec == nil {
		return errors.New("invalid GLM Chat fallback stream")
	}
	original := resp.Body
	reader, writer := io.Pipe()
	resp.Body = reader
	codec := info.GLMToolCodec
	go func() {
		defer original.Close()
		chatState := glmbridge.NewChatStream(helper.GetResponseID(c), info.UpstreamModelName)
		codecState := codec.NewStream()
		frames := glmbridge.NewFrameReader(original)
		for {
			frame, err := frames.Next()
			if err == io.EOF {
				if finishErr := chatState.Finish(); finishErr != nil {
					_ = writer.CloseWithError(finishErr)
					return
				}
				if finishErr := codecState.Finish(); finishErr != nil {
					_ = writer.CloseWithError(finishErr)
					return
				}
				_ = writer.Close()
				return
			}
			if err != nil {
				_ = writer.CloseWithError(err)
				return
			}
			if frame.Data == nil {
				if _, err = writer.Write(frame.Encode(nil, frame.Event)); err != nil {
					return
				}
				continue
			}
			payloads, err := chatState.Push(frame.Data)
			if err != nil {
				_ = writer.CloseWithError(err)
				return
			}
			for _, payload := range payloads {
				transformed, err := codecState.TransformEvent(payload)
				if err != nil {
					_ = writer.CloseWithError(err)
					return
				}
				for _, out := range transformed {
					var event struct {
						Type string `json:"type"`
					}
					if err := common.Unmarshal(out, &event); err != nil || event.Type == "" {
						_ = writer.CloseWithError(errors.New("invalid transformed GLM fallback event"))
						return
					}
					if _, err := writer.Write((&glmbridge.Frame{}).Encode(out, event.Type)); err != nil {
						return
					}
				}
			}
			if bytes.Equal(bytes.TrimSpace(frame.Data), []byte("[DONE]")) {
				if _, err := writer.Write((&glmbridge.Frame{}).Encode([]byte("[DONE]"), "")); err != nil {
					return
				}
			}
		}
	}()
	return nil
}
