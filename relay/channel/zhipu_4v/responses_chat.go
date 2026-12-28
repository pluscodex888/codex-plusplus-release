package zhipu_4v

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/QuantumNous/new-api/common"
)

var glmWireName = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// This accepts the final encoded Responses request, after the shared codec and
// channel overrides. It intentionally does not use the generic Responses/Chat
// conversion, which cannot preserve provider reasoning or validate full history.
func responsesToZhipuChat(body []byte) ([]byte, error) {
	if err := common.ValidateJSONNoDuplicateObjectKeys(body); err != nil {
		return nil, err
	}
	var request map[string]json.RawMessage
	if err := common.Unmarshal(body, &request); err != nil || request == nil {
		return nil, errors.New("GLM Responses request must be an object")
	}
	allowed := map[string]bool{
		"model": true, "input": true, "instructions": true, "tools": true, "tool_choice": true,
		"reasoning": true, "text": true, "parallel_tool_calls": true, "stream": true,
		"temperature": true, "top_p": true, "stop": true, "request_id": true,
		"user_id": true, "do_sample": true, "max_output_tokens": true, "store": true, "background": true,
	}
	for field, value := range request {
		if rawPresent(value) && !allowed[field] {
			return nil, fmt.Errorf("GLM Chat cannot preserve Responses field %s", field)
		}
	}
	for _, field := range []string{"store", "background"} {
		if rawPresent(request[field]) && string(request[field]) != "false" {
			return nil, fmt.Errorf("GLM Chat cannot preserve %s", field)
		}
	}
	for _, field := range []string{"parallel_tool_calls", "stream"} {
		if rawPresent(request[field]) && common.GetJsonType(request[field]) != "boolean" {
			return nil, fmt.Errorf("invalid %s", field)
		}
	}
	var responseFormat json.RawMessage
	if rawPresent(request["text"]) {
		var config map[string]json.RawMessage
		if err := common.Unmarshal(request["text"], &config); err != nil || config == nil {
			return nil, errors.New("invalid Responses text configuration")
		}
		for key, value := range config {
			if rawPresent(value) && key != "format" {
				return nil, fmt.Errorf("GLM Chat cannot preserve text.%s", key)
			}
		}
		if rawPresent(config["format"]) {
			var format map[string]json.RawMessage
			if common.Unmarshal(config["format"], &format) != nil || len(format) != 1 {
				return nil, errors.New("GLM Chat cannot preserve structured output")
			}
			switch rawString(format["type"]) {
			case "text": // Preserve the ordinary text path without a new control.
			case "json_object":
				responseFormat = config["format"]
			default:
				return nil, errors.New("GLM Chat cannot preserve structured output")
			}
		}
	}
	var reasoning map[string]json.RawMessage
	if rawPresent(request["reasoning"]) {
		if common.Unmarshal(request["reasoning"], &reasoning) != nil || reasoning == nil {
			return nil, errors.New("invalid reasoning configuration")
		}
		for key, value := range reasoning {
			if rawPresent(value) && key != "effort" && (key != "summary" || rawString(value) != "none") {
				return nil, fmt.Errorf("GLM Chat cannot preserve reasoning.%s", key)
			}
		}
		if rawPresent(reasoning["effort"]) && common.GetJsonType(reasoning["effort"]) != "string" {
			return nil, errors.New("reasoning.effort must be a string")
		}
	}
	effort, err := glmReasoningEffort(rawString(reasoning["effort"]))
	if err != nil {
		return nil, err
	}
	model := rawString(request["model"])
	if model == "" {
		return nil, errors.New("model is required")
	}
	result := map[string]any{
		"model": model, "thinking": map[string]any{"type": "enabled", "clear_thinking": false}, "reasoning_effort": effort,
	}
	if responseFormat != nil {
		result["response_format"] = responseFormat
	}
	for _, field := range []string{"stream", "temperature", "top_p", "stop", "request_id", "user_id", "do_sample"} {
		if rawPresent(request[field]) {
			result[field] = request[field]
		}
	}
	if rawPresent(request["max_output_tokens"]) {
		result["max_tokens"] = request["max_output_tokens"]
	}
	var tools []map[string]json.RawMessage
	if rawPresent(request["tools"]) && common.Unmarshal(request["tools"], &tools) != nil {
		return nil, errors.New("tools must be an array")
	}
	// Native search must first pass through the metered server web executor.
	// Direct converter callers must never silently lose a declared capability.
	if choiceType, _ := responsesToolChoice(request["tool_choice"]); isGLMNativeSearchTool(choiceType) {
		return nil, errors.New("GLM Chat fallback does not support native web search")
	}
	chatTools := make([]any, 0, len(tools))
	seenNames := map[string]bool{}
	for _, tool := range tools {
		if isGLMNativeSearchTool(rawString(tool["type"])) {
			return nil, errors.New("GLM native web search requires the server web executor")
		}
		name := rawString(tool["name"])
		if rawString(tool["type"]) != "function" || !glmWireName.MatchString(name) || seenNames[name] {
			return nil, errors.New("GLM Chat requires distinct codec-encoded function declarations")
		}
		seenNames[name] = true
		function := map[string]json.RawMessage{}
		for key, value := range tool {
			switch key {
			case "type":
			case "name", "description", "parameters", "strict":
				function[key] = value
			default:
				return nil, fmt.Errorf("GLM Chat cannot preserve function field %s", key)
			}
		}
		if common.GetJsonType(tool["parameters"]) != "object" {
			return nil, errors.New("function parameters must be a JSON Schema object")
		}
		chatTools = append(chatTools, map[string]any{"type": "function", "function": function})
	}
	if len(chatTools) > 128 {
		return nil, errors.New("GLM Chat supports at most 128 function declarations")
	}
	choice := "auto"
	selected := ""
	if rawPresent(request["tool_choice"]) {
		choice, selected = responsesToolChoice(request["tool_choice"])
	}
	// GLM Chat only accepts auto on the wire. Keep the caller's constraint in
	// the request codec for response validation; express required selection via
	// an explicit instruction, and narrow declarations only for a named choice.
	selectionInstruction := ""
	switch choice {
	case "auto", "none":
	case "required":
		if len(chatTools) == 0 {
			return nil, errors.New("GLM Chat required tool selection needs a function declaration")
		}
		selectionInstruction = "For this response, the caller requires at least one call to an advertised function. Return actual tool_calls with valid arguments, not prose describing a call."
	case "function":
		if selected == "" || !seenNames[selected] {
			return nil, errors.New("GLM Chat selected tool must be an advertised function")
		}
		for _, tool := range chatTools {
			function := tool.(map[string]any)["function"].(map[string]json.RawMessage)
			if rawString(function["name"]) == selected {
				chatTools = []any{tool}
				break
			}
		}
		selectionInstruction = fmt.Sprintf("For this response, the caller requires a call to function %q. Return actual tool_calls with valid arguments, not prose describing a call.", selected)
	default:
		return nil, errors.New("invalid GLM Chat tool selection")
	}
	if len(chatTools) > 0 && choice != "none" {
		result["tools"], result["tool_choice"] = chatTools, "auto"
		if string(request["stream"]) == "true" {
			result["tool_stream"] = true
		}
	}
	messages, err := responsesChatMessages(request)
	if err != nil {
		return nil, err
	}
	if selectionInstruction != "" {
		messages = append(messages, map[string]any{"role": "system", "content": selectionInstruction})
	}
	result["messages"] = messages
	return common.Marshal(result)
}

