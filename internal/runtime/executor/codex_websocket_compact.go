package executor

import (
	"bytes"
	"encoding/json"
	"net/http"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/responsescompat"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// normalizeCodexCompactionHistory projects relay-owned history item variants
// onto the Responses item variants accepted by the native Codex endpoint.  It
// is deliberately used only for standalone compaction: ordinary generation
// must keep the caller's item contract unchanged.
func normalizeCodexCompactionHistory(body []byte) []byte {
	if !gjson.ValidBytes(body) {
		return body
	}
	input := gjson.GetBytes(body, "input")
	if !input.IsArray() {
		return body
	}
	items := input.Array()
	changed := false
	projected := make([]json.RawMessage, 0, len(items))
	for _, value := range items {
		item := make(map[string]json.RawMessage)
		if json.Unmarshal([]byte(value.Raw), &item) != nil {
			return body
		}
		typ := value.Get("type").String()
		if typ == "message" && value.Get("role").String() == "system" {
			item["role"] = json.RawMessage(`"developer"`)
			changed = true
		}
		switch typ {
		case "custom_tool_call":
			if _, ok := item["input"]; ok {
				if _, exists := item["arguments"]; !exists {
					arguments := item["input"]
					if len(arguments) > 0 {
						var argumentValue string
						if json.Unmarshal(arguments, &argumentValue) == nil {
							item["arguments"], _ = json.Marshal(argumentValue)
						} else {
							item["arguments"] = arguments
						}
						delete(item, "input")
					}
				}
			}
			item["type"] = json.RawMessage(`"function_call"`)
			changed = true
		case "custom_tool_call_output":
			item["type"] = json.RawMessage(`"function_call_output"`)
			changed = true
		case "image_generation_call":
			// This is already a native response item. Preserve its complete
			// representation; the shared outbound projection below repairs only
			// the protocol-required item ID when an older history used call_*.
			projected = append(projected, json.RawMessage(value.Raw))
			continue
		}
		encoded, err := json.Marshal(item)
		if err != nil {
			return body
		}
		projected = append(projected, encoded)
	}
	if !changed {
		if repaired, err := responsescompat.ProjectOfficialGPTCustomItemIDs(body); err == nil {
			if repaired, err = responsescompat.ProjectOfficialGPTImageItemIDs(repaired); err == nil {
				return repaired
			}
		}
		return body
	}
	encoded, err := json.Marshal(projected)
	if err != nil {
		return body
	}
	updated, err := sjson.SetRawBytes(body, "input", encoded)
	if err != nil {
		return body
	}
	// Bind function IDs as part of this shared projection, including the
	// authenticated native/common alternatives. A later-only ID repair would
	// invalidate their input digest and lose the no-replay dispatch proof.
	if repaired, err := responsescompat.ProjectOfficialGPTCustomItemIDs(updated); err == nil {
		if repaired, err = responsescompat.ProjectOfficialGPTImageItemIDs(repaired); err == nil {
			return repaired
		}
	}
	return updated
}

// A standalone compact request supplies a complete window on a fresh connection.
// This is the official compact_remote_v2_attempt.rs flow: original input followed
// by CompactionTrigger, never a guessed previous_response_id or a normal prompt.
func codexWebsocketCompactionInput(body []byte) ([]byte, error) {
	input := gjson.GetBytes(body, "input")
	if !gjson.ValidBytes(body) || !input.IsArray() || len(input.Array()) == 0 || gjson.GetBytes(body, "previous_response_id").Exists() {
		return nil, statusErr{code: http.StatusBadRequest, msg: `{"error":{"code":"invalid_compaction_input","message":"Native compaction requires a complete nonempty input window"}}`}
	}
	for _, item := range input.Array() {
		if !item.IsObject() || item.Get("type").String() == "compaction_trigger" {
			return nil, statusErr{code: http.StatusBadRequest, msg: `{"error":{"code":"invalid_compaction_input"}}`}
		}
	}
	return sjson.SetRawBytes(body, "input.-1", []byte(`{"type":"compaction_trigger"}`))
}

// Translate only the local compact response envelope. Opaque contents, real
// usage and identity come from the accepted upstream response. Keep original
// user/developer messages verbatim: they remain client-owned retained context.
// Tools and reasoning are represented by the genuine compaction item, not an
// invented readable summary. No generated object is sent to the provider here.
func codexWebsocketCompactionResult(inputBody, event []byte) ([]byte, error) {
	response := gjson.GetBytes(event, "response")
	output := response.Get("output").Array()
	var checkpoint gjson.Result
	count := 0
	for _, item := range output {
		if item.Get("type").String() == "compaction" {
			checkpoint = item
			count++
		}
	}
	// The official collector permits additional output items, but requires
	// exactly one compaction item and a completed response before installation.
	if response.Get("status").String() != "completed" || count != 1 || checkpoint.Get("encrypted_content").String() == "" {
		return nil, statusErr{code: http.StatusBadGateway, msg: `{"error":{"code":"invalid_native_compaction_response","message":"Native compaction did not return one completed checkpoint"}}`}
	}
	retained := make([]json.RawMessage, 0)
	for _, item := range gjson.GetBytes(inputBody, "input").Array() {
		role, kind := item.Get("role").String(), item.Get("type").String()
		if (kind == "" || kind == "message") && (role == "user" || role == "developer") {
			raw := []byte(item.Raw)
			if kind == "" {
				raw, _ = sjson.SetBytes(raw, "type", "message")
			}
			retained = append(retained, json.RawMessage(raw))
		}
	}
	retained = append(retained, json.RawMessage(checkpoint.Raw))
	window, err := json.Marshal(retained)
	if err != nil {
		return nil, err
	}
	out, err := sjson.SetRawBytes([]byte(response.Raw), "output", window)
	if err != nil {
		return nil, err
	}
	out, err = sjson.SetBytes(out, "object", "response.compaction")
	return bytes.Clone(out), err
}
