package relay

import (
	"os"
	"strings"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
)

// GPT's provider-owned compaction is the default business path. Universal
// summaries remain readable fallback material; their generation must not gate
// the native request. The explicit false value is a rollback switch only.
func gptNativePrimaryEnabled() bool {
	return operation_setting.IsGPTNativeDualEnabled() && !strings.EqualFold(strings.TrimSpace(os.Getenv("CONTEXT_SUMMARY_GPT_NATIVE_PRIMARY_ENABLED")), "false")
}

func gptNativeModel(name string) bool {
	name = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(name)), ratio_setting.CompactModelSuffix)
	return strings.HasPrefix(name, "gpt-") || strings.HasPrefix(name, "chatgpt-") || name == "o1" || strings.HasPrefix(name, "o1-") || name == "o3" || strings.HasPrefix(name, "o3-") || name == "o4" || strings.HasPrefix(name, "o4-")
}

func gptNativePrimaryRoute(info *relaycommon.RelayInfo, request *dto.OpenAIResponsesRequest) bool {
	if !gptNativePrimaryEnabled() || info == nil || info.ChannelMeta == nil || request == nil || !gptNativeModel(request.Model) {
		return false
	}
	return info.ApiType == constant.APITypeCodex && info.ChannelType == constant.ChannelTypeCodex ||
		info.ApiType == constant.APITypeOpenAI && (info.ChannelType == constant.ChannelTypeOpenAI || info.ChannelType == constant.ChannelTypeAzure)
}

// gptNativePrimaryIntent is deliberately weaker than gptNativePrimaryRoute.
// Channel metadata may be incomplete while a request is being mapped through
// a compatible Responses gateway. In that window the client's GPT checkpoint
// must not be intercepted by the readable-summary validator. The actual
// provider route still decides whether an upstream native compact endpoint is
// used; this predicate only prevents a server-side mirror from becoming a
// prerequisite for the client-owned history.
func gptNativePrimaryIntent(info *relaycommon.RelayInfo, request *dto.OpenAIResponsesRequest) bool {
	if !gptNativePrimaryEnabled() || info == nil || request == nil {
		return false
	}
	candidates := []string{request.Model, info.OriginModelName}
	if info.ChannelMeta != nil {
		candidates = append(candidates, info.UpstreamModelName)
		if actual := strings.TrimSpace(info.UpstreamModelName); actual != "" && !gptNativeModel(actual) {
			// A logical alias may be named gpt-* while the selected channel is
			// actually mapped to a foreign provider model. Do not bypass that
			// provider's ordinary readable-history path.
			return false
		}
		// A known non-OpenAI API cannot consume GPT's provider-owned checkpoint,
		// even when a model alias is named gpt-*.
		switch info.ApiType {
		case constant.APITypeOpenAI, constant.APITypeCodex:
		default:
			return false
		}
	}
	for _, name := range candidates {
		if gptNativeModel(name) {
			return true
		}
	}
	return false
}
