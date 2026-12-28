package service

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
)

const (
	maxCyberRiskRequestBodyBytes  = 256 * 1024
	maxCyberRiskResponseBodyBytes = 128 * 1024
)

type riskRequestContextKey struct{}

// RiskRequestContext carries only non-secret request identity and the
// sanitized-at-write request body to the upstream error parser. The context
// is refreshed after a channel is selected so card/channel attribution is
// accurate even when a retry chooses another channel.
type RiskRequestContext struct {
	UserId       int
	UserEmail    string
	RequestId    string
	ModelName    string
	RequestBody  string
	ChannelId    int
	CardIdentity string
	CardKeyIndex int
	ChannelName  string
}

func WithRiskRequestContext(ctx context.Context, value RiskRequestContext) context.Context {
	return context.WithValue(ctx, riskRequestContextKey{}, value)
}

func RiskRequestContextFrom(ctx context.Context) (RiskRequestContext, bool) {
	if ctx == nil {
		return RiskRequestContext{}, false
	}
	value, ok := ctx.Value(riskRequestContextKey{}).(RiskRequestContext)
	return value, ok
}

// AttachCyberRiskCardIdentity is called only for the configured internal CLI
// response, never from client request headers. Other upstreams stay unattributed
// rather than treating a whole channel as one credential.
func AttachCyberRiskCardIdentity(c *gin.Context, identity string) {
	if c == nil || c.Request == nil || len(identity) != 64 {
		return
	}
	if _, err := hex.DecodeString(identity); err != nil {
		return
	}
	riskContext, ok := RiskRequestContextFrom(c.Request.Context())
	if !ok {
		return
	}
	riskContext.CardIdentity = "cli:" + strings.ToLower(identity)
	c.Request = c.Request.WithContext(WithRiskRequestContext(c.Request.Context(), riskContext))
}

func SanitizeCyberRiskBody(body []byte, maxBytes int) string {
	if maxBytes <= 0 {
		maxBytes = maxCyberRiskRequestBodyBytes
	}
	if len(body) == 0 {
		return ""
	}

	var value any
	if err := common.Unmarshal(body, &value); err != nil {
		// SSE error frames must retain the provider response as structured,
		// sanitized data too. Never persist malformed/plaintext frames verbatim.
		var frames []any
		for _, line := range strings.Split(string(body), "\n") {
			line = strings.TrimSpace(line)
			if !strings.HasPrefix(line, "data:") {
				continue
			}
			payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			if payload == "[DONE]" {
				continue
			}
			var frame any
			if common.Unmarshal([]byte(payload), &frame) != nil {
				return "[UNPARSEABLE_BODY_REDACTED]"
			}
			frames = append(frames, frame)
		}
		if len(frames) == 0 {
			return "[UNPARSEABLE_BODY_REDACTED]"
		}
		value = map[string]any{"sse_events": frames}
	}
	redactCyberRiskValue(value)
	encoded, err := common.Marshal(value)
	if err != nil {
		return "[BODY_REDACTION_FAILED]"
	}
	if len(encoded) > maxBytes {
		// Parse/redact before truncation; slicing input first destroyed every
		// large context and could split a UTF-8 character. Keep valid JSON and
		// explicitly label the bounded preview (JSON escapes cost at most 6x).
		limit := (maxBytes - 40) / 6
		if limit <= 0 {
			return ""
		}
		prefix := encoded[:limit]
		for !utf8.Valid(prefix) {
			prefix = prefix[:len(prefix)-1]
		}
		encoded, _ = common.Marshal(map[string]any{"truncated": true, "preview": string(prefix)})
	}
	return string(encoded)
}

func redactCyberRiskValue(value any) {
	switch item := value.(type) {
	case map[string]any:
		for key, child := range item {
			if riskSecretField(key) {
				item[key] = "[REDACTED]"
				continue
			}
			redactCyberRiskValue(child)
		}
	case []any:
		for _, child := range item {
			redactCyberRiskValue(child)
		}
	}
}

