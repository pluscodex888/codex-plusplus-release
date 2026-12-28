package service

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func geminiTeamUsageObserver(t *testing.T) (*gin.Context, *TeamRoleRelay) {
	t.Helper()
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	o := &TeamRoleRelay{}
	c.Request = httptest.NewRequest("POST", "/v1/responses", nil)
	c.Request = c.Request.WithContext(WithTeamRoleRelay(c.Request.Context(), o))
	return c, o
}

func readGeminiTeamUsage(t *testing.T, o *TeamRoleRelay) dto.TeamUsageMeasurement {
	t.Helper()
	doc := o.Billing.UsageDocument()
	require.NotNil(t, doc)
	var got dto.TeamUsageMeasurement
	require.NoError(t, common.Unmarshal([]byte(*doc), &got))
	return got
}

func TestTeamUsageGeminiPartialSnapshotsPreservePresence(t *testing.T) {
	c, o := geminiTeamUsageObserver(t)
	ObserveTeamGeminiProviderUsage(c, []byte(`{"usageMetadata":{"promptTokenCount":20,"cachedContentTokenCount":5,"private":"never store"},"text":"private prompt"}`))
	got := readGeminiTeamUsage(t, o)
	assert.Nil(t, got.Tokens.Input, "tool prompt component is not known")
	assert.Nil(t, got.Tokens.Output)
	assert.Equal(t, usageInt(5), got.Tokens.CacheRead)
	assert.Nil(t, got.Tokens.CacheWrite)
	ObserveTeamGeminiProviderUsage(c, []byte(`{"usageMetadata":{"toolUsePromptTokenCount":3,"candidatesTokenCount":4}}`))
	got = readGeminiTeamUsage(t, o)
	assert.Equal(t, usageInt(23), got.Tokens.Input)
	assert.Nil(t, got.Tokens.Output, "thinking component is not known")
	final := `{"thoughtsTokenCount":2,"totalTokenCount":29}`
	ObserveTeamGeminiProviderUsage(c, []byte(`{"usageMetadata":`+final+`}`))
	got = readGeminiTeamUsage(t, o)
	assert.Equal(t, usageInt(23), got.Tokens.Input)
	assert.Equal(t, usageInt(6), got.Tokens.Output)
	assert.Equal(t, usageInt(2), got.Tokens.Reasoning)
	assert.Equal(t, usageInt(5), got.Tokens.CacheRead)
	assert.True(t, got.Actual)
	assert.True(t, got.InputIncludesCache)
	assert.True(t, got.ReasoningIncludedInOutput)
	assert.Equal(t, TeamBytesDigest([]byte(final)), got.ProviderUsageSHA256)
	assert.Equal(t, TeamBytesDigest(got.RawUsage), got.RawUsageSHA256)
	assert.NotContains(t, string(got.RawUsage), "private")
	require.NoError(t, validateTeamUsageMeasurement(got))
	for _, frame := range []string{`{}`, `{"usageMetadata":null}`, `{"usageMetadata":{}}`, `{"usageMetadata":{"cachedContentTokenCount":null}}`} {
		ObserveTeamGeminiProviderUsage(c, []byte(frame))
		assert.Equal(t, got, readGeminiTeamUsage(t, o), frame)
	}
	// Repeated cumulative counters replace a leaf; they are never summed.
	ObserveTeamGeminiProviderUsage(c, []byte(`{"usageMetadata":{"promptTokenCount":20,"cachedContentTokenCount":0}}`))
	got = readGeminiTeamUsage(t, o)
	assert.Equal(t, usageInt(23), got.Tokens.Input)
	assert.Equal(t, usageInt(0), got.Tokens.CacheRead)
	assert.Equal(t, usageInt(6), got.Tokens.Output)
}

