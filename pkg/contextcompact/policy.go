package contextcompact

import (
	"strings"

	"github.com/QuantumNous/new-api/common"
)

// HistoryDrop carries only the rejected item and its original input position.
// Hosts own logging and must apply the common diagnostic credential redaction
// before serializing Value; this value is not intended for a client response.
type HistoryDrop struct {
	Index  int    `json:"index"`
	Type   string `json:"type,omitempty"`
	ID     string `json:"id,omitempty"`
	Field  string `json:"field,omitempty"`
	Reason string `json:"reason"`
	Value  any    `json:"-"`
}

func recoverPlanInput(input []any) ([]Object, []HistoryDrop, error) {
	items := make([]Object, len(input))
	reasons := make([]string, len(input))
	groups := map[string][]int{}
	for i, value := range input {
		raw, err := common.Marshal(value)
		if err != nil {
			reasons[i] = "history_item_not_json"
			continue
		}
		if common.GetJsonType(raw) != "object" {
			reasons[i] = "history_item_not_object"
			continue
		}
		// Decode the item separately so one bad historical record cannot reject
		// usable current instructions. The host still validates request controls.
		if err = common.DecodeJsonStrict(raw, &items[i]); err != nil {
			reasons[i] = "history_item_duplicate_keys"
			continue
		}
		item := items[i]
		kind, ok := item["type"].(string)
		if _, exists := item["type"]; exists && !ok {
			reasons[i] = "history_type_invalid"
			continue
		}
		if kind == "compaction" || kind == "compaction_trigger" {
			reasons[i] = "history_compaction_state_unexpanded"
			continue
		}
		call, result := toolItemKind(kind)
		if call || result {
			id, _ := item["call_id"].(string)
			if strings.TrimSpace(id) == "" {
				reasons[i] = "history_tool_call_id_missing"
				continue
			}
			groups[id] = append(groups[id], i)
			if status, exists := item["status"]; exists && status != nil {
				text, valid := status.(string)
				if !valid {
					reasons[i] = "history_tool_status_invalid"
					continue
				}
				// A valid pending call is live work, never summarizer input. An
				// unfinished result is not evidence that a tool completed.
				if result && text != "" && text != "completed" || call && text != "" && text != "completed" && text != "in_progress" && text != "incomplete" {
					reasons[i] = "history_tool_unfinished"
					continue
				}
			}
			if result {
				if _, exists := item["output"]; !exists {
					reasons[i] = "history_tool_result_invalid"
				}
				continue
			}
			if kind == "function_call" || kind == "custom_tool_call" {
				name, _ := item["name"].(string)
				if strings.TrimSpace(name) == "" {
					reasons[i] = "history_tool_name_missing"
					continue
				}
				if namespace, exists := item["namespace"]; exists {
					if _, ok := namespace.(string); !ok {
						reasons[i] = "history_tool_namespace_invalid"
						continue
					}
				}
			}
			if kind == "function_call" {
				arguments, ok := item["arguments"].(string)
				if !ok || common.ValidateJSONNoDuplicateObjectKeys([]byte(arguments)) != nil {
					reasons[i] = "history_function_arguments_invalid"
				}
			} else if kind == "custom_tool_call" {
				if _, ok := item["input"].(string); !ok {
					reasons[i] = "history_custom_input_invalid"
				}
			}
			continue
		}
		if kind == "" || kind == "message" {
			role, _ := item["role"].(string)
			if role != "user" && role != "system" && role != "developer" && role != "assistant" {
				reasons[i] = "history_message_role_invalid"
			} else {
				switch item["content"].(type) {
				case string, []any:
				default:
					reasons[i] = "history_message_content_invalid"
				}
			}
		}
	}
	for _, indexes := range groups {
		var calls, results []int
		for _, index := range indexes {
			kind, _ := items[index]["type"].(string)
			call, _ := toolItemKind(kind)
			if call {
				calls = append(calls, index)
			} else {
				results = append(results, index)
			}
		}
		groupReason := ""
		switch {
		case len(calls) == 0:
			groupReason = "history_tool_result_orphan"
		case len(calls) > 1:
			groupReason = "history_tool_call_duplicate"
		case reasons[calls[0]] != "":
			groupReason = "history_tool_group_invalid"
		default:
			found := false
			kind, _ := items[calls[0]]["type"].(string)
			for _, index := range results {
				if reasons[index] != "" {
					continue
				}
				resultKind, _ := items[index]["type"].(string)
				switch {
				case index < calls[0]:
					reasons[index] = "history_tool_result_precedes_call"
				case strings.TrimSuffix(resultKind, "_output") != kind:
					reasons[index] = "history_tool_result_type_mismatch"
				case found:
					reasons[index] = "history_tool_result_duplicate"
				default:
					found = true
				}
			}
			if len(results) > 0 && !found {
				groupReason = "history_tool_group_invalid"
			}
		}
		if groupReason != "" {
			for _, index := range indexes {
				if reasons[index] == "" {
					reasons[index] = groupReason
				}
			}
		}
	}
	var output []Object
	var drops []HistoryDrop
	for i, item := range items {
		if reasons[i] == "" {
			output = append(output, item)
			continue
		}
		kind, _ := item["type"].(string)
		id, _ := item["id"].(string)
		if id == "" {
			id, _ = item["call_id"].(string)
		}
		drops = append(drops, HistoryDrop{Index: i, Type: kind, ID: id, Reason: reasons[i], Value: input[i]})
	}
	return output, drops, nil
}
