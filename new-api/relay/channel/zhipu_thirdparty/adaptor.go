// Package zhipu_thirdparty adapts the self-hosted GLM webpage gateway.
// It deliberately does not import or inherit the official Zhipu adaptor.
package zhipu_thirdparty

import (
	"bytes"
	"encoding/json"
	"errors"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/pkg/glmbridge"
	"github.com/QuantumNous/new-api/pkg/glmthirdparty"
	"github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/channel/openai"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"io"
	"net/http"
	"net/url"
	"strings"
)

type Adaptor struct{ openai.Adaptor }

func (a *Adaptor) GetChannelName() string { return "zhipu-third-party" }
func (a *Adaptor) ConvertOpenAIResponsesRequest(_ *gin.Context, _ *relaycommon.RelayInfo, r dto.OpenAIResponsesRequest) (any, error) {
	return r, nil
}
func (a *Adaptor) ConvertOpenAIRequest(c *gin.Context, _ *relaycommon.RelayInfo, r *dto.GeneralOpenAIRequest) (any, error) {
	if r == nil {
		return nil, errors.New("nil Chat request")
	}
	// The ordinary Chat controller has already decoded a DTO, whose format
	// fields are a closed set. Check the retained client bytes before that DTO
	// is re-encoded, so an unknown constraint cannot silently disappear.
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		return nil, err
	}
	body, err := storage.Bytes()
	if err != nil {
		return nil, err
	}
	if len(body) > 0 {
		if err = common.ValidateJSONNoDuplicateObjectKeys(body); err != nil {
			return nil, err
		}
		var original map[string]json.RawMessage
		if err = common.Unmarshal(body, &original); err != nil {
			return nil, err
		}
		if format := original["response_format"]; len(format) > 0 && !bytes.Equal(bytes.TrimSpace(format), []byte("null")) {
			var fields map[string]json.RawMessage
			if common.Unmarshal(format, &fields) != nil || len(fields) != 1 {
				return nil, errors.New("third-party GLM Chat cannot preserve structured output")
			}
			var kind string
			if common.Unmarshal(fields["type"], &kind) != nil || kind != "text" && kind != "json_object" {
				return nil, errors.New("third-party GLM Chat cannot preserve structured output")
			}
		}
	}
	return r, nil
}
func (a *Adaptor) GetRequestURL(info *relaycommon.RelayInfo) (string, error) {
	u, err := url.Parse(info.ChannelBaseUrl)
	if err != nil || u == nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
		return "", errors.New("third-party gateway requires an explicit base URL without credentials, query or fragment")
	}
	if u.Scheme != "https" && u.Scheme != "http" {
		return "", errors.New("third-party gateway requires an HTTP or HTTPS base URL")
	}
	prefix := strings.TrimRight(u.Path, "/")
	if strings.ContainsAny(prefix, "\\\r\n\t ") || strings.Contains(prefix, "//") {
		return "", errors.New("invalid gateway path")
	}
	for _, part := range strings.Split(prefix, "/") {
		if part == "." || part == ".." {
			return "", errors.New("invalid gateway path segment")
		}
	}
	prefix = strings.TrimSuffix(strings.TrimSuffix(prefix, "/chat/completions"), "/responses")
	if prefix == "" {
		prefix = "/v1"
	}
	u.Path, u.RawPath = prefix+"/chat/completions", ""
	return u.String(), nil
}
func (a *Adaptor) SetupRequestHeader(c *gin.Context, h *http.Header, info *relaycommon.RelayInfo) error {
	channel.SetupApiRequestHeader(info, c, h)
	h.Set("Content-Type", "application/json")
	h.Set("Authorization", "Bearer "+info.ApiKey)
	return nil
}
func (a *Adaptor) DoRequest(c *gin.Context, info *relaycommon.RelayInfo, reader io.Reader) (any, error) {
	c.Set("glm_thirdparty_json_object", false)
	if info.RelayMode == relayconstant.RelayModeResponsesCompact {
		return nil, invalidRequest(errors.New("third-party GLM does not support Responses compact"))
	}
	if _, err := a.GetRequestURL(info); err != nil {
		return nil, invalidRequest(err)
	}

	body, err := io.ReadAll(io.LimitReader(reader, 32*1024*1024+1))
	if err != nil {
		return nil, invalidRequest(err)
	}
	if len(body) > 32*1024*1024 {
		return nil, invalidRequest(errors.New("third-party request exceeds size limit"))
	}
	if err := common.ValidateJSONNoDuplicateObjectKeys(body); err != nil {
		return nil, invalidRequest(err)
	}
	switch info.RelayFormat {
	case types.RelayFormatOpenAIResponses:
	case types.RelayFormatOpenAI:
		body, err = chatToResponses(body)
		if err != nil {
			return nil, invalidRequest(err)
		}
	default:
		return nil, invalidRequest(errors.New("third-party GLM supports only Chat and Responses"))
	}
	codec, wire, err := glmthirdparty.Prepare(body)
	if err != nil {
		return nil, invalidRequest(err)
	}
	chat, err := glmthirdparty.ResponsesToChat(wire)
	if err != nil {
		return nil, invalidRequest(err)
	}
	jsonObject := gjson.GetBytes(chat, "response_format.type").String() == "json_object"
	if jsonObject && info.IsStream {
		return nil, invalidRequest(errors.New("third-party GLM JSON output requires a non-streaming request"))
	}
	c.Set("glm_thirdparty_json_object", jsonObject)
	info.GLMToolCodec = codec
	info.UpstreamRequestBodySize = int64(len(chat))
	c.Set("glm_responses_chat_fallback", true)
	// One upstream attempt, no native Responses probe and no official fallback.
	return channel.DoApiRequest(a, c, info, bytes.NewReader(chat))
}
func (a *Adaptor) DoResponse(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (any, *types.NewAPIError) {
	if c.GetBool("glm_thirdparty_json_object") {
		if err := validateJSONObjectResponse(resp, info.IsStream); err != nil {
			code := "invalid_response_format"
			var protocol *glmbridge.Error
			if errors.As(err, &protocol) {
				code = protocol.Code
			}
			return nil, types.WithOpenAIError(types.OpenAIError{Type: "upstream_protocol_error", Code: code, Message: err.Error()}, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
		}
	}
	if info.RelayFormat == types.RelayFormatOpenAIResponses {
		if info.IsStream {
			return openai.OaiChatToResponsesStreamHandler(c, info, resp)
		}
		return openai.OaiChatToResponsesHandler(c, info, resp)
	}
	upstreamStream := resp != nil && strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream")
	if upstreamStream && !info.IsStream {
		return openai.OaiGLMChatFallbackToChatBufferedStreamHandler(c, info, resp)
	}
	if info.IsStream {
		return openai.OaiGLMChatFallbackToChatStreamHandler(c, info, resp)
	}
	return openai.OaiGLMChatFallbackToChatHandler(c, info, resp)
}

// JSON mode is deliberately buffered: no client output or canonical transcript
// is committed before the full upstream object and normal terminal are checked.
func validateJSONObjectResponse(resp *http.Response, stream bool) error {
	if resp == nil || resp.Body == nil {
		return errors.New("missing third-party GLM JSON response")
	}
	original := resp.Body
	defer original.Close()
	if stream || strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		return errors.New("third-party GLM JSON output returned an unexpected stream")
	}
	body, err := io.ReadAll(io.LimitReader(original, 32*1024*1024+1))
	if err != nil {
		return err
	}
	if len(body) > 32*1024*1024 {
		return errors.New("third-party GLM JSON response exceeds size limit")
	}
	if err = glmthirdparty.ValidateJSONObjectChatResponse(body); err != nil {
		return err
	}
	resp.Body = io.NopCloser(bytes.NewReader(body))
	return nil
}

func invalidRequest(err error) *types.NewAPIError {
	return types.NewOpenAIError(err, types.ErrorCodeConvertRequestFailed, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
}
