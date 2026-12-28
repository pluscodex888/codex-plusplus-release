package openai

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTeamUsageChatConversionCapturesOriginalCacheAndKeepsOrdinaryBilling(t *testing.T) {
	service.InitTokenEncoders()
	oldTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = oldTimeout })
	for _, stream := range []bool{false, true} {
		t.Run(map[bool]string{false: "JSON", true: "SSE"}[stream], func(t *testing.T) {
			body := `{"id":"chatcmpl-test","model":"deepseek-chat","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":100,"completion_tokens":20,"total_tokens":120,"prompt_cache_hit_tokens":60}}`
			if stream {
				body = "data: " + `{"id":"chatcmpl-test","model":"deepseek-chat","choices":[{"index":0,"delta":{"role":"assistant","content":"ok"}}],"usage":{"prompt_tokens":100,"prompt_cache_hit_tokens":60}}` + "\n\n" +
					"data: " + `{"id":"chatcmpl-test","choices":[],"usage":{}}` + "\n\n" +
					"data: " + `{"id":"chatcmpl-test","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"completion_tokens":20,"total_tokens":120}}` + "\n\ndata: [DONE]\n\n"
			}
			var ordinary *dto.Usage
			for _, team := range []bool{false, true} {
				o := &service.TeamRoleRelay{}
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
				if team {
					c.Request = c.Request.WithContext(service.WithTeamRoleRelay(c.Request.Context(), o))
				}
				info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "deepseek-chat"}, DisablePing: true}
				response := &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{}}
				var usage *dto.Usage
				if stream {
					u, e := OaiChatToResponsesStreamHandler(c, info, response)
					usage = u
					require.Nil(t, e)
				} else {
					u, e := OaiChatToResponsesHandler(c, info, response)
					usage = u
					require.Nil(t, e)
				}
				require.NotNil(t, usage)
				if !team {
					ordinary = usage
					require.Nil(t, o.Billing.UsageDocument())
					continue
				}
				assert.Equal(t, ordinary, usage, "team observation does not change the ordinary billing DTO")
				var measured dto.TeamUsageMeasurement
				require.NotNil(t, o.Billing.UsageDocument())
				require.NoError(t, common.Unmarshal([]byte(*o.Billing.UsageDocument()), &measured))
				require.NotNil(t, measured.Tokens.Input)
				require.NotNil(t, measured.Tokens.Output)
				require.NotNil(t, measured.Tokens.CacheRead)
				assert.EqualValues(t, 100, *measured.Tokens.Input)
				assert.EqualValues(t, 20, *measured.Tokens.Output)
				assert.EqualValues(t, 60, *measured.Tokens.CacheRead)
				assert.Nil(t, measured.Tokens.CacheWrite)
			}
		})
	}
}

func TestTeamUsageNativeResponsesPartialFramesRetainCacheAndModality(t *testing.T) {
	service.InitTokenEncoders()
	oldTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = oldTimeout })
	o := &service.TeamRoleRelay{}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	c.Request = c.Request.WithContext(service.WithTeamRoleRelay(c.Request.Context(), o))
	body := "data: " + `{"type":"response.in_progress","response":{"usage":{"input_tokens":100,"input_tokens_details":{"cached_tokens":60,"image_tokens":4}}}}` + "\n\n" +
		"data: " + `{"type":"response.in_progress","response":{"usage":{}}}` + "\n\n" +
		"data: " + `{"type":"response.completed","response":{"status":"completed","usage":{"output_tokens":20}}}` + "\n\n"
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "grok-test"}, DisablePing: true}
	_, err := OaiResponsesStreamHandler(c, info, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{}})
	require.Nil(t, err)
	var measured dto.TeamUsageMeasurement
	require.NotNil(t, o.Billing.UsageDocument())
	require.NoError(t, common.Unmarshal([]byte(*o.Billing.UsageDocument()), &measured))
	require.NotNil(t, measured.Tokens.Input)
	require.NotNil(t, measured.Tokens.Output)
	require.NotNil(t, measured.Tokens.CacheRead)
	assert.EqualValues(t, 100, *measured.Tokens.Input)
	assert.EqualValues(t, 20, *measured.Tokens.Output)
	assert.EqualValues(t, 60, *measured.Tokens.CacheRead)
	assert.Contains(t, string(measured.RawUsage), `"image_tokens":4`)
}

func TestTeamUsageChatErrorFrameRetainsMeasuredUsageWithoutCompleting(t *testing.T) {
	oldTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = oldTimeout })
	var ordinaryBody, ordinaryError string
	for _, team := range []bool{false, true} {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		o := &service.TeamRoleRelay{}
		if team {
			c.Request = c.Request.WithContext(service.WithTeamRoleRelay(c.Request.Context(), o))
		}
		body := "data: " + `{"error":{"type":"server_error","code":"provider_failed","message":"fixture failure"},"usage":{"prompt_tokens":100,"completion_tokens":7,"prompt_cache_hit_tokens":60}}` + "\n\n"
		info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "deepseek-chat"}, DisablePing: true}
		usage, err := OaiChatToResponsesStreamHandler(c, info, &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{}})
		require.NotNil(t, err)
		require.Nil(t, usage)
		assert.NotContains(t, recorder.Body.String(), "response.completed")
		_, completed := o.TerminalResponse()
		assert.False(t, completed)
		if !team {
			ordinaryBody, ordinaryError = recorder.Body.String(), err.Error()
			require.Nil(t, o.Billing.UsageDocument())
			continue
		}
		assert.Equal(t, ordinaryError, err.Error())
		// The error contract stays the same; generated response IDs may differ.
		assert.Equal(t, strings.Contains(ordinaryBody, "response.failed"), strings.Contains(recorder.Body.String(), "response.failed"))
		var measured dto.TeamUsageMeasurement
		require.NotNil(t, o.Billing.UsageDocument())
		require.NoError(t, common.Unmarshal([]byte(*o.Billing.UsageDocument()), &measured))
		require.NotNil(t, measured.Tokens.Input)
		require.NotNil(t, measured.Tokens.Output)
		require.NotNil(t, measured.Tokens.CacheRead)
		assert.EqualValues(t, 100, *measured.Tokens.Input)
		assert.EqualValues(t, 7, *measured.Tokens.Output)
		assert.EqualValues(t, 60, *measured.Tokens.CacheRead)
	}
}
