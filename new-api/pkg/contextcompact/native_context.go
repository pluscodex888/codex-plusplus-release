package contextcompact

import (
	"strings"

	"github.com/QuantumNous/new-api/common"
)

// Native paginated clients regenerate these current-context records after
// every checkpoint. Keeping each copy makes the opaque envelope grow until
// the client truncates even one-character tool results. Retain the latest
// complete identical record, with its original bytes and provenance. Different
// instructions, unknown/scoped metadata, users, media and tools are untouched.
// ReplayPrefix still authenticates the full original replay, including IDs of
// coalesced copies. The caller's input and failed-compaction history are intact.
func coalesceNativeContext(items []Object) []Object {
	seen := make(map[string]bool)
	keep := make([]bool, len(items))
	for i := len(items) - 1; i >= 0; i-- {
		key := nativeContextKey(items[i])
		keep[i] = key == "" || !seen[key]
		if key != "" {
			seen[key] = true
		}
	}
	result := make([]Object, 0, len(items))
	for i, item := range items {
		if keep[i] {
			result = append(result, item)
		}
	}
	return result
}

func nativeContextKey(item Object) string {
	if item["type"] != "message" || item["role"] != "developer" {
		return ""
	}
	id, ok := item["id"].(string)
	if !ok || !strings.HasPrefix(id, "msg_") {
		return ""
	}
	for key := range item {
		switch key {
		case "type", "role", "id", "content", "internal_chat_message_metadata_passthrough":
		default:
			return ""
		}
	}
	meta, ok := item["internal_chat_message_metadata_passthrough"].(map[string]any)
	if !ok {
		return ""
	}
	for key := range meta {
		switch key {
		case "turn_id", "create_time", "content_item_kinds":
		default:
			return ""
		}
	}
	kinds, ok := meta["content_item_kinds"].([]any)
	if !ok || len(kinds) == 0 {
		return ""
	}
	for _, kind := range kinds {
		switch kind {
		case "generic.developer_instructions", "host_skills.instructions", "permissions.instructions", "collaboration_mode.instructions", "multi_agent.usage_hint", "multi_agent.mode_instructions":
		default:
			return ""
		}
	}
	parts, ok := item["content"].([]any)
	if !ok || len(parts) == 0 {
		return ""
	}
	for _, value := range parts {
		part, ok := value.(map[string]any)
		if !ok || len(part) != 2 || part["type"] != "input_text" {
			return ""
		}
		if _, ok = part["text"].(string); !ok {
			return ""
		}
	}
	raw, err := common.Marshal(Object{"content": parts, "kinds": kinds})
	if err != nil {
		return ""
	}
	return string(raw)
}
