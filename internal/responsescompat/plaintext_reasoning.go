package responsescompat

import (
	"strconv"
	"strings"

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

// ProjectPlaintextReasoningForGPT converts only fully understood plaintext
// reasoning into assistant history without inserting explanatory text. It never creates native state or
// rewrites the canonical source. Unknown or nonempty encrypted state is retained
// intact for the existing native-history compatibility/validation boundary.
func ProjectPlaintextReasoningForGPT(body []byte, models ...string) ([]byte, error) {
	if responsesHistoryTargetFamily(models) != "gpt" {
		return body, nil
	}
	return projectPlaintextReasoning(body, false)
}

// ProjectPlaintextReasoningForClaude retains readable Responses history as
// ordinary assistant text. Summary-only reasoning is native to GPT, but Claude
// cannot consume it as thinking without a genuine compatible signature. Leave
// encrypted, signed and unknown items to the existing native-history boundary.
func ProjectPlaintextReasoningForClaude(body []byte) ([]byte, error) {
	return projectPlaintextReasoning(body, true)
}

func projectPlaintextReasoning(body []byte, includeSummaryOnly bool) ([]byte, error) {
	input := gjson.GetBytes(body, "input")
	if !input.IsArray() {
		return body, nil
	}
	validated := false
	for index, item := range input.Array() {
		replacement, err := plaintextReasoningMessage(item, includeSummaryOnly)
		if err != nil {
			return nil, err
		}
		if replacement == nil {
			continue
		}
		if !validated {
			if err := validateJSONNoDuplicateObjectKeys(body); err != nil {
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

func plaintextReasoningMessage(item gjson.Result, includeSummaryOnly bool) ([]byte, error) {
	if !item.IsObject() || item.Get("type").String() != "reasoning" || (!includeSummaryOnly && len(item.Get("content").Array()) == 0) {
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
	// Preserve original field/segment order, JSON string spelling and whitespace.
	item.ForEach(func(key, value gjson.Result) bool {
		if key.Str == "content" || key.Str == "summary" {
			for _, part := range value.Array() {
				parts = append(parts, `{"type":"output_text","text":`+part.Get("text").Raw+`}`)
			}
		}
		return true
	})
	if len(parts) == 0 {
		return nil, nil
	}
	metadata := ""
	if value := item.Get("internal_chat_message_metadata_passthrough"); value.Exists() {
		metadata = `,"internal_chat_message_metadata_passthrough":` + value.Raw
	}
	return []byte(`{"type":"message","role":"assistant","content":[` + strings.Join(parts, ",") + "]" + metadata + "}"), nil
}
