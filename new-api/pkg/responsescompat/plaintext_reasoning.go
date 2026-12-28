package responsescompat

import (
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// responsesHistoryTargetFamily uses the first recognized, authoritative model.
// Both history projections must agree when a public alias names another family.
func responsesHistoryTargetFamily(models []string) string {
	for _, model := range models {
		name := strings.ToLower(strings.TrimSpace(model))
		if strings.HasPrefix(name, "gpt-") || strings.HasPrefix(name, "chatgpt-") || name == "o1" || strings.HasPrefix(name, "o1-") || name == "o3" || strings.HasPrefix(name, "o3-") || name == "o4" || strings.HasPrefix(name, "o4-") {
			return "gpt"
		}
		if strings.HasPrefix(name, "glm-") || strings.HasPrefix(name, "deepseek") || strings.HasPrefix(name, "grok-") || strings.HasPrefix(name, "gemini-") || strings.HasPrefix(name, "claude-") {
			return "other"
		}
	}
	return ""
}

// HasProjectablePlaintextReasoningForGPT identifies the existing wire-only
// projection without rewriting the canonical body. History-source comparison
// must precede that representation change. Unknown/native state is excluded.
func HasProjectablePlaintextReasoningForGPT(body []byte, models ...string) bool {
	if responsesHistoryTargetFamily(models) != "gpt" {
		return false
	}
	input := gjson.GetBytes(body, "input")
	if !input.IsArray() {
		return false
	}
	for _, item := range input.Array() {
		replacement, err := plaintextReasoningMessage(item)
		if err == nil && replacement != nil {
			return common.ValidateJSONNoDuplicateObjectKeys(body) == nil
		}
	}
	return false
}

// ProjectPlaintextReasoningForGPT converts only fully understood plaintext
// reasoning into ordinary assistant history. It never creates native state or
// rewrites the canonical source. Unknown or nonempty encrypted state is retained
// intact for the existing native-history compatibility/validation boundary.
func ProjectPlaintextReasoningForGPT(body []byte, models ...string) ([]byte, error) {
	if responsesHistoryTargetFamily(models) != "gpt" {
		return body, nil
	}
	input := gjson.GetBytes(body, "input")
	if !input.IsArray() {
		return body, nil
	}
	validated := false
	for index, item := range input.Array() {
		replacement, err := plaintextReasoningMessage(item)
		if err != nil {
			return nil, err
		}
		if replacement == nil {
			continue
		}
		if !validated {
			if err := common.ValidateJSONNoDuplicateObjectKeys(body); err != nil {
				return nil, err
			}
			validated = true
		}
		body, err = sjson.SetRawBytes(body, "input."+strconv.Itoa(index), replacement)
		if err != nil {
			return nil, err
		}
	}
	return body, nil
}

func plaintextReasoningMessage(item gjson.Result) ([]byte, error) {
	if !item.IsObject() || item.Get("type").String() != "reasoning" {
		return nil, nil
	}
	// Summary-only items are native reasoning history, not foreign plaintext.
	// Leave them to the native-history boundary even when no ciphertext is present.
	if content := item.Get("content"); !content.IsArray() || len(content.Array()) == 0 {
		return nil, nil
	}
	for key, value := range item.Map() {
		switch key {
		case "type", "id", "status":
			if value.Type != gjson.String {
				return nil, nil
			}
		case "encrypted_content", "encrypted_reasoning":
			if value.Type != gjson.Null && (value.Type != gjson.String || value.Str != "") {
				return nil, nil
			}
		case "internal_chat_message_metadata_passthrough":
			if !value.IsObject() || len(value.Map()) != 1 || value.Get("turn_id").Type != gjson.String || value.Get("turn_id").Str == "" {
				return nil, nil
			}
		case "content", "summary":
			if !value.IsArray() {
				return nil, nil
			}
			for _, part := range value.Array() {
				kind := part.Get("type").String()
				if !part.IsObject() || len(part.Map()) != 2 || part.Get("text").Type != gjson.String ||
					(kind != "text" && !(key == "content" && kind == "reasoning_text") && !(key == "summary" && kind == "summary_text")) {
					return nil, nil
				}
			}
		default:
			return nil, nil
		}
	}
	var parts []string
	// Keep both the field order in the source and each array's segment order.
	item.ForEach(func(key, value gjson.Result) bool {
		if key.Str != "content" && key.Str != "summary" {
			return true
		}
		for _, part := range value.Array() {
			// Retain the original JSON string bytes, including escapes, Unicode,
			// whitespace and empty text. Provenance is recorded in diagnostics;
			// do not inject prose into the user's historical context.
			parts = append(parts, `{"type":"output_text","text":`+part.Get("text").Raw+`}`)
		}
		return true
	})
	if len(parts) == 0 {
		return nil, nil
	}
	message := `{"type":"message","role":"assistant","content":[` + strings.Join(parts, ",") + `]`
	if metadata := item.Get("internal_chat_message_metadata_passthrough"); metadata.Exists() {
		message += `,"internal_chat_message_metadata_passthrough":` + metadata.Raw
	}
	return []byte(message + `}`), nil
}
