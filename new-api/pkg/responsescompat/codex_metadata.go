package responsescompat

import (
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// CodexMetadataRemoval records field paths, never private metadata values.
type CodexMetadataRemoval struct {
	Index int    `json:"index"`
	Type  string `json:"type"`
	Field string `json:"field"`
}

// StripCodexHistoryMetadataWithAudit projects Codex history for non-GPT model
// endpoints. Only known transport annotations are removed, on a request copy;
// canonical history and all actual messages/tool payloads remain untouched.
// Models are ordered by authority (mapped target, then caller alias). A known
// OpenAI target keeps its native history, even if the alias names another family.
func StripCodexHistoryMetadataWithAudit(body []byte, models ...string) ([]byte, []CodexMetadataRemoval, error) {
	if responsesHistoryTargetFamily(models) != "other" {
		return body, nil, nil
	}
	input := gjson.GetBytes(body, "input")
	if !input.IsArray() {
		return body, nil, nil
	}
	var removals []CodexMetadataRemoval
	for index, item := range input.Array() {
		kind := item.Get("type").String()
		switch kind {
		case "", "message", "agent_message", "reasoning", "function_call", "custom_tool_call", "function_call_output", "custom_tool_call_output", "web_search_call", "image_generation_call":
		default:
			continue
		}
		for _, field := range []string{"internal_chat_message_metadata_passthrough", "metadata"} {
			value := item.Get(field)
			if !value.Exists() {
				continue
			}
			if value.Type == gjson.Null || value.IsObject() && len(value.Map()) == 0 {
				removals = append(removals, CodexMetadataRemoval{Index: index, Type: kind, Field: field})
				continue
			}
			if !value.IsObject() {
				continue // Invalid/unknown metadata still reaches provider validation.
			}
			keys := []string{"turn_id", "create_time"}
			if field == "internal_chat_message_metadata_passthrough" {
				keys = append(keys, "content_item_kinds")
			}
			start := len(removals)
			for _, key := range keys {
				if value.Get(key).Exists() {
					removals = append(removals, CodexMetadataRemoval{Index: index, Type: kind, Field: field + "." + key})
				}
			}
			if len(removals)-start == len(value.Map()) {
				removals = removals[:start]
				removals = append(removals, CodexMetadataRemoval{Index: index, Type: kind, Field: field})
			}
		}
	}
	if len(removals) == 0 {
		return body, nil, nil
	}
	if err := common.ValidateJSONNoDuplicateObjectKeys(body); err != nil {
		return nil, nil, err
	}
	for _, removal := range removals {
		var err error
		body, err = sjson.DeleteBytes(body, "input."+strconv.Itoa(removal.Index)+"."+removal.Field)
		if err != nil {
			return nil, nil, err
		}
	}
	return body, removals, nil
}