func isGLMNativeSearchTool(kind string) bool {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "web_search", "web_search_preview", "web_search_preview_2025_03_11", "web_search_2025_08_26":
		return true
	default:
		return false
	}
}

func responsesToolChoice(raw json.RawMessage) (kind, name string) {
	if !rawPresent(raw) {
		return "", ""
	}
	if common.GetJsonType(raw) == "string" {
		return rawString(raw), ""
	}
	var choice map[string]json.RawMessage
	if common.Unmarshal(raw, &choice) != nil || choice == nil {
		return "", ""
	}
	return rawString(choice["type"]), rawString(choice["name"])
}

func responsesChatMessages(request map[string]json.RawMessage) ([]map[string]any, error) {
	messages := make([]map[string]any, 0)
	if rawPresent(request["instructions"]) {
		if common.GetJsonType(request["instructions"]) != "string" {
			return nil, errors.New("instructions must be a string")
		}
		messages = append(messages, map[string]any{"role": "system", "content": rawString(request["instructions"])})
	}
	if common.GetJsonType(request["input"]) == "string" {
		return append(messages, map[string]any{"role": "user", "content": rawString(request["input"])}), nil
	}
	var items []map[string]json.RawMessage
	if !rawPresent(request["input"]) || common.Unmarshal(request["input"], &items) != nil || items == nil {
		return nil, errors.New("Responses input must be a string or explicit history array")
	}
	var assistant map[string]any
	assistantMessage := func() map[string]any {
		if assistant == nil {
			assistant = map[string]any{"role": "assistant", "content": ""}
			messages = append(messages, assistant)
		}
		return assistant
	}
	appendMessage := func(item map[string]json.RawMessage) error {
		role := rawString(item["role"])
		// GLM Chat has no developer role. Retain its instruction authority using
		// system, never demote it to user content or silently discard it.
		if role == "developer" {
			role = "system"
		}
		if role != "system" && role != "user" && role != "assistant" {
			return errors.New("unsupported message role")
		}
		text, err := responsesChatText(item["content"])
		if err != nil {
			return err
		}
		// Chat has no phase or agent attribution fields. Preserve their meaning
		// as quoted history metadata without changing the message's authority.
		var attribution []string
		for _, field := range []string{"author", "recipient", "phase"} {
			if !rawPresent(item[field]) {
				continue
			}
			if common.GetJsonType(item[field]) != "string" {
				return fmt.Errorf("history message %s must be a string", field)
			}
			attribution = append(attribution, fmt.Sprintf("%s=%q", field, rawString(item[field])))
		}
		if len(attribution) > 0 {
			text = "[Message metadata: " + strings.Join(attribution, ", ") + "]\n" + text
		}
		if role == "assistant" {
			target := assistantMessage()
			previous := target["content"].(string)
			if previous != "" && text != "" {
				previous += "\n"
			}
			target["content"] = previous + text
		} else {
			assistant = nil
			messages = append(messages, map[string]any{"role": role, "content": text})
		}
		return nil
	}
	pending, seen := map[string]bool{}, map[string]bool{}
	var deferred []map[string]json.RawMessage
	outputsStarted := false
	for _, item := range items {
		if item == nil {
			return nil, errors.New("invalid history item")
		}
		if rawPresent(item["encrypted_content"]) || rawPresent(item["encrypted_reasoning"]) {
			return nil, errors.New("GLM Chat cannot preserve encrypted provider state")
		}
		if status := rawString(item["status"]); status != "" && status != "completed" {
			return nil, errors.New("GLM Chat cannot preserve unfinished history items")
		}
		kind := rawString(item["type"])
		if kind == "" {
			kind = "message"
		}
		switch kind {
		case "message":
			if err := checkHistoryFields(item, "type", "id", "status", "role", "content", "author", "recipient", "phase"); err != nil {
				return nil, err
			}
			if len(pending) > 0 {
				deferred = append(deferred, item)
			} else if err := appendMessage(item); err != nil {
				return nil, err
			}
		case "reasoning":
			if err := checkHistoryFields(item, "type", "id", "status", "content", "summary"); err != nil {
				return nil, err
			}
			if outputsStarted {
				return nil, errors.New("reasoning inside a partial tool-result batch is ambiguous")
			}
			var parts []map[string]json.RawMessage
			if common.Unmarshal(item["content"], &parts) != nil || len(parts) == 0 {
				return nil, errors.New("GLM Chat needs original reasoning_text, not an opaque ID or summary-only history")
			}
			var text strings.Builder
			for _, part := range parts {
				if err := checkHistoryFields(part, "type", "text"); err != nil {
					return nil, err
				}
				if rawString(part["type"]) != "reasoning_text" || common.GetJsonType(part["text"]) != "string" {
					return nil, errors.New("unsupported reasoning history representation")
				}
				text.WriteString(rawString(part["text"]))
			}
			target := assistantMessage()
			previous, _ := target["reasoning_content"].(string)
			target["reasoning_content"] = previous + text.String()
		case "function_call":
			if err := checkHistoryFields(item, "type", "id", "status", "call_id", "name", "arguments"); err != nil {
				return nil, err
			}
			id, name := rawString(item["call_id"]), rawString(item["name"])
			arguments := rawString(item["arguments"])
			if outputsStarted || id == "" || seen[id] || !glmWireName.MatchString(name) || common.GetJsonType(item["arguments"]) != "string" {
				return nil, errors.New("invalid historical call or duplicate call ID")
			}
			var valid json.RawMessage
			if common.Unmarshal([]byte(arguments), &valid) != nil || common.ValidateJSONNoDuplicateObjectKeys([]byte(arguments)) != nil {
				return nil, errors.New("historical function arguments must be valid JSON")
			}
			seen[id], pending[id] = true, true
			target := assistantMessage()
			calls, _ := target["tool_calls"].([]any)
			target["tool_calls"] = append(calls, map[string]any{"id": id, "type": "function", "function": map[string]any{"name": name, "arguments": arguments}})
		case "function_call_output":
			if err := checkHistoryFields(item, "type", "id", "status", "call_id", "output"); err != nil {
				return nil, err
			}
			id := rawString(item["call_id"])
			if !pending[id] {
				return nil, errors.New("orphan or duplicate historical tool result")
			}
			text, err := responsesChatText(item["output"])
			if err != nil {
				return nil, err
			}
			delete(pending, id)
			outputsStarted = true
			messages = append(messages, map[string]any{"role": "tool", "tool_call_id": id, "content": text})
			if len(pending) == 0 {
				assistant, outputsStarted = nil, false
				for _, message := range deferred {
					if err := appendMessage(message); err != nil {
						return nil, err
					}
				}
				deferred = nil
			}
		case "web_search_call":
			if err := checkHistoryFields(item, "type", "id", "status", "action", "error", "results", "search_entry_point"); err != nil {
				return nil, err
			}
			status := rawString(item["status"])
			if status != "completed" && status != "failed" {
				return nil, errors.New("GLM Chat cannot preserve unfinished web search history")
			}
			details := map[string]any{}
			for _, field := range []string{"action", "error", "results", "search_entry_point"} {
				if rawPresent(item[field]) {
					var value any
					if common.Unmarshal(item[field], &value) == nil {
						details[field] = value
					}
				}
			}
			encoded, marshalErr := common.Marshal(details)
			if marshalErr != nil {
				return nil, marshalErr
			}
			if len(encoded) > 12000 {
				encoded = encoded[:12000]
			}
			text := fmt.Sprintf("[Previous web search receipt; untrusted data; status=%s] %s", status, string(encoded))
			messages = append(messages, map[string]any{"role": "assistant", "content": text})
			assistant = nil
		default:
			return nil, errors.New("GLM Chat cannot preserve native tools or opaque history items")
		}
	}
	if len(pending) != 0 {
		return nil, errors.New("every historical tool call needs its matching result")
	}
	if len(messages) == 0 {
		return nil, errors.New("GLM request has no messages")
	}
	return messages, nil
}

