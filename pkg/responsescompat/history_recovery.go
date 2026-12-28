package responsescompat

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// digestHistoryDiagnostic is intentionally local to history recovery. The
// generic diagnostic helper may include redacted text for other callers, but
// recovery audits are emitted on request paths and must never log history
// payloads (including ordinary tool results).
func digestHistoryDiagnostic(raw []byte, source string) common.HistoryDiagnostic {
	result := common.HistoryDiagnostic{Source: source, Available: raw != nil, Bytes: len(raw)}
	if raw != nil {
		digest := sha256.Sum256(raw)
		result.SHA256 = hex.EncodeToString(digest[:])
	}
	return result
}

// HistoryDrop identifies unusable historical state with a sanitized diagnostic.
// Field is nonempty when only an unusable field/part, rather than the item, was
// removed. Original indexes remain stable even when earlier items are omitted.
type HistoryDrop struct {
	Index  int                      `json:"index"`
	Type   string                   `json:"type,omitempty"`
	ID     string                   `json:"id,omitempty"`
	CallID string                   `json:"call_id,omitempty"`
	Field  string                   `json:"field,omitempty"`
	Reason string                   `json:"reason"`
	Body   common.HistoryDiagnostic `json:"body"`
}

type recoveryItem struct {
	raw                  json.RawMessage
	value                gjson.Result
	kind, callID, reason string
	call, result         bool
}

var ErrHistoryUnavailable = errors.New("context_compaction_history_unavailable: recover matching portable history before sending opaque state to this destination")

