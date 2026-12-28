package channel

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/service/relayconvert"
)

// The assistant consumes typed Responses items, while the ordinary part and
// public reply retain Chat Completions. Convert the immutable inbound Chat
// separately: never use the channel-mutated ordinary body as its history.
func serverAssistantChatContext(raw []byte, session, requestID string) ([]byte, error) {
	var request dto.GeneralOpenAIRequest
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &request); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return nil, errors.New("assistant Chat context must be a JSON object")
	}
	if len(request.Messages) == 0 {
		return nil, errors.New("assistant Chat context requires messages")
	}
	var rawMessages []map[string]json.RawMessage
	if err := json.Unmarshal(fields["messages"], &rawMessages); err != nil {
		return nil, err
	}
	base := request
	base.Messages = nil
	converted, err := relayconvert.ChatCompletionsRequestToResponsesRequest(&base)
	if err != nil {
		return nil, err
	}
	items := make([]map[string]json.RawMessage, 0, len(request.Messages))
	callTypes := make(map[string]string)
	for index, original := range request.Messages {
		message := original
		for key := range rawMessages[index] {
			switch key {
			case "role", "content", "tool_calls", "tool_call_id", "reasoning_content", "reasoning":
			default:
				return nil, errors.New("assistant Chat message extension cannot be projected without loss")
			}
		}
		content, contentErr := serverAssistantChatContent(rawMessages[index]["content"], original.Role)
		if contentErr != nil {
			return nil, contentErr
		}
		if message.Role == "" {
			return nil, errors.New("assistant Chat message role is missing")
		}
		if message.Role == "tool" || message.Role == "function" {
			if message.ToolCallId == "" || callTypes[message.ToolCallId] == "" {
				return nil, errors.New("assistant Chat tool result has no matching call")
			}
		}
		for _, call := range message.ParseToolCalls() {
			if call.ID == "" || callTypes[call.ID] != "" {
				return nil, errors.New("assistant Chat tool call identity is missing or duplicated")
			}
			callTypes[call.ID] = call.Type
			if call.Type == "" {
				callTypes[call.ID] = "function"
			}
		}
		// The generic converter merges/trims system instructions. Preserve each
		// message's exact text and order instead, then restore its original role.
		if message.Role == "system" || message.Role == "developer" {
			message.Role = "user"
		}
		part, convertErr := relayconvert.ChatCompletionsRequestToResponsesRequest(&dto.GeneralOpenAIRequest{Model: request.Model, Messages: []dto.Message{message}})
		if convertErr != nil {
			return nil, convertErr
		}
		var projected []map[string]json.RawMessage
		if err := json.Unmarshal(part.Input, &projected); err != nil {
			return nil, err
		}
		projectedCalls := 0
		for _, item := range projected {
			var role, kind string
			_ = json.Unmarshal(item["role"], &role)
			_ = json.Unmarshal(item["type"], &kind)
			if kind == "function_call" || kind == "custom_tool_call" {
				projectedCalls++
			}
			if role != "" {
				item["type"] = json.RawMessage(`"message"`)
				if original.Role == "system" || original.Role == "developer" {
					item["role"], _ = json.Marshal(original.Role)
				}
				var text string
				if json.Unmarshal(item["content"], &text) == nil {
					textType := "input_text"
					if role == "assistant" {
						textType = "output_text"
					}
					item["content"], _ = json.Marshal([]map[string]string{{"type": textType, "text": text}})
				}
				if content != nil {
					item["content"] = content
				}
			}
			if kind == "reasoning" && len(item["summary"]) == 0 {
				item["summary"] = json.RawMessage(`[]`)
			}
			if kind == "function_call_output" && (callTypes[original.ToolCallId] == "custom" || callTypes[original.ToolCallId] == "custom_tool_call") {
				item["type"] = json.RawMessage(`"custom_tool_call_output"`)
			}
			items = append(items, item)
		}
		if projectedCalls != len(original.ParseToolCalls()) {
			return nil, errors.New("assistant Chat tool calls cannot be projected without loss")
		}
	}
	converted.Input, err = json.Marshal(items)
	if err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(converted)
	if err != nil {
		return nil, err
	}
	var output map[string]json.RawMessage
	if err = json.Unmarshal(encoded, &output); err != nil {
		return nil, err
	}
	// Preserve session aliases and metadata as raw JSON, including large integer
	// fields. Ordinary stateless Chat gets a per-request identity, never an
	// invented prior conversation or a shared session across callers.
	for _, key := range []string{"session_id", "externalSessionId", "client_metadata", "metadata"} {
		if value, exists := fields[key]; exists {
			output[key] = value
		}
	}
	var metadata map[string]json.RawMessage
	_ = json.Unmarshal(fields["client_metadata"], &metadata)
	_, sessionExists := fields["session_id"]
	_, externalExists := fields["externalSessionId"]
	_, metadataSession := metadata["session_id"]
	_, metadataThread := metadata["thread_id"]
	if !sessionExists && !externalExists && !metadataSession && !metadataThread && session == "" {
		if requestID == "" {
			return nil, errors.New("assistant stateless Chat request identity is missing")
		}
		digest := sha256.Sum256([]byte(requestID))
		output["session_id"], _ = json.Marshal("assistant-chat-" + hex.EncodeToString(digest[:]))
	}
	// Function descriptors retain their raw schema, namespace and strict flags.
	// The shared DTO converter deliberately projects fewer fields for providers.
	if rawTools, exists := fields["tools"]; exists {
		var tools []map[string]json.RawMessage
		if err := json.Unmarshal(rawTools, &tools); err != nil {
			return nil, err
		}
		for index, tool := range tools {
			var kind string
			_ = json.Unmarshal(tool["type"], &kind)
			if kind != "function" {
				continue
			}
			var function map[string]json.RawMessage
			if err := json.Unmarshal(tool["function"], &function); err != nil || function == nil {
				return nil, fmt.Errorf("assistant Chat tool %d has no function descriptor", index)
			}
			function["type"] = json.RawMessage(`"function"`)
			if namespace, exists := tool["namespace"]; exists {
				function["namespace"] = namespace
			}
			tools[index] = function
		}
		output["tools"], err = json.Marshal(tools)
		if err != nil {
			return nil, err
		}
	}
	return json.Marshal(output)
}