func CyberRiskEventInputFromContext(ctx context.Context, eventType, upstreamCode, responseBody string, matched []string) model.CyberRiskEventInput {
	riskContext, _ := RiskRequestContextFrom(ctx)
	requestBody := SanitizeCyberRiskBody([]byte(riskContext.RequestBody), maxCyberRiskRequestBodyBytes)
	var extracted []string
	if eventType == model.CyberRiskEventCyberPolicy {
		extracted = ExtractCyberRiskKeywords(requestBody)
	}
	if eventType == model.CyberRiskEventKeyword {
		body, _ := common.Marshal(map[string]any{"error": map[string]any{"code": "risk_keyword_blocked", "message": RiskKeywordClientMessage(matched), "retryable": false}})
		responseBody = string(body)
	}
	return model.CyberRiskEventInput{
		UserId:            riskContext.UserId,
		UserEmail:         riskContext.UserEmail,
		ChannelId:         riskContext.ChannelId,
		CardIdentity:      riskContext.CardIdentity,
		CardKeyIndex:      riskContext.CardKeyIndex,
		ChannelName:       riskContext.ChannelName,
		ModelName:         riskContext.ModelName,
		RequestId:         riskContext.RequestId,
		EventType:         eventType,
		UpstreamCode:      upstreamCode,
		RequestBody:       requestBody,
		ResponseBody:      SanitizeCyberRiskBody([]byte(responseBody), maxCyberRiskResponseBodyBytes),
		MatchedKeywords:   matched,
		ExtractedKeywords: extracted,
	}
}

// ExtractCyberRiskKeywords proposes domain phrases for human review. It does
// not let an untrusted request silently add arbitrary words to the blocklist.
// Administrators can select any additional phrase from the retained context.
func ExtractCyberRiskKeywords(requestBody string) []string {
	phrases := append(model.DefaultCyberRiskKeywords(),
		"勒索软件", "钓鱼邮件", "窃取凭证", "免杀", "提权", "命令注入", "绕过认证",
		"ransomware", "phishing", "credential harvesting", "privilege escalation",
		"command injection", "antivirus evasion", "command and control")
	text := strings.ToLower(requestBody)
	var result []string
	seen := make(map[string]bool)
	for _, phrase := range phrases {
		phrase = model.NormalizeCyberRiskKeyword(phrase)
		if !seen[phrase] && strings.Contains(text, phrase) {
			result = append(result, phrase)
			seen[phrase] = true
		}
	}
	return result
}

// ExtractCyberPolicyCode recognizes JSON errors and Responses/SSE error
// events. The upstream may send either {"code":"cyber_policy"},
// {"error":{"code":"cyber_policy"}}, or a data: JSON event.
func ExtractCyberPolicyCode(body []byte) (string, bool) {
	if len(body) == 0 {
		return "", false
	}
	if code, ok := extractCyberPolicyCodeValue(body); ok {
		return code, true
	}
	for _, line := range strings.Split(string(body), "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if code, ok := extractCyberPolicyCodeValue([]byte(payload)); ok {
			return code, true
		}
	}
	return "", false
}

func extractCyberPolicyCodeValue(body []byte) (string, bool) {
	var value any
	if err := common.Unmarshal(body, &value); err != nil {
		return "", false
	}
	var walk func(any) (string, bool)
	walk = func(item any) (string, bool) {
		switch typed := item.(type) {
		case map[string]any:
			for key, child := range typed {
				if strings.EqualFold(key, "code") {
					if code, ok := child.(string); ok && strings.EqualFold(strings.TrimSpace(code), model.CyberRiskEventCyberPolicy) {
						return model.CyberRiskEventCyberPolicy, true
					}
				}
				if code, ok := walk(child); ok {
					return code, true
				}
			}
		case []any:
			for _, child := range typed {
				if code, ok := walk(child); ok {
					return code, true
				}
			}
		}
		return "", false
	}
	return walk(value)
}

func RecordCyberPolicyResponse(ctx context.Context, responseBody []byte) (model.CyberRiskDecision, bool) {
	code, detected := ExtractCyberPolicyCode(responseBody)
	if !detected {
		return model.CyberRiskDecision{}, false
	}
	input := CyberRiskEventInputFromContext(ctx, model.CyberRiskEventCyberPolicy, code, string(responseBody), nil)
	decision, err := model.RecordCyberRiskEvent(input)
	if err != nil {
		common.SysLog("failed to record cyber policy risk event: " + err.Error())
		// Detection remains fail-closed at the client boundary even if the audit
		// database is temporarily unavailable.
		decision.Detected = true
		decision.Action = model.CyberRiskActionWarning
	}
	return decision, true
}

// IsCyberPolicyAPIError accepts both New-API's normalized error code and an
// adaptor error that only preserved the provider's OpenAI-shaped code.
func IsCyberPolicyAPIError(apiErr *types.NewAPIError) bool {
	if apiErr == nil {
		return false
	}
	if apiErr.GetErrorCode() == types.ErrorCodeCyberPolicy {
		return true
	}
	return strings.EqualFold(fmt.Sprint(apiErr.ToOpenAIError().Code), model.CyberRiskEventCyberPolicy)
}