// RecoverHistoryWithAudit repairs only inline Responses history on a copy.
// Current tools, instructions, model and other request controls are untouched.
// Model names are ordered by authority, matching the metadata projection:
// native GPT or unknown providers retain their opaque/provider-specific items.
// Non-GPT adapters receive only portable historical item types and visible
// reasoning. Missing/invalid tool dependencies are removed together; this never
// fabricates a successful tool result or executes a historical call.
//
// Call this after recovering any available history and again after overrides.
// Provider state/compaction controls are deliberately left to their owner; this
// package does not implement, enable or decode a compaction protocol.
func RecoverHistoryWithAudit(body []byte, models ...string) ([]byte, []HistoryDrop, error) {
	if !gjson.ValidBytes(body) || !gjson.ParseBytes(body).IsObject() {
		return nil, nil, errors.New("Responses request must be a JSON object")
	}
	input := gjson.GetBytes(body, "input")
	// Keep strict validation of the request controls, while allowing a single
	// ambiguous historical object to be discarded independently.
	controls, err := sjson.SetRawBytes(body, "input", []byte("[]"))
	if err != nil {
		return nil, nil, err
	}
	if err = common.ValidateJSONNoDuplicateObjectKeys(controls); err != nil {
		return nil, nil, err
	}
	if !input.IsArray() {
		return body, nil, nil
	}
	family := recoveryModelFamily(models)
	sourceFamily := recoverySourceModelFamily(models)
	nativeArgumentStrings := responsesHistoryTargetFamily(models) == "gpt"
	// Delta inputs can legitimately contain only a result: its call lives in
	// provider state, or in local state that the caller has not restored yet.
	// The owner removes expired local references before running this again.
	parent := gjson.GetBytes(body, "previous_response_id")
	conversation := gjson.GetBytes(body, "conversation")
	hasParent := strings.TrimSpace(historyString(parent)) != "" || strings.TrimSpace(historyString(conversation)) != "" || strings.TrimSpace(historyString(conversation.Get("id"))) != ""
	var original []json.RawMessage
	if err = common.Unmarshal([]byte(input.Raw), &original); err != nil {
		return nil, nil, err
	}
	items := make([]recoveryItem, len(original))
	groups := map[string][]int{}
	var changes []HistoryDrop
	for index, raw := range original {
		item := recoveryItem{raw: raw, value: gjson.ParseBytes(raw)}
		item.kind = item.value.Get("type").String()
		item.callID = historyString(item.value.Get("call_id"))
		item.call = item.kind == "function_call" || item.kind == "custom_tool_call"
		item.result = item.kind == "function_call_output" || item.kind == "custom_tool_call_output"
		if item.call || item.result {
			if item.callID != "" {
				groups[item.callID] = append(groups[item.callID], index)
			}
		}
		switch {
		case !item.value.IsObject():
			item.reason = "history_item_not_object"
		case common.ValidateJSONNoDuplicateObjectKeys(raw) != nil:
			item.reason = "history_item_duplicate_keys"
		case item.value.Get("type").Exists() && item.value.Get("type").Type != gjson.String:
			item.reason = "history_type_invalid"
		case item.call || item.result:
			item.reason = invalidHistoricalTool(item, nativeArgumentStrings)
		case item.kind == "agent_message":
			// Codex peer messages need not have a role. Their dedicated adapter
			// preserves author/recipient and the original task content.
			if content := item.value.Get("content"); !content.IsArray() || len(content.Array()) == 0 {
				item.reason = "history_agent_message_content_invalid"
			} else if family != "" {
				var partial []HistoryDrop
				item.raw, item.reason, partial, err = recoverCollaborationHistory(item, index)
				if err != nil {
					return nil, nil, err
				}
				changes = append(changes, partial...)
			}
		case item.kind == "" || item.kind == "message":
			role := historyString(item.value.Get("role"))
			if role != "user" && role != "system" && role != "developer" && role != "assistant" {
				item.reason = "history_message_role_invalid"
			} else if content := item.value.Get("content"); content.Type != gjson.String && !content.IsArray() {
				item.reason = "history_message_content_invalid"
			}
		case item.kind == "reasoning" && family != "":
			var partial []HistoryDrop
			item.raw, item.reason, partial, err = recoverVisibleReasoning(item, index, family, sourceFamily)
			if err != nil {
				return nil, append(changes, historyDrop(item, index, "", "history_reasoning_unrecoverable")), err
			}
			changes = append(changes, partial...)
		case item.kind == "compaction" && family != "" && family != "grok" && hasOpaqueHistoryField(item.value):
			var readable bool
			item.raw, readable, err = portableCompactionMessage(item)
			if err != nil {
				return nil, nil, err
			}
			if readable {
				changes = append(changes, historyDrop(item, index, "", "history_compaction_readable_text_preserved"))
			} else {
				item.reason = "history_compaction_unavailable"
			}
		case item.kind == "compaction" && family == "grok" && (sourceFamily != "" && sourceFamily != "grok" || hasKnownForeignOpaque(item.value)):
			if hasOpaqueHistoryField(item.value) {
				item.raw, _, err = portableCompactionMessage(item)
				if err != nil {
					return nil, nil, err
				}
				changes = append(changes, historyDrop(item, index, "", "history_compaction_unavailable_marked"))
			}
		case family != "":
			switch item.kind {
			case "web_search_call", "additional_tools", "compaction", "compaction_trigger":
				// Search receipts and request controls have separate owners.
			default:
				item.reason = "history_type_unsupported_by_target"
			}
		}
		if family != "" && item.reason == "" {
			// These are client annotations, never actual message/tool payloads.
			// Unsupported nested keys must not make otherwise useful history
			// reject the whole request at a strict provider adapter.
			for _, field := range []string{"metadata", "internal_chat_message_metadata_passthrough"} {
				if !gjson.GetBytes(item.raw, historyJSONPath(field)).Exists() {
					continue
				}
				item.raw, err = sjson.DeleteBytes(item.raw, field)
				if err != nil {
					return nil, nil, err
				}
				changes = append(changes, historyDrop(item, index, field, "history_metadata_unsupported"))
			}
			if item.kind == "message" || item.kind == "" || item.kind == "agent_message" || item.kind == "reasoning" {
				status := gjson.GetBytes(item.raw, "status")
				if status.Exists() && status.Type != gjson.Null && historyString(status) != "completed" {
					item.raw, err = sjson.DeleteBytes(item.raw, "status")
					if err != nil {
						return nil, nil, err
					}
					changes = append(changes, historyDrop(item, index, "status", "history_unfinished_text_status_removed"))
				}
			}
			if family == "glm" {
				if item.result {
					output := item.value.Get("output")
					if output.IsObject() || output.Type == gjson.Number || output.Type == gjson.True || output.Type == gjson.False {
						// Chat's tool content is text. Use the original JSON bytes,
						// without decoding numbers or losing structured result data.
						item.raw, err = sjson.SetBytes(item.raw, "output", output.Raw)
						if err != nil {
							return nil, nil, err
						}
						changes = append(changes, historyDrop(item, index, "output", "history_tool_output_json_serialized"))
					}
				}
				allowed := glmHistoricalFields(gjson.GetBytes(item.raw, "type").String())
				if allowed != "" {
					// Iterate original fields deterministically. Retained
					// content/arguments/output stay opaque to the recovery logic.
					var unsupported []string
					gjson.ParseBytes(item.raw).ForEach(func(key, value gjson.Result) bool {
						if strings.Contains(key.String(), "|") || !strings.Contains(allowed, "|"+key.String()+"|") {
							unsupported = append(unsupported, key.String())
						}
						return true
					})
					for _, field := range unsupported {
						item.raw, err = sjson.DeleteBytes(item.raw, historyJSONPath(field))
						if err != nil {
							return nil, nil, err
						}
						changes = append(changes, historyDrop(item, index, field, "history_field_unsupported_by_target"))
					}
				}
			}
		}
		items[index] = item
	}
	// Establish unambiguous complete pairs before emitting any of them. Invalid
	// calls cannot leave valid-looking orphan results at the provider boundary.
	for _, indexes := range groups {
		var calls, results []int
		for _, index := range indexes {
			if items[index].call {
				calls = append(calls, index)
			} else {
				results = append(results, index)
			}
		}
		reason := ""
		switch {
		case len(calls) == 0 && !hasParent:
			reason = "history_tool_result_orphan"
		case len(calls) == 0:
			// Preserve the first well-formed delta result. A malformed sibling
			// must not discard a usable continuation of the same remote call.
			seen := false
			for _, index := range results {
				if items[index].reason != "" {
					continue
				}
				if seen {
					items[index].reason = "history_tool_result_duplicate"
				}
				seen = true
			}
			continue
		case len(calls) > 1:
			reason = "history_tool_call_duplicate"
		case len(results) == 0:
			reason = "history_tool_call_unclosed"
		case items[calls[0]].reason != "":
			reason = "history_tool_group_invalid"
		default:
			found := false
			for _, index := range results {
				if items[index].reason != "" {
					continue
				}
				switch {
				case index < calls[0]:
					items[index].reason = "history_tool_result_precedes_call"
				case strings.TrimSuffix(items[index].kind, "_output") != items[calls[0]].kind:
					items[index].reason = "history_tool_result_type_mismatch"
				case found:
					items[index].reason = "history_tool_result_duplicate"
				default:
					found = true
				}
			}
			if !found {
				reason = "history_tool_group_invalid"
			}
		}
		if reason != "" {
			for _, index := range indexes {
				if items[index].reason == "" {
					items[index].reason = reason
				}
			}
		}
	}
	if family == "glm" {
		// Chat cannot start a new call or attach reasoning in the middle of a
		// partially delivered parallel batch. Keep the already complete groups.
		pending := map[string]bool{}
		outputsStarted := false
		for index := range items {
			item := &items[index]
			if item.reason != "" {
				continue
			}
			if item.call {
				if outputsStarted && len(pending) > 0 {
					for _, grouped := range groups[item.callID] {
						items[grouped].reason = "history_tool_group_interleaved"
					}
					continue
				}
				pending[item.callID] = true
			} else if item.result {
				delete(pending, item.callID)
				outputsStarted = len(pending) > 0
			} else if gjson.GetBytes(item.raw, "type").String() == "reasoning" && outputsStarted {
				item.reason = "history_reasoning_in_partial_tool_batch"
			}
		}
	}
	retained := make([][]byte, 0, len(items))
	for index, item := range items {
		if item.reason != "" {
			changes = append(changes, historyDrop(item, index, "", item.reason))
			continue
		}
		retained = append(retained, item.raw)
	}
	if len(changes) == 0 {
		return body, nil, nil
	}
	inputBytes := append([]byte{'['}, bytes.Join(retained, []byte{','})...)
	inputBytes = append(inputBytes, ']')
	recovered, err := sjson.SetRawBytes(body, "input", inputBytes)
	if err != nil {
		return nil, nil, err
	}
	return recovered, changes, nil
}

