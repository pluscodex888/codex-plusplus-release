package redisqueue

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	internallogging "github.com/router-for-me/CLIProxyAPI/v7/internal/logging"
	coreusage "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/usage"
)

func init() {
	coreusage.RegisterPlugin(&usageQueuePlugin{})
}

type usageQueuePlugin struct{}

func (p *usageQueuePlugin) HandleUsage(ctx context.Context, record coreusage.Record) {
	if p == nil {
		return
	}
	if !Enabled() || !UsageStatisticsEnabled() {
		return
	}

	timestamp := record.RequestedAt
	if timestamp.IsZero() {
		timestamp = time.Now()
	}

	modelName := strings.TrimSpace(record.Model)
	if modelName == "" {
		modelName = "unknown"
	}
	aliasName := strings.TrimSpace(record.Alias)
	if aliasName == "" {
		aliasName = modelName
	}
	provider := strings.TrimSpace(record.Provider)
	if provider == "" {
		provider = "unknown"
	}
	executorType := strings.TrimSpace(record.ExecutorType)
	if executorType == "" {
		executorType = "unknown"
	}
	authType := strings.TrimSpace(record.AuthType)
	if authType == "" {
		authType = "unknown"
	}
	apiKey := strings.TrimSpace(record.APIKey)
	requestID := strings.TrimSpace(internallogging.GetRequestID(ctx))
	answerSessionID := strings.TrimSpace(internallogging.GetAnswerSessionID(ctx))
	reasoningEffort := strings.TrimSpace(record.ReasoningEffort)
	if reasoningEffort == "" {
		reasoningEffort = coreusage.ReasoningEffortFromContext(ctx)
	}
	serviceTier := strings.TrimSpace(record.ServiceTier)
	if serviceTier == "" {
		serviceTier = coreusage.ServiceTierFromContext(ctx)
	}

	tokens := tokenStats{
		TokenSource:           record.Detail.TokenSource,
		TokensEstimated:       record.Detail.TokensEstimated,
		CacheTokensUnknown:    record.Detail.CacheTokensUnknown,
		EstimatedCachedTokens: record.Detail.EstimatedCachedTokens,
		InputTokens:           record.Detail.InputTokens,
		OutputTokens:          record.Detail.OutputTokens,
		ReasoningTokens:       record.Detail.ReasoningTokens,
		CachedTokens:          record.Detail.CachedTokens,
		CacheReadTokens:       record.Detail.CacheReadTokens,
		CacheCreationTokens:   record.Detail.CacheCreationTokens,
		TotalTokens:           record.Detail.TotalTokens,
	}
	if tokens.TotalTokens == 0 {
		tokens.TotalTokens = tokens.InputTokens + tokens.OutputTokens + tokens.ReasoningTokens
	}
	if tokens.TotalTokens == 0 {
		tokens.TotalTokens = tokens.InputTokens + tokens.OutputTokens + tokens.ReasoningTokens + tokens.CachedTokens
	}

	failed := record.Failed
	if !failed {
		failed = !resolveSuccess(ctx)
	}
	fail := resolveFail(ctx, record, failed)

	detail := requestDetail{
		Timestamp:       timestamp,
		LatencyMs:       record.Latency.Milliseconds(),
		TTFTMs:          record.TTFT.Milliseconds(),
		Source:          record.Source,
		AuthIndex:       record.AuthIndex,
		Tokens:          tokens,
		Failed:          failed,
		Fail:            fail,
		ResponseHeaders: record.ResponseHeaders,
	}

	payload, err := json.Marshal(queuedUsageDetail{
		SessionAuditObserved: record.SessionAuditObserved,
		SessionID:            record.SessionID,
		PromptCacheKey:       record.PromptCacheKey,
		requestDetail:        detail,
		Provider:             provider,
		ExecutorType:         executorType,
		Model:                modelName,
		Alias:                aliasName,
		Endpoint:             resolveEndpoint(ctx),
		AuthType:             authType,
		APIKey:               apiKey,
		RequestID:            requestID,
		AnswerSessionID:      answerSessionID,
		ReasoningEffort:      reasoningEffort,
		ServiceTier:          serviceTier,
		RequestBody:          record.RequestBody,
		ResponseBody:         record.ResponseBody,
		RegisteredEmail:      strings.TrimSpace(record.RegisteredEmail),
		RelayDiagnostics:     record.RelayDiagnostics,
		RegisteredUserID:     record.RegisteredUserID,
		AnswerUserID:         record.AnswerUserID,
		UserIDSource:         record.UserIDSource,
	})
	if err != nil {
		return
	}
	Enqueue(payload)
}

