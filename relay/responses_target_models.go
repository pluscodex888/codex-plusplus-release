package relay

import (
	"strings"

	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/tidwall/gjson"
)

// responseTargetModels returns the provider family candidates for one
// provider-facing egress. The selected channel's native family is authoritative
// when available, followed by its mapped upstream model. The canonical body
// model is then used as a mapping fallback for stages that have not populated
// ChannelMeta yet (or use a custom alias), and the public origin is last.
//
// Keeping this order in one helper is important: history recovery and metadata
// projection must make the same target decision before an adaptor can erase
// Responses item identity.
func responseTargetModels(info *relaycommon.RelayInfo, body []byte) []string {
	models := make([]string, 0, 6)
	appendModel := func(value string) {
		value = strings.TrimSpace(value)
		if value == "" {
			return
		}
		for _, existing := range models {
			if strings.EqualFold(existing, value) {
				return
			}
		}
		models = append(models, value)
	}
	if info != nil && info.ChannelMeta != nil {
		switch info.ApiType {
		case constant.APITypeZhipuV4:
			appendModel("glm-native")
		case constant.APITypeDeepSeek:
			appendModel("deepseek-native")
		case constant.APITypeGemini:
			appendModel("gemini-native")
		case constant.APITypeXai:
			appendModel("grok-native")
		case constant.APITypeAnthropic:
			appendModel("claude-native")
		}
		appendModel(info.UpstreamModelName)
	}
	if len(body) > 0 {
		appendModel(gjson.GetBytes(body, "model").String())
	}
	if info != nil {
		appendModel(info.OriginModelName)
	}
	return models
}
