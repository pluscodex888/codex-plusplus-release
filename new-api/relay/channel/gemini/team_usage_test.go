package gemini

import (
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Runs the production converter/scanner with a local upstream body. The team
// observer is the only variation; neither branch sends a model request.
func runTeamUsageGeminiHandler(t *testing.T, stream, team bool, body string) (string, *dto.Usage, *dto.TeamUsageMeasurement) {
	t.Helper()
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	c.Set(common.RequestIdKey, "team-gemini-usage-fixture")
	o := &service.TeamRoleRelay{}
	if team {
		c.Request = c.Request.WithContext(service.WithTeamRoleRelay(c.Request.Context(), o))
	}
	resp := &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
	var usage *dto.Usage
	if stream {
		result, apiErr := GeminiResponsesStreamHandler(c, newGeminiResponsesRelayInfo(true), resp)
		require.Nil(t, apiErr)
		usage = result
	} else {
		result, apiErr := GeminiResponsesHandler(c, newGeminiResponsesRelayInfo(false), resp)
		require.Nil(t, apiErr)
		usage = result
	}
	require.NotNil(t, usage)
	require.Equal(t, http.StatusOK, w.Code)
	var measured *dto.TeamUsageMeasurement
	if doc := o.Billing.UsageDocument(); doc != nil {
		measured = &dto.TeamUsageMeasurement{}
		require.NoError(t, common.Unmarshal([]byte(*doc), measured))
	}
	// The existing handler creates timestamps at invocation. Everything else,
	// including response IDs, content, event order and canonical usage bytes,
	// must remain exactly equal with/without the marker.
	normalized := regexp.MustCompile(`"created_at":\d+`).ReplaceAllString(w.Body.String(), `"created_at":0`)
	return normalized, usage, measured
}

func TestTeamUsageGeminiResponsesPresenceAndOrdinaryCompatibility(t *testing.T) {
	gin.SetMode(gin.TestMode)
	oldTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = oldTimeout })
	service.InitTokenEncoders()
	integer := func(n int64) *int64 { return &n }
	for _, tc := range []struct {
		name, metadata                   string
		input, output, cached, reasoning *int64
	}{
		{"complete", `{"promptTokenCount":10,"toolUsePromptTokenCount":7,"candidatesTokenCount":4,"thoughtsTokenCount":2,"totalTokenCount":23,"cachedContentTokenCount":3}`, integer(17), integer(6), integer(3), integer(2)},
		{"explicit_zero", `{"promptTokenCount":10,"toolUsePromptTokenCount":0,"candidatesTokenCount":0,"thoughtsTokenCount":0,"totalTokenCount":10,"cachedContentTokenCount":0}`, integer(10), integer(0), integer(0), integer(0)},
		{"missing_tool_and_thought", `{"promptTokenCount":10,"candidatesTokenCount":4,"totalTokenCount":14,"cachedContentTokenCount":3}`, nil, nil, integer(3), nil},
		{"missing_prompt_and_candidate", `{"toolUsePromptTokenCount":7,"thoughtsTokenCount":2,"totalTokenCount":9}`, nil, nil, nil, integer(2)},
		{"cache_null", `{"promptTokenCount":10,"toolUsePromptTokenCount":0,"candidatesTokenCount":4,"thoughtsTokenCount":0,"totalTokenCount":14,"cachedContentTokenCount":null}`, integer(10), integer(4), nil, integer(0)},
	} {
		for _, stream := range []bool{false, true} {
			name := tc.name + "/json"
			if stream {
				name = tc.name + "/stream"
			}
			t.Run(name, func(t *testing.T) {
				body := `{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"hello"}]},"finishReason":"STOP"}],"usageMetadata":` + tc.metadata + `}`
				if stream {
					body = "data: " + body + "\n\ndata: [DONE]\n\n"
				}
				plainBytes, plainUsage, plainObserved := runTeamUsageGeminiHandler(t, stream, false, body)
				teamBytes, teamUsage, measured := runTeamUsageGeminiHandler(t, stream, true, body)
				assert.Equal(t, plainBytes, teamBytes)
				assert.Equal(t, plainUsage, teamUsage)
				assert.Nil(t, plainObserved)
				require.NotNil(t, measured)
				assert.True(t, measured.Actual)
				assert.Equal(t, tc.input, measured.Tokens.Input)
				assert.Equal(t, tc.output, measured.Tokens.Output)
				assert.Equal(t, tc.cached, measured.Tokens.CacheRead)
				assert.Equal(t, tc.reasoning, measured.Tokens.Reasoning)
				assert.Nil(t, measured.Tokens.CacheWrite)
				assert.Equal(t, service.TeamBytesDigest([]byte(tc.metadata)), measured.ProviderUsageSHA256)
			})
		}
	}
}

