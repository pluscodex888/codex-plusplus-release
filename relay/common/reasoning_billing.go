package common

import (
	"strings"

	appcommon "github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/setting/reasoning"
	"github.com/QuantumNous/new-api/types"
	"github.com/tidwall/gjson"
)

const ReasoningEffortRatioKey = "reasoning_effort"

func SetReasoningEffortFromRequest(info *RelayInfo, request dto.Request) {
	if info == nil {
		return
	}
	if effort := ExtractReasoningEffort(request, info.OriginModelName); effort != "" {
		info.ReasoningEffort = effort
	}
}

func ExtractReasoningEffort(request dto.Request, modelName string) string {
	switch req := request.(type) {
	case *dto.GeneralOpenAIRequest:
		if effort := NormalizeReasoningEffort(req.ReasoningEffort); effort != "" {
			return effort
		}
		if effort := rawReasoningEffort(req.Reasoning, "effort"); effort != "" {
			return effort
		}
		if effort := rawReasoningEffort(req.ExtraBody, "google.thinking_config.thinking_level", "google.thinkingConfig.thinkingLevel"); effort != "" {
			return effort
		}
	case *dto.OpenAIResponsesRequest:
		if req.Reasoning != nil {
			if effort := NormalizeReasoningEffort(req.Reasoning.Effort); effort != "" {
				return effort
			}
		}
	case *dto.OpenAIResponsesCompactionRequest:
		if effort := reasoningEffortFromModelName(req.Model); effort != "" {
			return effort
		}
	case *dto.ClaudeRequest:
		if effort := rawReasoningEffort(req.OutputConfig, "effort"); effort != "" {
			return effort
		}
		if req.Thinking != nil {
			switch strings.ToLower(strings.TrimSpace(req.Thinking.Type)) {
			case "disabled":
				return "none"
			case "enabled", "adaptive", "auto":
				return "medium"
			}
		}
	case *dto.GeminiChatRequest:
		if req.GenerationConfig.ThinkingConfig != nil {
			if effort := NormalizeReasoningEffort(req.GenerationConfig.ThinkingConfig.ThinkingLevel); effort != "" {
				return effort
			}
		}
	}

	return reasoningEffortFromModelName(modelName)
}

func NormalizeReasoningEffort(raw string) string {
	value := strings.ToLower(strings.TrimSpace(raw))
	value = strings.TrimPrefix(value, "-")
	switch value {
	case "":
		return ""
	case "0", "none", "disabled", "off", "false":
		return "none"
	case "1", "minimal", "min":
		return "minimal"
	case "2", "low":
		return "low"
	case "3", "medium", "auto":
		return "medium"
	case "4", "high", "max":
		return "high"
	case "5", "xhigh":
		return "xhigh"
	default:
		return value
	}
}

func ReasoningEffortBillingRatio(effort string) float64 {
	switch NormalizeReasoningEffort(effort) {
	case "high":
		return 1.5
	case "xhigh":
		return 2
	default:
		return 1
	}
}

func ApplyReasoningEffortBillingRatio(info *RelayInfo, priceData *types.PriceData) {
	if info == nil || priceData == nil {
		return
	}
	ratio := RequestReasoningEffortBillingRatio(info, priceData)
	if ratio == 1 {
		return
	}
	priceData.AddOtherRatio(ReasoningEffortRatioKey, ratio)
	priceData.QuotaToPreConsume = ApplyReasoningEffortRatioToQuota(priceData.QuotaToPreConsume, ratio)
	if priceData.Quota != 0 {
		priceData.Quota = ApplyReasoningEffortRatioToQuota(priceData.Quota, ratio)
	}
}

// RequestReasoningEffortBillingRatio preserves the fixed per-call contract for
// the Gemini 3.1 pool, including its upstream and public model aliases.
func RequestReasoningEffortBillingRatio(info *RelayInfo, priceData *types.PriceData) float64 {
	if info == nil {
		return 1
	}
	// GLM reasoning tokens are included in output usage; do not apply GPT's effort surcharge.
	if info.OriginModelName == "glm-5.3" || info.OriginModelName == "glm-5.3-flash" {
		return 1
	}
	if priceData != nil && priceData.UsePrice {
		switch info.OriginModelName {
		case "gemini-3.1-pro", "gemini-3.1-pro-preview", "gemini-pro-agent", "gemini-3.1-pro-low":
			return 1
		}
	}
	return ReasoningEffortBillingRatio(info.ReasoningEffort)
}

func ApplyReasoningEffortRatioToQuota(quota int, ratio float64) int {
	if quota == 0 || ratio == 1 {
		return quota
	}
	return appcommon.QuotaFromFloat(float64(quota) * ratio)
}

func reasoningEffortFromModelName(modelName string) string {
	_, effort, ok := reasoning.TrimEffortSuffix(modelName)
	if !ok {
		return ""
	}
	return NormalizeReasoningEffort(effort)
}

func rawReasoningEffort(raw []byte, paths ...string) string {
	if len(raw) == 0 {
		return ""
	}
	for _, path := range paths {
		result := gjson.GetBytes(raw, path)
		if !result.Exists() {
			continue
		}
		if result.Type == gjson.String {
			return NormalizeReasoningEffort(result.String())
		}
		return NormalizeReasoningEffort(result.Raw)
	}
	return ""
}