// Drop only unavailable encrypted content parts from the destination copy.
// Readable peer reports and media remain exact; the strict projector still owns
// their protocol validation. Native/unknown destinations never enter this path.
func recoverCollaborationHistory(item recoveryItem, index int) ([]byte, string, []HistoryDrop, error) {
	var parts []json.RawMessage
	if err := common.Unmarshal([]byte(item.value.Get("content").Raw), &parts); err != nil {
		return nil, "", nil, err
	}
	retained := make([][]byte, 0, len(parts))
	var drops []HistoryDrop
	for partIndex, part := range parts {
		value := gjson.ParseBytes(part)
		if value.Get("type").String() == "encrypted_content" {
			var fields map[string]json.RawMessage
			text := value.Get("encrypted_content")
			// Preserve the existing compatibility mapping for an already readable
			// task in this slot. This is not decryption of an opaque checkpoint.
			readable := text.Type == gjson.String && collaborationPlainTask(text.String()) && common.Unmarshal(part, &fields) == nil && len(fields) == 2
			if !readable {
				drops = append(drops, HistoryDrop{Index: index, Type: item.kind,
					Field: fmt.Sprintf("content[%d]", partIndex), Reason: "history_agent_message_encrypted_part_unavailable",
					Body: digestHistoryDiagnostic(part, "history-recovery")})
				continue
			}
		}
		retained = append(retained, part)
	}
	if len(drops) == 0 {
		return item.raw, "", nil, nil
	}
	if len(retained) == 0 {
		return item.raw, "history_agent_message_unavailable", nil, nil
	}
	content := append([]byte{'['}, bytes.Join(retained, []byte{','})...)
	content = append(content, ']')
	raw, err := sjson.SetRawBytes(item.raw, "content", content)
	return raw, "", drops, err
}

