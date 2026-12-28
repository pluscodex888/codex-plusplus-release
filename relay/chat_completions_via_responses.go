package relay

import (
	"io"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/pkg/glmbridge"
	"github.com/QuantumNous/new-api/relay/channel"
	openaichannel "github.com/QuantumNous/new-api/relay/channel/openai"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
)

func applySystemPromptIfNeeded(c *gin.Context, info *relaycommon.RelayInfo, request *dto.GeneralOpenAIRequest) {
	if info == nil || request == nil {
		return
	}
	if info.ChannelSetting.SystemPrompt == "" {
		return
	}

	systemRole := request.GetSystemRoleName()

	containSystemPrompt := false
	for _, message := range request.Messages {
		if message.Role == systemRole {
			containSystemPrompt = true
			break
		}
	}
	if !containSystemPrompt {
		systemMessage := dto.Message{
			Role:    systemRole,
			Content: info.ChannelSetting.SystemPrompt,
		}
		request.Messages = append([]dto.Message{systemMessage}, request.Messages...)
		return
	}

	if !info.ChannelSetting.SystemPromptOverride {
		return
	}

	common.SetContextKey(c, constant.ContextKeySystemPromptOverride, true)
	for i, message := range request.Messages {
		if message.Role != systemRole {
			continue
		}
		if message.IsStringContent() {
			request.Messages[i].SetStringContent(info.ChannelSetting.SystemPrompt + "\n" + message.StringContent())
			return
		}
		contents := message.ParseContent()
		contents = append([]dto.MediaContent{
			{
				Type: dto.ContentTypeText,
				Text: info.ChannelSetting.SystemPrompt,
			},
		}, contents...)
		request.Messages[i].Content = contents
		return
	}
}

