package responsescompat

import (
	"encoding/json"
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/filecompat"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// ProjectHistoryForGPT derives the selected destination's copy, never canonical history.
// Native encrypted items and unsupported attachments remain untouched.
func ProjectHistoryForGPT(body []byte, models ...string) ([]byte, error) {
	if responsesHistoryTargetFamily(models) != "gpt" {
		return body, nil
	}
	// Validate the immutable source before a tolerant attachment decoder can
	// decide it needs no conversion and silently discard duplicate fields.
	if err := validateJSONNoDuplicateObjectKeys(body); err != nil {
		return nil, err
	}
	var err error
	body, err = ProjectExecHistoryForGPT(body, models...)
	if err != nil {
		return nil, err
	}
	body, err = ProjectSystemRolesForGPT(body, models...)
	if err != nil {
		return nil, err
	}
	body, err = ProjectPlaintextReasoningForGPT(body, models...)
	if err != nil {
		return nil, err
	}
	body, err = filecompat.ProjectResponses(body)
	if err != nil {
		return nil, err
	}
	body, err = ProjectCustomImagesForGPT(body, models...)
	if err != nil {
		return nil, err
	}
	body, _, err = ProjectLegacyCustomItemIDs(body)
	return body, err
}

// ProjectOfficialGPTCompactHistory applies the final compact-only Responses
// item projection after the general GPT history projection. The provider's
// compact endpoint accepts function_call/fc_* items; relay-native
// custom_tool_call/ctc_* items are an internal history representation and must
// never be sent unchanged on this official compact hop. The source body is
// never mutated; only the derived delivery copy is changed.
func ProjectOfficialGPTCompactHistory(body []byte) ([]byte, error) {
	if err := validateJSONNoDuplicateObjectKeys(body); err != nil {
		return nil, err
	}
	var err error
	body, err = projectExecHistory(body)
	if err != nil {
		return nil, err
	}
	input := gjson.GetBytes(body, "input")
	if !input.IsArray() {
		return ProjectOfficialGPTCustomItemIDs(body)
	}
	changed := false
	items := make([]json.RawMessage, 0, len(input.Array()))
	for _, value := range input.Array() {
		item := make(map[string]json.RawMessage)
		if err := json.Unmarshal([]byte(value.Raw), &item); err != nil {
			return nil, err
		}
		switch value.Get("type").String() {
		case "image_generation_call":
			// A legacy client can persist the tool call's call_* ID in an
			// image_generation_call item. Official compact rejects that ID
			// before processing. Omit only this malformed provider-owned item
			// from the delivery copy; the canonical history remains unchanged.
			if strings.HasPrefix(value.Get("id").String(), "call_") {
				changed = true
				continue
			}
		case "custom_tool_call":
			if raw, ok := item["input"]; ok {
				if _, exists := item["arguments"]; !exists {
					item["arguments"] = raw
				}
				delete(item, "input")
			}
			item["type"] = json.RawMessage(`"function_call"`)
			changed = true
		case "custom_tool_call_output":
			item["type"] = json.RawMessage(`"function_call_output"`)
			changed = true
		}
		encoded, err := json.Marshal(item)
		if err != nil {
			return nil, err
		}
		items = append(items, encoded)
	}
	if changed {
		encoded, err := json.Marshal(items)
		if err != nil {
			return nil, err
		}
		body, err = sjson.SetRawBytes(body, "input", encoded)
		if err != nil {
			return nil, err
		}
	}
	return ProjectOfficialGPTCustomItemIDs(body)
}