// DTO media parsing skips unknown parts and drops image detail/extensions.
// Handle the exact supported raw parts here; otherwise retain ordinary Chat.
func serverAssistantChatContent(raw json.RawMessage, role string) (json.RawMessage, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return nil, nil
	}
	if role == "tool" || role == "function" {
		return nil, errors.New("assistant Chat structured tool output cannot be projected without loss")
	}
	var parts []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &parts); err != nil {
		return nil, err
	}
	for _, part := range parts {
		var kind string
		_ = json.Unmarshal(part["type"], &kind)
		switch kind {
		case "text":
			if len(part) != 2 || json.Unmarshal(part["text"], &text) != nil {
				return nil, errors.New("assistant Chat text part cannot be projected without loss")
			}
			part["type"] = json.RawMessage(`"input_text"`)
			if role == "assistant" {
				part["type"] = json.RawMessage(`"output_text"`)
			}
		case "image_url":
			if len(part) != 2 {
				return nil, errors.New("assistant Chat image extension cannot be projected without loss")
			}
			if json.Unmarshal(part["image_url"], &text) != nil {
				var image map[string]json.RawMessage
				if json.Unmarshal(part["image_url"], &image) != nil || json.Unmarshal(image["url"], &text) != nil {
					return nil, errors.New("assistant Chat image URL is invalid")
				}
				for key := range image {
					if key != "url" && key != "detail" {
						return nil, errors.New("assistant Chat image extension cannot be projected without loss")
					}
				}
				part["image_url"] = image["url"]
				if detail, exists := image["detail"]; exists {
					part["detail"] = detail
				}
			}
			part["type"] = json.RawMessage(`"input_image"`)
		default:
			return nil, errors.New("assistant Chat media part cannot be projected without loss")
		}
	}
	return json.Marshal(parts)
}
