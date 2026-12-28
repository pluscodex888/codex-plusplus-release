package clientdualwire

import (
	"encoding/json"
	"github.com/QuantumNous/new-api/common"
)

// This family attests the CPA outbound producer boundary. It does not identify
// an Anthropic account behind an independently operated compatible gateway.
const ClaudeMessagesFamily = "claude-messages-v1"

func validEndpointFamily(value string) bool {
	return value == "openai-responses-v1" || value == "codex-responses" || value == "azure-responses-v1" || value == "azure-responses" || value == ClaudeMessagesFamily
}

func validClaudeCompactionConfig(raw []byte) bool {
	var fields map[string]json.RawMessage
	if decode(raw, &fields) != nil || len(fields) < 1 || len(fields) > 2 || string(fields["type"]) != `"summarize"` {
		return false
	}
	for name, value := range fields {
		if name == "type" {
			continue
		}
		var instructions string
		if name != "instructions" || common.Unmarshal(value, &instructions) != nil || len(instructions) > 16384 {
			return false
		}
	}
	return true
}
