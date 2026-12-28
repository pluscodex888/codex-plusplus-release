package config

import "strings"

// ClaudeProviderType interprets only operator-declared types. A URL, model
// prefix, token kind or vendor-looking display name never supplies this value.
func ClaudeProviderType(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "official":
		return "official"
	case "kiro":
		return "kiro"
	default:
		return "unknown"
	}
}
