package executor

import (
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/thinking"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// Normalize existing DeepSeek Chat aliases before generic level validation.
// The generic validator sees an OpenAI wire format, which does not establish
// that the actual destination supports the client's OpenAI effort vocabulary.
// Native Responses and other provider types never enter this adaptation.
func prepareDeepSeekChatEffort(body []byte, model string, provider *config.OpenAICompatibility) ([]byte, string, error) {
	if provider == nil || !strings.EqualFold(strings.TrimSpace(provider.ProviderType), "deepseek") {
		return body, model, nil
	}
	alias := func(value string) string {
		switch strings.ToLower(strings.TrimSpace(value)) {
		case "minimal":
			return "low"
		case "medium", "xhigh":
			return "high"
		default:
			return value
		}
	}
	for _, path := range []string{"reasoning_effort", "reasoning.effort"} {
		value := gjson.GetBytes(body, path)
		if value.Type != gjson.String || alias(value.Str) == value.Str {
			continue
		}
		var err error
		body, err = sjson.SetBytes(body, path, alias(value.Str))
		if err != nil {
			return nil, model, err
		}
	}
	suffix := thinking.ParseSuffix(model)
	if suffix.HasSuffix && alias(suffix.RawSuffix) != suffix.RawSuffix {
		model = suffix.ModelName + "(" + alias(suffix.RawSuffix) + ")"
	}
	return body, model, nil
}