func TestTeamUsageGeminiMissingComponentsNeverBorrowBillingEstimates(t *testing.T) {
	for _, tc := range []struct {
		name, metadata           string
		input, output, reasoning *int64
	}{
		{"prompt_without_tool", `{"promptTokenCount":10,"candidatesTokenCount":3,"thoughtsTokenCount":0}`, nil, usageInt(3), usageInt(0)},
		{"tool_without_prompt", `{"toolUsePromptTokenCount":2,"totalTokenCount":12}`, nil, nil, nil},
		{"candidate_without_thought", `{"promptTokenCount":10,"toolUsePromptTokenCount":0,"candidatesTokenCount":3,"totalTokenCount":13}`, usageInt(10), nil, nil},
		{"thought_without_candidate", `{"thoughtsTokenCount":4,"totalTokenCount":14}`, nil, nil, usageInt(4)},
		{"explicit_zeros", `{"promptTokenCount":0,"toolUsePromptTokenCount":0,"candidatesTokenCount":0,"thoughtsTokenCount":0}`, usageInt(0), usageInt(0), usageInt(0)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, o := geminiTeamUsageObserver(t)
			ObserveTeamGeminiProviderUsage(c, []byte(`{"usageMetadata":`+tc.metadata+`}`))
			billing := &dto.Usage{PromptTokens: 100, CompletionTokens: 17, PromptTokensDetails: dto.InputTokenDetails{CachedTokens: 31}}
			before := *billing
			observeTeamBillingUsage(c, &relaycommon.RelayInfo{}, billing)
			got := readGeminiTeamUsage(t, o)
			assert.Equal(t, tc.input, got.Tokens.Input)
			assert.Equal(t, tc.output, got.Tokens.Output)
			assert.Equal(t, tc.reasoning, got.Tokens.Reasoning)
			assert.Nil(t, got.Tokens.CacheRead)
			assert.Nil(t, got.Tokens.CacheWrite)
			assert.Equal(t, before, *billing, "ordinary billing DTO is unchanged")
		})
	}
}

func TestTeamUsageGeminiRejectsInvalidCountersAndEmptyEvidence(t *testing.T) {
	for _, value := range []string{"null", "-1", "1.5", "1.0000000000000001", "4503599627370497", `"0"`, "true", "{}"} {
		t.Run(value, func(t *testing.T) {
			c, o := geminiTeamUsageObserver(t)
			ObserveTeamGeminiProviderUsage(c, []byte(`{"usageMetadata":{"promptTokenCount":`+value+`}}`))
			assert.Nil(t, o.Billing.UsageDocument())
		})
	}
	for _, frame := range []string{`{}`, `{"usageMetadata":null}`, `{"usageMetadata":{}}`, `{"usageMetadata":{"promptTokenCount":1,"promptTokenCount":2}}`, `{"usageMetadata":{"private":"` + strings.Repeat("x", 64<<10) + `"}}`} {
		c, o := geminiTeamUsageObserver(t)
		ObserveTeamGeminiProviderUsage(c, []byte(frame))
		assert.Nil(t, o.Billing.UsageDocument())
	}
	c, o := geminiTeamUsageObserver(t)
	ObserveTeamGeminiProviderUsage(c, []byte(`{"usageMetadata":{"promptTokenCount":4503599627370496,"toolUsePromptTokenCount":4503599627370496}}`))
	assert.Nil(t, readGeminiTeamUsage(t, o).Tokens.Input, "sum above safe integer stays unknown")
	plain, _ := gin.CreateTestContext(httptest.NewRecorder())
	plain.Request = httptest.NewRequest("POST", "/v1/responses", nil)
	assert.NotPanics(t, func() { ObserveTeamGeminiProviderUsage(plain, []byte(`{"usageMetadata":{"promptTokenCount":1}}`)) })
}

func TestTeamUsageGeminiModalityEvidenceSurvivesPartialFrames(t *testing.T) {
	for _, key := range []string{"promptTokensDetails", "toolUsePromptTokensDetails", "candidatesTokensDetails", "cacheTokensDetails"} {
		for _, modality := range []string{"IMAGE", "AUDIO", "VIDEO", "new-provider-kind", ""} {
			t.Run(key+"/"+modality, func(t *testing.T) {
				c, o := geminiTeamUsageObserver(t)
				ObserveTeamGeminiProviderUsage(c, []byte(`{"usageMetadata":{"`+key+`":[{"modality":"`+modality+`","tokenCount":4}]}}`))
				ObserveTeamGeminiProviderUsage(c, []byte(`{"usageMetadata":{"candidatesTokenCount":3,"`+key+`":[{"modality":"TEXT","tokenCount":2}]}}`))
				got := readGeminiTeamUsage(t, o)
				assert.True(t, teamUsageGeminiHasNonText(got.RawUsage))
				if modality == "new-provider-kind" || modality == "" {
					assert.Contains(t, string(got.RawUsage), `"unknown_nontext":1`)
					assert.NotContains(t, string(got.RawUsage), "new-provider-kind")
				}
			})
		}
	}
	c, o := geminiTeamUsageObserver(t)
	ObserveTeamGeminiProviderUsage(c, []byte(`{"usageMetadata":{"promptTokensDetails":[{"modality":"TEXT","tokenCount":8},{"modality":"IMAGE","tokenCount":0}]}}`))
	assert.False(t, teamUsageGeminiHasNonText(readGeminiTeamUsage(t, o).RawUsage))
	assert.False(t, teamUsageGeminiHasNonText(json.RawMessage(`{}`)))
}