type queuedUsageDetail struct {
	SessionAuditObserved bool            `json:"session_audit_observed,omitempty"`
	SessionID            string          `json:"session_id,omitempty"`
	PromptCacheKey       string          `json:"prompt_cache_key,omitempty"`
	AnswerUserID         string          `json:"answer_user_id,omitempty"`
	RelayDiagnostics     json.RawMessage `json:"relay_diagnostics,omitempty"`
	RegisteredUserID     string          `json:"registered_user_id,omitempty"`
	UserIDSource         string          `json:"user_id_source,omitempty"`
	requestDetail
	Provider        string `json:"provider"`
	ExecutorType    string `json:"executor_type"`
	Model           string `json:"model"`
	Alias           string `json:"alias"`
	Endpoint        string `json:"endpoint"`
	AuthType        string `json:"auth_type"`
	APIKey          string `json:"api_key"`
	RequestID       string `json:"request_id"`
	AnswerSessionID string `json:"answer_session_id,omitempty"`
	ReasoningEffort string `json:"reasoning_effort"`
	ServiceTier     string `json:"service_tier"`
	RequestBody     string `json:"request_body,omitempty"`
	ResponseBody    string `json:"response_body,omitempty"`
	RegisteredEmail string `json:"registered_email,omitempty"`
}

type requestDetail struct {
	Timestamp       time.Time   `json:"timestamp"`
	LatencyMs       int64       `json:"latency_ms"`
	TTFTMs          int64       `json:"ttft_ms"`
	Source          string      `json:"source"`
	AuthIndex       string      `json:"auth_index"`
	Tokens          tokenStats  `json:"tokens"`
	Failed          bool        `json:"failed"`
	Fail            failDetail  `json:"fail"`
	ResponseHeaders http.Header `json:"response_headers,omitempty"`
}

type tokenStats struct {
	TokenSource           string `json:"usage_source,omitempty"`
	TokensEstimated       bool   `json:"tokens_estimated,omitempty"`
	CacheTokensUnknown    bool   `json:"cache_tokens_unknown,omitempty"`
	EstimatedCachedTokens *int64 `json:"estimated_cached_tokens,omitempty"`
	InputTokens           int64  `json:"input_tokens"`
	OutputTokens          int64  `json:"output_tokens"`
	ReasoningTokens       int64  `json:"reasoning_tokens"`
	CachedTokens          int64  `json:"cached_tokens"`
	CacheReadTokens       int64  `json:"cache_read_tokens"`
	CacheCreationTokens   int64  `json:"cache_creation_tokens"`
	TotalTokens           int64  `json:"total_tokens"`
}

type failDetail struct {
	StatusCode int    `json:"status_code"`
	Body       string `json:"body"`
}

func resolveFail(ctx context.Context, record coreusage.Record, failed bool) failDetail {
	fail := failDetail{
		StatusCode: record.Fail.StatusCode,
		Body:       strings.TrimSpace(record.Fail.Body),
	}
	if !failed {
		return failDetail{StatusCode: 200}
	}
	if fail.StatusCode <= 0 {
		fail.StatusCode = internallogging.GetResponseStatus(ctx)
	}
	if fail.StatusCode <= 0 {
		fail.StatusCode = 500
	}
	return fail
}

func resolveSuccess(ctx context.Context) bool {
	status := internallogging.GetResponseStatus(ctx)
	if status == 0 {
		return true
	}
	return status < httpStatusBadRequest
}

func resolveEndpoint(ctx context.Context) string {
	return strings.TrimSpace(internallogging.GetEndpoint(ctx))
}

const httpStatusBadRequest = 400
