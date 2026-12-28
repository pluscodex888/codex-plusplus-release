package glmthirdparty

import (
	"encoding/json"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/glmbridge"
	"github.com/QuantumNous/new-api/types"
)

// ValidateJSONObjectChatResponse verifies the provider's complete answer without
// repairing or extracting JSON from prose. The caller retains the original bytes.
// Business error envelopes continue through the existing provider error handler.
func ValidateJSONObjectChatResponse(body []byte) error {
	invalid := func() error {
		return &glmbridge.Error{Code: "invalid_response_format", Message: "third-party GLM JSON output requires one complete assistant JSON object with finish_reason=stop"}
	}
	if common.ValidateJSONNoDuplicateObjectKeys(body) != nil {
		return invalid()
	}
	var response map[string]json.RawMessage
	if common.Unmarshal(body, &response) != nil || response == nil {
		return invalid()
	}
	if rawPresent(response["error"]) {
		return nil
	}
	// Preserve the existing Responses GLM handler's flat business-failure
	// envelopes. They must reach its original-byte forwarding path, not be
	// relabelled as a malformed successful JSON completion here.
	kind, status := rawString(response["type"]), rawString(response["status"])
	if kind == "error" || kind == "response.error" || strings.HasSuffix(kind, "_error") ||
		response["code"] != nil && response["message"] != nil && response["choices"] == nil && response["output"] == nil {
		var provider types.OpenAIError
		if common.Unmarshal(body, &provider) == nil && (provider.Message != "" || provider.Code != nil || provider.Type != "") {
			return nil
		}
	}
	if status == "failed" || status == "incomplete" || kind == "response.failed" || kind == "response.incomplete" || kind == "error" || kind == "response.error" {
		return nil
	}
	var choices []map[string]json.RawMessage
	if common.Unmarshal(response["choices"], &choices) != nil || len(choices) != 1 || rawString(choices[0]["finish_reason"]) != "stop" {
		return invalid()
	}
	var index int
	if common.GetJsonType(choices[0]["index"]) != "number" || common.Unmarshal(choices[0]["index"], &index) != nil || index != 0 {
		return invalid()
	}
	var message map[string]json.RawMessage
	if common.Unmarshal(choices[0]["message"], &message) != nil || rawString(message["role"]) != "assistant" || common.GetJsonType(message["content"]) != "string" {
		return invalid()
	}
	if rawPresent(message["function_call"]) || rawPresent(message["refusal"]) && rawString(message["refusal"]) != "" {
		return invalid()
	}
	if rawPresent(message["tool_calls"]) {
		var calls []json.RawMessage
		if common.Unmarshal(message["tool_calls"], &calls) != nil || len(calls) != 0 {
			return invalid()
		}
	}
	content := []byte(rawString(message["content"]))
	var object map[string]json.RawMessage
	if common.Unmarshal(content, &object) != nil || object == nil || common.ValidateJSONNoDuplicateObjectKeys(content) != nil {
		return invalid()
	}
	return nil
}