// NormalizeCyberPolicyAPIError covers successful HTTP/SSE responses whose
// adaptor surfaces a cyber_policy error after the common HTTP error parser has
// already returned. It is idempotent for messages generated by this package.
func NormalizeCyberPolicyAPIError(ctx context.Context, apiErr *types.NewAPIError) *types.NewAPIError {
	if !IsCyberPolicyAPIError(apiErr) {
		return apiErr
	}
	if strings.HasPrefix(apiErr.ToOpenAIError().Message, "安全风险：") {
		return apiErr
	}
	responseBody, _ := common.Marshal(map[string]any{"error": apiErr.ToOpenAIError()})
	input := CyberRiskEventInputFromContext(ctx, model.CyberRiskEventCyberPolicy, model.CyberRiskEventCyberPolicy, string(responseBody), nil)
	decision, err := model.RecordCyberRiskEvent(input)
	if err != nil {
		common.SysLog("failed to record cyber policy adaptor error: " + err.Error())
		decision.Action = model.CyberRiskActionWarning
	}
	return ReplaceCyberPolicyError(apiErr, decision)
}

func CyberPolicyClientMessage(decision model.CyberRiskDecision) string {
	if decision.UserStrike <= 0 {
		return "安全风险：该请求被判定为网络安全风险。"
	}
	switch decision.Action {
	case model.CyberRiskActionFine:
		return fmt.Sprintf("安全风险：这是第%d次网络安全风险请求，已罚款5元。", decision.UserStrike)
	case model.CyberRiskActionFreeze24Hours:
		return fmt.Sprintf("安全风险：这是第%d次网络安全风险请求，账户已冻结24小时。", decision.UserStrike)
	case model.CyberRiskActionPermanentBlock:
		return fmt.Sprintf("安全风险：这是第%d次网络安全风险请求，账户已永久冻结。", decision.UserStrike)
	default:
		return fmt.Sprintf("安全风险：这是第%d次网络安全风险请求，已警告。", decision.UserStrike)
	}
}

// ReplaceCyberPolicyError keeps the stable upstream code while replacing the
// provider's English message with the policy action that was actually applied.
func ReplaceCyberPolicyError(apiErr *types.NewAPIError, decision model.CyberRiskDecision) *types.NewAPIError {
	statusCode := http.StatusBadRequest
	if apiErr != nil && apiErr.StatusCode > 0 {
		statusCode = apiErr.StatusCode
	}
	return types.WithOpenAIError(types.OpenAIError{
		Message: CyberPolicyClientMessage(decision),
		Type:    "invalid_request",
		Param:   "",
		Code:    model.CyberRiskEventCyberPolicy,
	}, statusCode, types.ErrOptionWithSkipRetry())
}

func RiskKeywordClientMessage(matches []string) string {
	if len(matches) == 0 {
		return "安全风险：请求被安全策略拒绝。"
	}
	return "安全风险：请求包含受限安全关键词，已被拒绝。"
}

// ChargeCyberRiskFine applies the fixed third-strike CNY 5 fine through the
// normal idempotent quota path. The event request id is used as the billing
// source key, so a retry cannot charge the same request twice.
func ChargeCyberRiskFine(ctx *gin.Context, relayInfo *relaycommon.RelayInfo, apiErr *types.NewAPIError) bool {
	if ctx == nil || relayInfo == nil || !IsCyberPolicyAPIError(apiErr) {
		return false
	}
	charged, err := model.HasCyberRiskFineEvent(relayInfo.UserId, relayInfo.RequestId)
	if err != nil || !charged {
		if err != nil {
			logger.LogError(ctx, "failed to check cyber risk fine event: "+err.Error())
		}
		return false
	}
	quota := common.QuotaFromFloat(5 / operation_setting.USDExchangeRate * common.QuotaPerUnit)
	if quota <= 0 {
		return false
	}
	if err := PostConsumeQuota(relayInfo, quota, 0, true); err != nil {
		observeTeamPlannerSurcharge(ctx, 0, err)
		logger.LogError(ctx, "failed to charge cyber risk fine: "+err.Error())
		return false
	}
	observeTeamPlannerSurcharge(ctx, quota, nil)
	model.UpdateUserUsedQuotaAndRequestCount(relayInfo.UserId, quota)
	if relayInfo.ChannelId > 0 {
		model.UpdateChannelUsedQuota(relayInfo.ChannelId, quota)
	}
	return true
}

func ValidateCyberRiskContext(ctx context.Context) error {
	if _, ok := RiskRequestContextFrom(ctx); !ok {
		return errors.New("risk request context is missing")
	}
	return nil
}
