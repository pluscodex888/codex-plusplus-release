package nativehistory

import (
	"strings"

	"github.com/tidwall/gjson"
)

// A recognized native item which remains after authenticated projection is
// not permission for a foreign translator to silently discard provider state.
// Unknown shapes retain their existing protocol contract.
func HasRecognizedNativeHistory(body []byte) bool {
	for _, item := range gjson.GetBytes(body, "input").Array() {
		if RecognizedNativeHistoryGapItem([]byte(item.Raw)) {
			return true
		}
	}
	return false
}

// The decision uses the selected physical target. A generic OpenAI-compatible
// provider or an opaque alias is insufficient proof of native incompatibility.
func NeedsGapProjection(provider, source, destination, model string, body []byte) bool {
	if source != "openai-response" && source != "codex" {
		return false
	}
	p := strings.ToLower(strings.TrimSpace(provider))
	m := strings.ToLower(strings.TrimSpace(model))
	foreign := false
	switch destination {
	case "openai", "claude", "gemini", "antigravity":
		foreign = true
	}
	switch p {
	case "claude", "anthropic", "gemini", "gemini-cli", "xai", "glm", "zhipu", "deepseek", "kimi":
		foreign = true
	}
	if !foreign && (strings.Contains(m, "gpt") || strings.Contains(m, "codex") || strings.Contains(m, "openai") || strings.HasPrefix(m, "o1") || strings.HasPrefix(m, "o3") || strings.HasPrefix(m, "o4")) {
		return false
	}
	for _, prefix := range []string{"glm-", "deepseek-", "gemini-", "claude-", "grok-"} {
		foreign = foreign || strings.HasPrefix(m, prefix)
	}
	if !foreign {
		return false
	}
	// A server-assistant card still uses the selected actual target model; its
	// executor identifier alone must not imply GPT when that target is foreign.
	if p == "codex" || p == "server-assistant" {
		p = "known-foreign-target"
	}
	return NeedsProjection(p, source, destination, body)
}