func chatCompletionsViaResponses(c *gin.Context, info *relaycommon.RelayInfo, adaptor channel.Adaptor, request *dto.GeneralOpenAIRequest) (*dto.Usage, *types.NewAPIError) {
	chatJSON, err := common.Marshal(request)
	if err != nil {
		logConversionTrace(c, "chat.request.input", info, "client_to_canonical", 0, nil, nil, err)
		return nil, types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
	}
	originalChatJSON := append([]byte(nil), chatJSON...)

	chatJSON, err = relaycommon.RemoveDisabledFields(chatJSON, info.ChannelOtherSettings, info.ChannelSetting.PassThroughBodyEnabled)
	if err != nil {
		logConversionTrace(c, "chat.request.remove_disabled_fields", info, "client_to_canonical", 0, originalChatJSON, nil, err)
		return nil, types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
	}

	if len(info.ParamOverride) > 0 {
		chatJSON, err = relaycommon.ApplyParamOverrideWithRelayInfo(chatJSON, info)
		if err != nil {
			logConversionTrace(c, "chat.request.param_override", info, "client_to_canonical", 0, originalChatJSON, nil, err)
			return nil, newAPIErrorFromParamOverride(err)
		}
	}
	logConversionTrace(c, "chat.request.normalized", info, "client_to_canonical", 0, originalChatJSON, chatJSON, nil)

	var overriddenChatReq dto.GeneralOpenAIRequest
	if err := common.Unmarshal(chatJSON, &overriddenChatReq); err != nil {
		return nil, types.NewError(err, types.ErrorCodeChannelParamOverrideInvalid, types.ErrOptionWithSkipRetry())
	}

	responsesReq, err := service.ChatCompletionsRequestToResponsesRequest(&overriddenChatReq)
	if err != nil {
		logConversionTrace(c, "chat.request.to_responses", info, "chat_to_responses", 0, chatJSON, nil, err)
		return nil, types.NewErrorWithStatusCode(err, types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	responsesJSON, responsesMarshalErr := common.Marshal(responsesReq)
	if responsesMarshalErr != nil {
		logConversionTrace(c, "chat.request.to_responses", info, "chat_to_responses", 0, chatJSON, nil, responsesMarshalErr)
		return nil, types.NewError(responsesMarshalErr, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
	}
	logConversionTrace(c, "chat.request.to_responses", info, "chat_to_responses", 0, chatJSON, responsesJSON, nil)
	info.AppendRequestConversion(types.RelayFormatOpenAIResponses)

	savedRelayMode := info.RelayMode
	savedRequestURLPath := info.RequestURLPath
	savedRelayFormat := info.RelayFormat
	savedGLMToolCodec := info.GLMToolCodec
	defer func() {
		info.RelayMode = savedRelayMode
		info.RequestURLPath = savedRequestURLPath
		info.RelayFormat = savedRelayFormat
		info.GLMToolCodec = savedGLMToolCodec
	}()

	info.RelayMode = relayconstant.RelayModeResponses
	info.RequestURLPath = "/v1/responses"
	// The upstream request is Responses even when the public endpoint is Chat.
	// This matters for providers (notably GLM) whose URL and adaptor branch are
	// selected from RelayFormat rather than RelayMode.
	info.RelayFormat = types.RelayFormatOpenAIResponses

	convertedRequest, err := adaptor.ConvertOpenAIResponsesRequest(c, info, *responsesReq)
	if err != nil {
		logConversionTrace(c, "chat.request.provider_convert", info, "responses_to_provider", 0, responsesJSON, nil, err)
		return nil, types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
	}
	relaycommon.AppendRequestConversionFromRequest(info, convertedRequest)

	jsonData, err := common.Marshal(convertedRequest)
	if err != nil {
		logConversionTrace(c, "chat.request.provider_convert", info, "responses_to_provider", 0, responsesJSON, nil, err)
		return nil, types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
	}
	logConversionTrace(c, "chat.request.provider_convert", info, "responses_to_provider", 0, responsesJSON, jsonData, nil)

	jsonData, err = relaycommon.RemoveDisabledFields(jsonData, info.ChannelOtherSettings, info.ChannelSetting.PassThroughBodyEnabled)
	if err != nil {
		logConversionTrace(c, "chat.request.outbound", info, "responses_to_provider", 0, jsonData, nil, err)
		return nil, types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
	}
	logConversionTrace(c, "chat.request.outbound", info, "responses_to_provider", 0, responsesJSON, jsonData, nil)

	info.GLMToolCodec = nil
	if !thirdPartyGLMChannel(c, info) && (strings.HasPrefix(strings.ToLower(responsesReq.Model), "glm-") ||
		strings.HasPrefix(strings.ToLower(info.UpstreamModelName), "glm-")) {
		codec, wire, codecErr := glmbridge.NewCodec(jsonData)
		if codecErr != nil {
			logConversionTrace(c, "chat.request.glm_codec", info, "responses_to_provider", 0, jsonData, nil, codecErr)
			return nil, types.NewErrorWithStatusCode(codecErr, types.ErrorCodeConvertRequestFailed, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
		}
		info.GLMToolCodec = codec
		jsonData = wire
		logConversionTrace(c, "chat.request.glm_codec", info, "responses_to_provider", 0, responsesJSON, jsonData, nil)
	}

	body, size, closer, err := relaycommon.NewOutboundJSONBody(jsonData)
	if err != nil {
		return nil, types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
	}
	defer closer.Close()
	jsonData = nil
	info.UpstreamRequestBodySize = size
	var requestBody io.Reader = body

	var httpResp *http.Response
	resp, err := adaptor.DoRequest(c, info, requestBody)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeDoRequestFailed, http.StatusInternalServerError)
	}
	if resp == nil {
		return nil, types.NewOpenAIError(nil, types.ErrorCodeBadResponse, http.StatusInternalServerError)
	}

	statusCodeMappingStr := c.GetString("status_code_mapping")

	httpResp = resp.(*http.Response)
	// Restore the public format before rendering the response. The adaptor has
	// already selected and completed the upstream Responses request.
	info.RelayFormat = savedRelayFormat
	clientStream := info.IsStream
	upstreamStream := isResponsesEventStreamContentType(httpResp.Header.Get("Content-Type"))
	chatFallback := c.GetBool("glm_responses_chat_fallback")
	info.IsStream = clientStream || upstreamStream
	if httpResp.StatusCode != http.StatusOK {
		if thirdPartyGLMChannel(c, info) {
			return nil, forwardGLMHTTPError(c, httpResp)
		}
		newApiErr := service.RelayErrorHandler(c.Request.Context(), httpResp, false)
		service.ResetStatusCode(newApiErr, statusCodeMappingStr)
		return nil, newApiErr
	}

	if upstreamStream && clientStream {
		var usage *dto.Usage
		var newApiErr *types.NewAPIError
		if chatFallback {
			usage, newApiErr = openaichannel.OaiGLMChatFallbackToChatStreamHandler(c, info, httpResp)
		} else {
			usage, newApiErr = openaichannel.OaiResponsesToChatStreamHandler(c, info, httpResp)
		}
		if newApiErr != nil {
			service.ResetStatusCode(newApiErr, statusCodeMappingStr)
			return nil, newApiErr
		}
		return usage, nil
	}
	if upstreamStream {
		info.IsStream = false
		var usage *dto.Usage
		var newApiErr *types.NewAPIError
		if chatFallback {
			usage, newApiErr = openaichannel.OaiGLMChatFallbackToChatBufferedStreamHandler(c, info, httpResp)
		} else {
			usage, newApiErr = openaichannel.OaiResponsesToChatBufferedStreamHandler(c, info, httpResp)
		}
		if newApiErr != nil {
			service.ResetStatusCode(newApiErr, statusCodeMappingStr)
			return nil, newApiErr
		}
		return usage, nil
	}

	var usage *dto.Usage
	var newApiErr *types.NewAPIError
	if chatFallback {
		usage, newApiErr = openaichannel.OaiGLMChatFallbackToChatHandler(c, info, httpResp)
	} else {
		usage, newApiErr = openaichannel.OaiResponsesToChatHandler(c, info, httpResp)
	}
	if newApiErr != nil {
		service.ResetStatusCode(newApiErr, statusCodeMappingStr)
		return nil, newApiErr
	}
	return usage, nil
}

func isResponsesEventStreamContentType(contentType string) bool {
	return strings.Contains(strings.ToLower(contentType), "text/event-stream")
}