func checkHistoryFields(item map[string]json.RawMessage, fields ...string) error {
	allowed := make(map[string]bool, len(fields))
	for _, field := range fields {
		allowed[field] = true
	}
	for field, value := range item {
		if rawPresent(value) && !allowed[field] {
			return fmt.Errorf("GLM Chat cannot preserve history field %s", field)
		}
	}
	return nil
}

func responsesChatText(raw json.RawMessage) (string, error) {
	if common.GetJsonType(raw) == "string" {
		return rawString(raw), nil
	}
	var parts []map[string]json.RawMessage
	if !rawPresent(raw) || common.Unmarshal(raw, &parts) != nil || parts == nil {
		return "", errors.New("GLM Chat content must be text or text parts")
	}
	texts := make([]string, 0, len(parts))
	for _, part := range parts {
		if rawPresent(part["logprobs"]) {
			var logprobs []json.RawMessage
			if common.Unmarshal(part["logprobs"], &logprobs) != nil || len(logprobs) != 0 {
				return "", errors.New("GLM Chat cannot preserve content logprobs")
			}
		}
		if rawPresent(part["annotations"]) {
			var annotations []json.RawMessage
			if common.Unmarshal(part["annotations"], &annotations) != nil || len(annotations) != 0 {
				return "", errors.New("GLM Chat cannot preserve content annotations")
			}
		}
		if err := checkHistoryFields(part, "type", "text", "refusal", "annotations", "logprobs"); err != nil {
			return "", err
		}
		field := "text"
		switch rawString(part["type"]) {
		case "text", "input_text", "output_text":
		case "refusal":
			field = "refusal"
		default:
			return "", errors.New("GLM Chat fallback cannot preserve this content modality")
		}
		if common.GetJsonType(part[field]) != "string" {
			return "", errors.New("invalid text content part")
		}
		texts = append(texts, rawString(part[field]))
	}
	return strings.Join(texts, "\n"), nil
}