func recoveryModelFamily(models []string) string {
	for _, model := range models {
		name := strings.ToLower(strings.TrimSpace(model))
		if strings.HasPrefix(name, "gpt-") || strings.HasPrefix(name, "chatgpt-") || name == "o1" || strings.HasPrefix(name, "o1-") || name == "o3" || strings.HasPrefix(name, "o3-") || name == "o4" || strings.HasPrefix(name, "o4-") {
			return ""
		}
		for _, family := range []string{"glm", "deepseek", "grok", "gemini", "claude"} {
			if strings.HasPrefix(name, family+"-") || family == "deepseek" && strings.HasPrefix(name, family) {
				return family
			}
		}
	}
	return ""
}

// recoverySourceModelFamily is intentionally derived from the last model
// candidate. responseTargetModels appends the public origin after the selected
// destination, so this tells history recovery whether a provider-owned opaque
// token came from that same provider or crossed a channel boundary.
func recoverySourceModelFamily(models []string) string {
	for index := len(models) - 1; index >= 0; index-- {
		name := strings.ToLower(strings.TrimSpace(models[index]))
		if name == "" {
			continue
		}
		if strings.HasPrefix(name, "gpt-") || strings.HasPrefix(name, "chatgpt-") || name == "o1" || strings.HasPrefix(name, "o1-") || name == "o3" || strings.HasPrefix(name, "o3-") || name == "o4" || strings.HasPrefix(name, "o4-") {
			return "gpt"
		}
		for _, family := range []string{"glm", "deepseek", "grok", "gemini", "claude"} {
			if strings.HasPrefix(name, family+"-") || family == "deepseek" && strings.HasPrefix(name, family) {
				return family
			}
		}
		// An alias is not proof of provider ownership. Keep looking for a
		// canonical origin/body model before falling back to native validation.
		continue
	}
	return ""
}

func historyString(value gjson.Result) string {
	if value.Type != gjson.String {
		return ""
	}
	return value.String()
}

func hasOpaqueHistoryField(item gjson.Result) bool {
	for _, field := range []string{"encrypted_content", "encrypted_reasoning"} {
		value := item.Get(field)
		if value.Exists() && value.Type != gjson.Null && (value.Type != gjson.String || strings.TrimSpace(value.String()) != "") {
			return true
		}
	}
	return false
}

func hasKnownForeignOpaque(item gjson.Result) bool {
	for _, field := range []string{"encrypted_content", "encrypted_reasoning"} {
		value := item.Get(field)
		if value.Type == gjson.String && strings.HasPrefix(strings.TrimSpace(value.String()), "gAAAA") {
			return true
		}
	}
	return false
}