func TestTeamUsageGeminiResponsesStreamMergesOriginalPartialMetadata(t *testing.T) {
	gin.SetMode(gin.TestMode)
	oldTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = oldTimeout })
	service.InitTokenEncoders()
	frames := []string{
		`{"candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"hello"}]}}],"usageMetadata":{"promptTokenCount":10,"cachedContentTokenCount":3,"promptTokensDetails":[{"modality":"IMAGE","tokenCount":2}],"private":"do not persist"}}`,
		`{"usageMetadata":{"toolUsePromptTokenCount":7,"candidatesTokenCount":4}}`,
		`{"usageMetadata":{"thoughtsTokenCount":2,"totalTokenCount":23}}`,
		`{"usageMetadata":{}}`,
		`{"usageMetadata":null}`,
		`{"candidates":[{"index":0,"content":{"role":"model","parts":[]},"finishReason":"STOP"}]}`,
	}
	var body strings.Builder
	for _, frame := range frames {
		body.WriteString("data: " + frame + "\n\n")
	}
	body.WriteString("data: [DONE]\n\n")
	plainBytes, plainUsage, plainObserved := runTeamUsageGeminiHandler(t, true, false, body.String())
	teamBytes, teamUsage, measured := runTeamUsageGeminiHandler(t, true, true, body.String())
	assert.Equal(t, plainBytes, teamBytes)
	assert.Equal(t, plainUsage, teamUsage, "canonical billing remains the existing converter's result")
	assert.Nil(t, plainObserved)
	require.NotNil(t, measured)
	require.NotNil(t, measured.Tokens.Input)
	require.NotNil(t, measured.Tokens.Output)
	require.NotNil(t, measured.Tokens.CacheRead)
	require.NotNil(t, measured.Tokens.Reasoning)
	assert.EqualValues(t, 17, *measured.Tokens.Input)
	assert.EqualValues(t, 6, *measured.Tokens.Output)
	assert.EqualValues(t, 3, *measured.Tokens.CacheRead)
	assert.EqualValues(t, 2, *measured.Tokens.Reasoning)
	assert.Nil(t, measured.Tokens.CacheWrite)
	assert.Contains(t, string(measured.RawUsage), `"promptTokensDetails":{"IMAGE":2}`)
	assert.NotContains(t, string(measured.RawUsage), "private")
	assert.NotContains(t, string(measured.RawUsage), "hello")
	assert.Equal(t, service.TeamBytesDigest(measured.RawUsage), measured.RawUsageSHA256)
	assert.Equal(t, service.TeamBytesDigest([]byte(`{"thoughtsTokenCount":2,"totalTokenCount":23}`)), measured.ProviderUsageSHA256)
}

func TestTeamUsageGeminiResponsesEmptyMetadataStaysUnknown(t *testing.T) {
	for _, metadata := range []string{"{}", "null"} {
		t.Run(metadata, func(t *testing.T) {
			body := `{"candidates":[{"content":{"role":"model","parts":[{"text":"hello"}]},"finishReason":"STOP"}],"usageMetadata":` + metadata + `}`
			plainBytes, plainUsage, _ := runTeamUsageGeminiHandler(t, false, false, body)
			teamBytes, teamUsage, measured := runTeamUsageGeminiHandler(t, false, true, body)
			assert.Equal(t, plainBytes, teamBytes)
			assert.Equal(t, plainUsage, teamUsage)
			assert.Nil(t, measured)
		})
	}
}
