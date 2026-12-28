package helps

import (
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/config"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// HasGLMReasoningPolicy identifies the models governed by the GLM admin switch.
func HasGLMReasoningPolicy(model string, provider *config.OpenAICompatibility) bool {
	if provider == nil || provider.IsGLMGateway() || !strings.EqualFold(strings.TrimSpace(provider.ProviderType), "glm") {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(model)) {
	case "glm-5.3", "glm-5.3-flash":
		return true
	default:
		return false
	}
}

// ApplyGLMReasoningPolicy defaults to high without disabling mandatory thinking.
// Explicit valid routing effort is preserved unless the admin low-mode is set.
// Other providers and models retain their original reasoning parameters.
func ApplyGLMReasoningPolicy(body []byte, model string, provider *config.OpenAICompatibility) ([]byte, error) {
	if !HasGLMReasoningPolicy(model, provider) {
		return body, nil
	}
	effort := "high"
	if requested := gjson.GetBytes(body, "reasoning_effort").String(); requested == "low" || requested == "high" || requested == "max" {
		effort = requested
	}
	if provider.HighReasoning != nil && !*provider.HighReasoning {
		effort = "low"
	}
	result, err := sjson.SetBytes(body, "thinking.type", "enabled")
	if err != nil {
		return nil, err
	}
	return sjson.SetBytes(result, "reasoning_effort", effort)
}