func portableCompactionMessage(item recoveryItem) (json.RawMessage, bool, error) {
	var text []string
	for _, field := range []string{"summary", "content"} {
		parts := item.value.Get(field)
		if parts.Type == gjson.String && strings.TrimSpace(parts.String()) != "" {
			text = append(text, parts.String())
			continue
		}
		if !parts.IsArray() {
			continue
		}
		for _, part := range parts.Array() {
			typ := historyString(part.Get("type"))
			value := part.Get("text")
			if value.Type != gjson.String || strings.TrimSpace(value.String()) == "" {
				continue
			}
			if typ == "summary_text" || typ == "reasoning_text" || typ == "text" {
				text = append(text, value.String())
			}
		}
	}
	content := "[compaction unavailable]"
	if len(text) > 0 {
		content = "Previous compaction summary:\n" + strings.Join(text, "\n")
	}
	raw, err := common.Marshal(map[string]any{"type": "message", "role": "assistant", "content": content})
	return raw, len(text) > 0, err
}

func historyDrop(item recoveryItem, index int, field, reason string) HistoryDrop {
	var diagnostic common.HistoryDiagnostic
	if field != "" {
		diagnostic = digestHistoryDiagnostic([]byte(item.value.Get(historyJSONPath(field)).Raw), "input_field")
	} else {
		diagnostic = digestHistoryDiagnostic([]byte(item.value.Raw), "input_item")
	}
	if len(field) > 160 {
		field = field[:160]
	}
	return HistoryDrop{Index: index, Type: item.kind, ID: historyString(item.value.Get("id")), CallID: item.callID, Field: field, Reason: reason, Body: diagnostic}
}

func glmHistoricalFields(kind string) string {
	switch kind {
	case "", "message", "agent_message":
		return "|type|id|status|role|content|author|recipient|phase|"
	case "reasoning":
		return "|type|id|status|content|summary|"
	case "function_call":
		return "|type|id|status|call_id|name|arguments|namespace|"
	case "custom_tool_call":
		return "|type|id|status|call_id|name|input|namespace|"
	case "function_call_output", "custom_tool_call_output":
		return "|type|id|status|call_id|output|"
	}
	return ""
}

func historyJSONPath(field string) string {
	return strings.NewReplacer("\\", "\\\\", ".", "\\.", ":", "\\:").Replace(field)
}

func invalidHistoricalTool(item recoveryItem, nativeArgumentStrings bool) string {
	if strings.TrimSpace(item.callID) == "" {
		return "history_tool_call_id_missing"
	}
	status := item.value.Get("status")
	if status.Exists() && status.Type != gjson.Null && status.Type != gjson.String {
		return "history_tool_status_invalid"
	}
	if status := historyString(status); status != "" && status != "completed" {
		return "history_tool_unfinished"
	}
	if item.result {
		output := item.value.Get("output")
		// Some supported adapters serialize structured outputs as JSON text.
		// Preserve the actual result; only absence is universally unusable.
		if !output.Exists() {
			return "history_tool_result_invalid"
		}
		return ""
	}
	if strings.TrimSpace(historyString(item.value.Get("name"))) == "" {
		return "history_tool_name_missing"
	}
	if namespace := item.value.Get("namespace"); namespace.Exists() && namespace.Type != gjson.String {
		return "history_tool_namespace_invalid"
	}
	if item.kind == "custom_tool_call" {
		if item.value.Get("input").Type != gjson.String {
			return "history_custom_input_invalid"
		}
	} else {
		arguments := item.value.Get("arguments")
		// Native Responses history stores arguments as an opaque string. The
		// original executable and provider accept prior raw-script calls too;
		// parsing that string as JSON here drops completed call/result pairs.
		// Keep its exact type and bytes. Non-native adapters still require JSON.
		if arguments.Type != gjson.String || !nativeArgumentStrings && common.ValidateJSONNoDuplicateObjectKeys([]byte(arguments.String())) != nil {
			return "history_function_arguments_invalid"
		}
	}
	return ""
}

