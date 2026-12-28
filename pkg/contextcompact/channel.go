package contextcompact

import "strings"

// UsesOrdinaryCompactionChannel selects the configured channel and billing
// identity. Claude native compaction uses Messages on its existing model;
// it does not advertise GPT's separate -openai-compact capability. This does
// not select the generic summary writer: Claude's native lane remains separate.
func UsesOrdinaryCompactionChannel(model string) bool {
	name := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(model)), "-openai-compact")
	return SupportsModel(model) || strings.HasPrefix(name, "claude-") && len(name) > len("claude-")
}