func recoverVisibleReasoning(item recoveryItem, index int, family, sourceFamily string) (json.RawMessage, string, []HistoryDrop, error) {
	var changes []HistoryDrop
	raw := append(json.RawMessage(nil), item.raw...)
	visible := false
	summaryText := []string{}
	for _, field := range []string{"content", "summary"} {
		value := item.value.Get(field)
		if !value.Exists() || value.Type == gjson.Null {
			continue
		}
		var kept [][]byte
		changedPartType := false
		if value.IsArray() {
			for _, part := range value.Array() {
				typ := historyString(part.Get("type"))
				text := part.Get("text")
				validType := field == "content" && (typ == "reasoning_text" || typ == "text") || field == "summary" && (typ == "summary_text" || typ == "text")
				if part.IsObject() && validType && text.Type == gjson.String && strings.TrimSpace(text.String()) != "" {
					partRaw := []byte(part.Raw)
					if field == "content" && typ == "text" && family == "glm" {
						var err error
						partRaw, err = sjson.SetBytes(partRaw, "type", "reasoning_text")
						if err != nil {
							return nil, "", nil, err
						}
						changedPartType = true
					}
					if family == "glm" {
						var unsupported []string
						part.ForEach(func(key, value gjson.Result) bool {
							if key.String() != "type" && key.String() != "text" {
								unsupported = append(unsupported, key.String())
							}
							return true
						})
						for _, name := range unsupported {
							var err error
							partRaw, err = sjson.DeleteBytes(partRaw, historyJSONPath(name))
							if err != nil {
								return nil, "", nil, err
							}
							changedPartType = true
							drop := historyDrop(item, index, field+"."+name, "history_reasoning_field_unsupported")
							drop.Body = digestHistoryDiagnostic([]byte(part.Get(historyJSONPath(name)).Raw), "input_field")
							changes = append(changes, drop)
						}
					}
					kept = append(kept, partRaw)
					if field == "content" {
						visible = true
					} else {
						summaryText = append(summaryText, text.String())
					}
				}
			}
		}
		if !value.IsArray() || len(kept) != len(value.Array()) || changedPartType {
			parts := append([]byte{'['}, bytes.Join(kept, []byte{','})...)
			parts = append(parts, ']')
			var err error
			raw, err = sjson.SetRawBytes(raw, field, parts)
			if err != nil {
				return nil, "", nil, err
			}
			reason := "history_reasoning_parts_invalid"
			if value.IsArray() && len(kept) == len(value.Array()) {
				reason = "history_reasoning_text_type_normalized"
			}
			changes = append(changes, historyDrop(item, index, field, reason))
		}
	}
	if !visible && len(summaryText) == 0 {
		for _, field := range []string{"encrypted_content", "encrypted_reasoning"} {
			value := item.value.Get(field)
			if value.Exists() && value.Type != gjson.Null && value.Raw != `""` {
				// Native Grok state is validated by its actual executor. This
				// layer cannot infer its owner or decrypt it. Other non-native
				// destinations need a source-bound replacement before sending.
				if family == "grok" && (sourceFamily == "" || sourceFamily == "grok") && !hasKnownForeignOpaque(item.value) {
					return item.raw, "", nil, nil
				}
				// Cross-channel Grok requests, GLM and DeepSeek use the portable
				// message-shaped history path. The marker is explicit: it carries
				// no provider token and cannot be mistaken for authenticated state.
				// Make an unavailable provider-owned checkpoint explicit at that
				// boundary, preserving its position and audit trail. This is not a
				// decryption claim and never silently drops the historical item.
				if family == "glm" || family == "deepseek" || family == "grok" {
					message, marshalErr := common.Marshal(map[string]any{
						"type": "message", "role": "assistant", "content": "[reasoning unavailable]",
					})
					return message, "", []HistoryDrop{historyDrop(item, index, "", "history_reasoning_unavailable_marked")}, marshalErr
				}
				// Missing historical source cannot stop a valid current turn.
				// Omit only this unreadable item and retain its digest audit;
				// complete calls/receipts and current instructions stay independent.
				return item.raw, "history_reasoning_unavailable", nil, nil
			}
		}
		return item.raw, "history_reasoning_unavailable", nil, nil
	}
	if !visible && family == "glm" {
		// GLM's Chat compatibility path cannot use summary-only reasoning; keep
		// its exact visible text as an explicitly labelled historical message.
		message, err := common.Marshal(map[string]any{"type": "message", "role": "assistant", "content": "Previous reasoning summary:\n" + strings.Join(summaryText, "\n")})
		changes = append(changes, historyDrop(item, index, "", "history_reasoning_summary_preserved_as_text"))
		return message, "", changes, err
	}
	for _, field := range []string{"encrypted_content", "encrypted_reasoning"} {
		if item.value.Get(field).Exists() {
			var err error
			raw, err = sjson.DeleteBytes(raw, field)
			if err != nil {
				return nil, "", nil, err
			}
			changes = append(changes, historyDrop(item, index, field, "history_reasoning_foreign_opaque_removed"))
		}
	}
	return raw, "", changes, nil
}
