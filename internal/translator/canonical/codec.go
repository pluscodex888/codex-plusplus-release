package canonical

import (
	"bytes"
	"encoding/json"
	"fmt"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/translator/clienttools"
	responses "github.com/router-for-me/CLIProxyAPI/v7/internal/translator/openai/openai/responses"
	"github.com/tidwall/gjson"
	"strings"
)

// Decode parses an OpenAI Chat or Responses request into one provider-neutral
// document.  It reports provider-owned state instead of dropping it.  A
// caller may then resolve that state from its context ledger and retry the
// next chain step; passing the raw request to another provider is unsafe.
func Decode(format WireFormat, raw []byte) (Document, LossReport, error) {
	raw = clienttools.ProjectBrowser(raw)
	raw = clienttools.ProjectAdditionalTools(raw)
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil {
		return Document{}, LossReport{}, fmt.Errorf("decode canonical request: %w", err)
	}
	if object == nil {
		return Document{}, LossReport{}, fmt.Errorf("decode canonical request: expected object")
	}
	var report LossReport
	var doc Document
	if value, ok := object["model"]; ok {
		_ = json.Unmarshal(value, &doc.Model)
	}
	switch format {
	case FormatChat:
		decodeChat(object, &doc, &report)
	case FormatResponses:
		decodeResponses(object, &doc, &report)
	default:
		return doc, report, fmt.Errorf("unsupported canonical input format %q", format)
	}
	if err := report.Error(); err != nil {
		return doc, report, err
	}
	return doc, report, nil
}

func decodeChat(object map[string]json.RawMessage, doc *Document, report *LossReport) {
	if raw, ok := object["messages"]; ok {
		var messages []json.RawMessage
		if err := json.Unmarshal(raw, &messages); err != nil {
			report.Add("messages", "invalid_messages", "messages must be an array", true)
		} else {
			for i, rawMessage := range messages {
				decodeChatMessage(rawMessage, doc, report, i)
			}
		}
	} else {
		report.Add("messages", "missing_messages", "Chat requests require messages", true)
	}
	decodeTools(object["tools"], doc, report, "tools")
	decodeGeneration(object, doc, report)
	unsupportedTopLevel(object, report, map[string]bool{
		"model": true, "messages": true, "tools": true, "tool_choice": true,
		"temperature": true, "top_p": true, "max_tokens": true, "max_completion_tokens": true,
		"stream": true, "response_format": true, "reasoning_effort": true,
		"parallel_tool_calls": true, "metadata": true,
	})
}

func decodeChatMessage(raw json.RawMessage, doc *Document, report *LossReport, index int) {
	var message map[string]json.RawMessage
	if err := json.Unmarshal(raw, &message); err != nil {
		report.Add(fmt.Sprintf("messages[%d]", index), "invalid_message", "message must be an object", true)
		return
	}
	var turn CanonicalTurn
	_ = json.Unmarshal(message["role"], &turn.Role)
	if turn.Role == "" {
		report.Add(fmt.Sprintf("messages[%d].role", index), "missing_role", "message role is required", true)
		return
	}
	_ = json.Unmarshal(message["name"], &turn.Name)
	if content, ok := message["content"]; ok && string(content) != "null" {
		turn.Parts = append(turn.Parts, parseContent(content, report, fmt.Sprintf("messages[%d].content", index))...)
	}
	if calls, ok := message["tool_calls"]; ok {
		var entries []json.RawMessage
		if json.Unmarshal(calls, &entries) != nil {
			report.Add(fmt.Sprintf("messages[%d].tool_calls", index), "invalid_tool_calls", "tool_calls must be an array", true)
		} else {
			for j, rawCall := range entries {
				var call map[string]json.RawMessage
				if json.Unmarshal(rawCall, &call) != nil {
					report.Add(fmt.Sprintf("messages[%d].tool_calls[%d]", index, j), "invalid_tool_call", "tool call must be an object", true)
					continue
				}
				var part Part
				part.Kind = PartToolCall
				_ = json.Unmarshal(call["id"], &part.CallID)
				var typ string
				_ = json.Unmarshal(call["type"], &typ)
				if typ != "" && typ != "function" {
					report.Add(fmt.Sprintf("messages[%d].tool_calls[%d].type", index, j), "unsupported_tool", "only function tool calls can be canonicalized", true)
					continue
				}
				var fn map[string]json.RawMessage
				_ = json.Unmarshal(call["function"], &fn)
				_ = json.Unmarshal(fn["name"], &part.ToolName)
				_ = json.Unmarshal(fn["arguments"], &part.Arguments)
				if part.ToolName == "" {
					report.Add(fmt.Sprintf("messages[%d].tool_calls[%d].function.name", index, j), "missing_tool_name", "function name is required", true)
					continue
				}
				turn.Parts = append(turn.Parts, part)
			}
		}
	}
	if turn.Role == "tool" {
		var callID string
		_ = json.Unmarshal(message["tool_call_id"], &callID)
		content, hasContent := message["content"]
		if len(turn.Parts) == 0 && hasContent {
			var output string
			if json.Unmarshal(content, &output) == nil {
				turn.Parts = append(turn.Parts, Part{Kind: PartToolResult, CallID: callID, Output: output})
			}
		} else {
			for i := range turn.Parts {
				if turn.Parts[i].Kind == PartText {
					turn.Parts[i].Kind = PartToolResult
					turn.Parts[i].CallID = callID
					turn.Parts[i].Output = turn.Parts[i].Text
					turn.Parts[i].Text = ""
				}
			}
		}
	}
	doc.Turns = append(doc.Turns, turn)
}

func decodeResponses(object map[string]json.RawMessage, doc *Document, report *LossReport) {
	if raw, ok := object["instructions"]; ok {
		var instructions string
		if json.Unmarshal(raw, &instructions) == nil && instructions != "" {
			doc.Turns = append(doc.Turns, CanonicalTurn{Role: "system", Parts: []Part{{Kind: PartText, Text: instructions}}})
		}
	}
	if raw, ok := object["input"]; ok {
		var inputString string
		if json.Unmarshal(raw, &inputString) == nil {
			doc.Turns = append(doc.Turns, CanonicalTurn{Role: "user", Parts: []Part{{Kind: PartText, Text: inputString}}})
		} else {
			var items []json.RawMessage
			if json.Unmarshal(raw, &items) != nil {
				report.Add("input", "invalid_input", "Responses input must be a string or array", true)
			} else {
				for i, item := range items {
					decodeResponsesItem(item, doc, report, i)
				}
			}
		}
	} else {
		report.Add("input", "missing_input", "Responses requests require input", true)
	}
	decodeTools(object["tools"], doc, report, "tools")
	decodeGeneration(object, doc, report)
	decodeResponsesText(object["text"], report)
	decodeResponsesTransport(object, doc, report)
	unsupportedTopLevel(object, report, map[string]bool{
		"model": true, "input": true, "instructions": true, "tools": true,
		"tool_choice": true, "temperature": true, "top_p": true,
		"max_output_tokens": true, "max_tokens": true, "max_completion_tokens": true, "stream": true,
		"reasoning": true, "text": true, "metadata": true, "parallel_tool_calls": true, "background": true,
		"store": true, "include": true, "prompt_cache_key": true,
		"client_metadata": true, "stream_options": true,
	})
	for _, key := range []string{"previous_response_id", "conversation", "context_management", "prompt", "truncation"} {
		if raw, ok := object[key]; ok && !isJSONNull(raw) {
			doc.Native = ensureNative(doc.Native, "openai-responses")
			doc.Native.Fields[key] = json.RawMessage(append([]byte(nil), raw...))
			report.Add(key, "provider_native_state", "Responses state requires a canonical context-ledger resolution before another provider", true)
		}
	}
	if raw, ok := object["store"]; ok && !isJSONNull(raw) {
		var store bool
		if json.Unmarshal(raw, &store) != nil || store {
			doc.Native = ensureNative(doc.Native, "openai-responses")
			doc.Native.Fields["store"] = json.RawMessage(append([]byte(nil), raw...))
			report.Add("store", "provider_native_state", "only store:false is inert when crossing provider boundaries", true)
		}
	}
	// background:false is the synchronous default and has no effect once the
	// request is sent to a different provider. background:true changes delivery
	// semantics and must remain an explicit capability loss.
	if raw, ok := object["background"]; ok && !isJSONNull(raw) {
		var background bool
		if json.Unmarshal(raw, &background) != nil || background {
			doc.Native = ensureNative(doc.Native, "openai-responses")
			doc.Native.Fields["background"] = json.RawMessage(append([]byte(nil), raw...))
			report.Add("background", "provider_native_state", "only background=false is portable across provider boundaries", true)
		}
	}
	if raw, ok := object["include"]; ok && !isJSONNull(raw) {
		var include []string
		if json.Unmarshal(raw, &include) != nil {
			report.Add("include", "invalid_include", "Responses include must be an array", true)
		} else {
			for _, field := range include {
				if field == "reasoning.encrypted_content" {
					// This requests optional OUTPUT, not encrypted input history.
					report.Add("include", "optional_output_unavailable", "Chat does not emit OpenAI encrypted reasoning", false)
				} else {
					report.Add("include", "unsupported_output_field", "requested output extension has no Chat mapping", true)
				}
			}
		}
	}
}

// Routing has already consumed these hints from the immutable original request.
// They are not model instructions or history, and must not leak local client
// identifiers to an unrelated provider. Report their omission without blocking.
func decodeResponsesTransport(object map[string]json.RawMessage, doc *Document, report *LossReport) {
	if raw := object["prompt_cache_key"]; len(raw) > 0 && !isJSONNull(raw) {
		var key string
		if json.Unmarshal(raw, &key) != nil {
			report.Add("prompt_cache_key", "invalid_cache_key", "cache key must be a string", true)
		} else {
			report.Add("prompt_cache_key", "local_transport_hint", "provider cache hint retained in original routing request", false)
		}
	}
	if raw := object["client_metadata"]; len(raw) > 0 && !isJSONNull(raw) {
		var metadata map[string]json.RawMessage
		if json.Unmarshal(raw, &metadata) != nil || metadata == nil {
			report.Add("client_metadata", "invalid_client_metadata", "client metadata must be an object", true)
		} else {
			report.Add("client_metadata", "local_transport_hint", "local client metadata retained in original routing request", false)
		}
	}
	if raw := object["stream_options"]; len(raw) > 0 && !isJSONNull(raw) {
		var options map[string]json.RawMessage
		if json.Unmarshal(raw, &options) != nil || options == nil {
			report.Add("stream_options", "invalid_stream_options", "stream options must be an object", true)
			return
		}
		for key, value := range options {
			var enabled bool
			if json.Unmarshal(value, &enabled) != nil || isJSONNull(value) {
				report.Add("stream_options."+key, "invalid_stream_option", "stream option must be boolean", true)
				continue
			}
			switch key {
			case "include_usage":
				doc.Generation.StreamIncludeUsage = &enabled
			case "include_obfuscation":
				report.Add("stream_options.include_obfuscation", "optional_output_unavailable", "Chat stream has no Responses padding field", false)
			default:
				report.Add("stream_options."+key, "unsupported_stream_option", "unknown stream option requires an explicit mapping", true)
			}
		}
	}
}

func decodeResponsesItem(raw json.RawMessage, doc *Document, report *LossReport, index int) {
	var item map[string]json.RawMessage
	if json.Unmarshal(raw, &item) != nil {
		report.Add(fmt.Sprintf("input[%d]", index), "invalid_input_item", "input item must be an object", true)
		return
	}
	var typ string
	_ = json.Unmarshal(item["type"], &typ)
	switch typ {
	case "agent_message", "web_search_call":
		decodeNativeHistory(raw, item, typ, doc, report, index)
	case "", "message":
		var role string
		_ = json.Unmarshal(item["role"], &role)
		if role == "" {
			role = "user"
		}
		turn := CanonicalTurn{Role: role}
		if rawContent, ok := item["content"]; ok {
			turn.Parts = parseContent(rawContent, report, fmt.Sprintf("input[%d].content", index))
		} else if rawText, ok := item["text"]; ok {
			var text string
			_ = json.Unmarshal(rawText, &text)
			turn.Parts = []Part{{Kind: PartText, Text: text}}
		}
		doc.Turns = append(doc.Turns, turn)
	case "function_call":
		var callID, name, arguments, namespace string
		_ = json.Unmarshal(item["call_id"], &callID)
		_ = json.Unmarshal(item["name"], &name)
		_ = json.Unmarshal(item["arguments"], &arguments)
		_ = json.Unmarshal(item["namespace"], &namespace)
		if name == "" {
			report.Add(fmt.Sprintf("input[%d].name", index), "missing_tool_name", "function call name is required", true)
			return
		}
		doc.Turns = append(doc.Turns, CanonicalTurn{Role: "assistant", Parts: []Part{{Kind: PartToolCall, CallID: callID, ToolName: name, Namespace: namespace, Arguments: arguments}}})
	case "function_call_output":
		var callID, output string
		var outputContent string
		_ = json.Unmarshal(item["call_id"], &callID)
		if json.Unmarshal(item["output"], &output) != nil {
			output = string(item["output"])
			if gjson.ParseBytes(item["output"]).IsArray() {
				outputContent = string(item["output"])
			}
		}
		doc.Turns = append(doc.Turns, CanonicalTurn{Role: "tool", Parts: []Part{{Kind: PartToolResult, CallID: callID, Output: output, OutputContent: outputContent}}})
	case "reasoning":
		var summary string
		if rawSummary, ok := item["summary"]; ok {
			if json.Unmarshal(rawSummary, &summary) != nil {
				summary = string(rawSummary)
			}
		}
		if encrypted, ok := item["encrypted_content"]; ok && len(encrypted) > 0 {
			report.Add(fmt.Sprintf("input[%d].encrypted_content", index), "encrypted_provider_state", "encrypted reasoning content cannot be shared across providers", true)
		}
		doc.Turns = append(doc.Turns, CanonicalTurn{Role: "assistant", Parts: []Part{{Kind: PartReasoning, Text: summary}}})
	default:
		report.Add(fmt.Sprintf("input[%d].type", index), "unsupported_input_item", "input item type is not portable across providers", true)
	}
}

func parseContent(raw json.RawMessage, report *LossReport, path string) []Part {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return []Part{{Kind: PartText, Text: text}}
	}
	var items []json.RawMessage
	if json.Unmarshal(raw, &items) != nil {
		report.Add(path, "invalid_content", "content must be a string or array", true)
		return nil
	}
	parts := make([]Part, 0, len(items))
	for i, rawPart := range items {
		var item map[string]json.RawMessage
		if json.Unmarshal(rawPart, &item) != nil {
			report.Add(fmt.Sprintf("%s[%d]", path, i), "invalid_content_part", "content part must be an object", true)
			continue
		}
		var typ string
		_ = json.Unmarshal(item["type"], &typ)
		switch typ {
		case "text", "input_text", "output_text":
			var value string
			_ = json.Unmarshal(item["text"], &value)
			parts = append(parts, Part{Kind: PartText, Text: value})
		case "image_url":
			var imageURL string
			if json.Unmarshal(item["image_url"], &imageURL) != nil {
				var imageObject map[string]json.RawMessage
				_ = json.Unmarshal(item["image_url"], &imageObject)
				_ = json.Unmarshal(imageObject["url"], &imageURL)
			}
			parts = append(parts, Part{Kind: PartImage, URL: imageURL})
		case "input_image":
			var url, ref string
			_ = json.Unmarshal(item["image_url"], &url)
			_ = json.Unmarshal(item["file_id"], &ref)
			parts = append(parts, Part{Kind: PartImage, URL: url, Ref: ref})
		case "file", "input_file":
			var url, ref, name string
			_ = json.Unmarshal(item["file_url"], &url)
			if ref == "" {
				_ = json.Unmarshal(item["file_id"], &ref)
			}
			_ = json.Unmarshal(item["filename"], &name)
			parts = append(parts, Part{Kind: PartFile, URL: url, Ref: ref, Name: name})
		default:
			report.Add(fmt.Sprintf("%s[%d].type", path, i), "unsupported_content_part", "content part type is not portable across providers", true)
		}
	}
	return parts
}

func decodeTools(raw json.RawMessage, doc *Document, report *LossReport, path string) {
	if len(raw) == 0 || isJSONNull(raw) {
		return
	}
	var tools []json.RawMessage
	if json.Unmarshal(raw, &tools) != nil {
		report.Add(path, "invalid_tools", "tools must be an array", true)
		return
	}
	for i, rawTool := range tools {
		var tool map[string]json.RawMessage
		if json.Unmarshal(rawTool, &tool) != nil {
			report.Add(fmt.Sprintf("%s[%d]", path, i), "invalid_tool", "tool must be an object", true)
			continue
		}
		var typ string
		_ = json.Unmarshal(tool["type"], &typ)
		if typ == "namespace" {
			var namespace, description string
			_ = json.Unmarshal(tool["name"], &namespace)
			_ = json.Unmarshal(tool["description"], &description)
			if strings.TrimSpace(namespace) == "" {
				report.Add(fmt.Sprintf("%s[%d].name", path, i), "missing_namespace", "namespace name is required", true)
				continue
			}
			start := len(doc.Tools)
			decodeTools(tool["tools"], doc, report, fmt.Sprintf("%s[%d].tools", path, i))
			for j := start; j < len(doc.Tools); j++ {
				if doc.Tools[j].Namespace != "" {
					report.Add(fmt.Sprintf("%s[%d].tools", path, i), "nested_namespace", "nested namespaces are not supported", true)
				}
				doc.Tools[j].Namespace = namespace
				doc.Tools[j].NamespaceDescription = description
			}
			continue
		}
		if typ == "custom" {
			var def ToolDefinition
			def.Type = "custom"
			def.RawDeclaration = append(json.RawMessage(nil), rawTool...)
			_ = json.Unmarshal(tool["name"], &def.Name)
			_ = json.Unmarshal(tool["description"], &def.Description)
			if def.Name == "" {
				report.Add(fmt.Sprintf("%s[%d].name", path, i), "missing_tool_name", "custom tool name is required", true)
				continue
			}
			// Chat destinations use the existing single-string custom adapter;
			// Responses destinations retain the complete native declaration.
			def.Parameters = map[string]any{"type": "object", "properties": map[string]any{"input": map[string]any{"type": "string"}}, "required": []string{"input"}, "additionalProperties": false}
			doc.Tools = append(doc.Tools, def)
			continue
		}
		if typ != "" && typ != "function" {
			report.Add(fmt.Sprintf("%s[%d].type", path, i), "unsupported_tool", "only function tools can be canonicalized", true)
			continue
		}
		var fn map[string]json.RawMessage
		if rawFn, ok := tool["function"]; ok {
			_ = json.Unmarshal(rawFn, &fn)
		} else {
			fn = tool
		}
		var def ToolDefinition
		_ = json.Unmarshal(fn["name"], &def.Name)
		_ = json.Unmarshal(fn["description"], &def.Description)
		if params, ok := fn["parameters"]; ok {
			_ = json.Unmarshal(params, &def.Parameters)
		}
		if def.Name == "" {
			report.Add(fmt.Sprintf("%s[%d].function.name", path, i), "missing_tool_name", "function tool name is required", true)
			continue
		}
		doc.Tools = append(doc.Tools, def)
	}
}

func decodeGeneration(object map[string]json.RawMessage, doc *Document, report *LossReport) {
	var generation = &doc.Generation
	decodeFloat(object["temperature"], &generation.Temperature)
	decodeFloat(object["top_p"], &generation.TopP)
	decodeInt(object["max_output_tokens"], &generation.MaxOutputTokens)
	decodeInt(object["max_tokens"], &generation.MaxTokens)
	_ = json.Unmarshal(object["stream"], &generation.Stream)
	if raw, ok := object["parallel_tool_calls"]; ok && !isJSONNull(raw) {
		var parallel bool
		if json.Unmarshal(raw, &parallel) == nil {
			generation.ParallelToolCalls = &parallel
		} else {
			report.Add("parallel_tool_calls", "invalid_parallel_tool_calls", "parallel_tool_calls must be a boolean", true)
		}
	}
	_ = json.Unmarshal(object["reasoning_effort"], &generation.ReasoningEffort)
	if raw, ok := object["reasoning"]; ok {
		var reasoning map[string]json.RawMessage
		if json.Unmarshal(raw, &reasoning) == nil {
			_ = json.Unmarshal(reasoning["effort"], &generation.ReasoningEffort)
			_ = json.Unmarshal(reasoning["summary"], &generation.ReasoningSummary)
		}
	}
	if raw, ok := object["tool_choice"]; ok {
		if json.Unmarshal(raw, &generation.ToolChoice) != nil {
			var choice map[string]json.RawMessage
			if json.Unmarshal(raw, &choice) == nil {
				_ = json.Unmarshal(choice["name"], &generation.ToolChoiceName)
				_ = json.Unmarshal(choice["namespace"], &generation.ToolChoiceNamespace)
				if fn, ok := choice["function"]; ok {
					var function map[string]json.RawMessage
					_ = json.Unmarshal(fn, &function)
					_ = json.Unmarshal(function["name"], &generation.ToolChoiceName)
				}
			}
		}
	}
	_ = json.Unmarshal(object["metadata"], &doc.Metadata)
	_ = report // retain a stable signature for provider extensions
}

// decodeResponsesText validates the small subset of Responses text controls
// that is inert at a Chat boundary. Plain text output is the Chat default and
// can be omitted; structured formats and extra controls must fail explicitly
// instead of being silently converted to a different meaning.
func decodeResponsesText(raw json.RawMessage, report *LossReport) {
	if len(raw) == 0 || isJSONNull(raw) {
		return
	}
	var text map[string]json.RawMessage
	if json.Unmarshal(raw, &text) != nil || text == nil {
		report.Add("text", "invalid_text", "Responses text must be an object", true)
		return
	}
	for key, value := range text {
		if key != "format" || isJSONNull(value) {
			if key != "format" && !isJSONNull(value) {
				report.Add("text."+key, "unsupported_text_control", "Responses text control cannot be shared across providers", true)
			}
			continue
		}
		var format map[string]json.RawMessage
		if json.Unmarshal(value, &format) != nil || format == nil {
			report.Add("text.format", "invalid_text_format", "Responses text.format must be an object", true)
			continue
		}
		var typ string
		if rawType, ok := format["type"]; ok {
			_ = json.Unmarshal(rawType, &typ)
		}
		if typ != "text" {
			report.Add("text.format.type", "unsupported_text_format", "only plain text output format is portable across providers", true)
			continue
		}
		for formatKey, formatValue := range format {
			if formatKey != "type" && !isJSONNull(formatValue) {
				report.Add("text.format."+formatKey, "unsupported_text_format", "text format extension cannot be shared across providers", true)
			}
		}
	}
}

func unsupportedTopLevel(object map[string]json.RawMessage, report *LossReport, known map[string]bool) {
	for key := range object {
		if known[key] {
			continue
		}
		// Unknown extensions may carry provider state. Keep them visible to the
		// caller so they are never silently forwarded to a different vendor.
		report.Add(key, "unknown_provider_field", "unknown provider field requires an explicit adapter", true)
	}
}

func ensureNative(native *NativeState, provider string) *NativeState {
	if native != nil {
		return native
	}
	return &NativeState{Provider: provider, Fields: map[string]any{}}
}

func isJSONNull(raw json.RawMessage) bool { return bytes.Equal(bytes.TrimSpace(raw), []byte("null")) }

func decodeFloat(raw json.RawMessage, dst **float64) {
	if len(raw) == 0 || isJSONNull(raw) {
		return
	}
	var value float64
	if json.Unmarshal(raw, &value) == nil {
		*dst = &value
	}
}

func decodeInt(raw json.RawMessage, dst **int) {
	if len(raw) == 0 || isJSONNull(raw) {
		return
	}
	var value int
	if json.Unmarshal(raw, &value) == nil {
		*dst = &value
	}
}

// Encode renders a Document for a provider's wire profile.  Every fatal loss
// is returned with the JSON so a caller can record the attempted step while
// selecting the next layer.
func Encode(doc Document, profile ProviderProfile) ([]byte, LossReport, error) {
	var report LossReport
	if doc.Native != nil && len(doc.Native.Fields) > 0 {
		report.Add("native", "provider_native_state", "provider-native state must be resolved by the canonical ledger before encoding", true)
	}
	var body any
	switch profile.Format {
	case FormatChat:
		body = encodeChat(doc, profile, &report)
	case FormatResponses:
		body = encodeResponses(doc, profile, &report)
	default:
		return nil, report, fmt.Errorf("unsupported canonical output format %q", profile.Format)
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		return nil, report, fmt.Errorf("encode canonical request: %w", err)
	}
	if err := report.Error(); err != nil {
		return encoded, report, err
	}
	return encoded, report, nil
}

func encodeChat(doc Document, profile ProviderProfile, report *LossReport) map[string]any {
	body := map[string]any{"model": doc.Model, "messages": encodeChatMessages(doc, profile, report)}
	if len(doc.Tools) > 0 {
		if !profile.SupportsTools {
			report.Add("tools", "unsupported_tools", "target provider does not support tools", true)
		} else {
			body["tools"] = encodeTools(doc.Tools)
		}
	}
	addGeneration(body, doc.Generation, false)
	if doc.Generation.Stream && doc.Generation.StreamIncludeUsage != nil {
		body["stream_options"] = map[string]any{"include_usage": *doc.Generation.StreamIncludeUsage}
	}
	if doc.Metadata != nil {
		body["metadata"] = doc.Metadata
	}
	return body
}

func encodeChatMessages(doc Document, profile ProviderProfile, report *LossReport) []any {
	messages := make([]any, 0, len(doc.Turns))
	var attachments []any
	for i, turn := range doc.Turns {
		if turn.Role != "tool" && len(attachments) > 0 {
			messages = append(messages, attachments...)
			attachments = nil
		}
		message := map[string]any{"role": turn.Role}
		if turn.Name != "" {
			message["name"] = turn.Name
		}
		var textParts []Part
		var calls []map[string]any
		var toolResult *Part
		for _, part := range turn.Parts {
			switch part.Kind {
			case PartText, PartSummary, PartReasoning:
				textParts = append(textParts, part)
			case PartImage:
				if !profile.SupportsImages {
					report.Add(fmt.Sprintf("turns[%d]", i), "unsupported_image", "target provider does not support images", true)
				}
			case PartFile:
				if !profile.SupportsFiles {
					report.Add(fmt.Sprintf("turns[%d]", i), "unsupported_file", "Chat target provider does not support portable file references", true)
				}
			case PartToolCall:
				if !profile.SupportsTools {
					report.Add(fmt.Sprintf("turns[%d]", i), "unsupported_tool", "target provider does not support tools", true)
				} else {
					calls = append(calls, map[string]any{"id": part.CallID, "type": "function", "function": map[string]any{"name": qualifiedToolName(part.Namespace, part.ToolName), "arguments": part.Arguments}})
				}
			case PartToolResult:
				copy := part
				toolResult = &copy
			}
		}
		if toolResult != nil {
			message["role"] = "tool"
			message["tool_call_id"] = toolResult.CallID
			message["content"] = toolResult.Output
			if len(toolResult.OutputContent) > 0 {
				text, attachment := responses.ToolOutputWithImages(gjson.Parse(toolResult.OutputContent), toolResult.CallID)
				message["content"] = text
				if len(attachment) > 0 {
					if !profile.SupportsImages {
						report.Add(fmt.Sprintf("turns[%d].output", i), "unsupported_image", "target provider does not support tool-result images", true)
					}
					attachments = append(attachments, json.RawMessage(attachment))
				}
			}
		} else if len(calls) > 0 {
			message["tool_calls"] = calls
			if len(textParts) > 0 {
				message["content"] = textFromParts(textParts)
			}
		} else if len(textParts) > 0 {
			message["content"] = encodeChatContent(textParts, profile, report, i)
		} else {
			message["content"] = ""
		}
		messages = append(messages, message)
	}
	messages = append(messages, attachments...)
	return messages
}

func encodeChatContent(parts []Part, profile ProviderProfile, report *LossReport, index int) any {
	if len(parts) == 1 && parts[0].Kind == PartText {
		return parts[0].Text
	}
	content := make([]map[string]any, 0, len(parts))
	for _, part := range parts {
		switch part.Kind {
		case PartText, PartSummary, PartReasoning:
			content = append(content, map[string]any{"type": "text", "text": part.Text})
		case PartImage:
			if part.URL == "" && part.Ref == "" {
				report.Add(fmt.Sprintf("turns[%d]", index), "missing_image_reference", "image requires a URL or reference", true)
			} else if part.URL != "" {
				content = append(content, map[string]any{"type": "image_url", "image_url": map[string]any{"url": part.URL}})
			} else {
				report.Add(fmt.Sprintf("turns[%d]", index), "unsupported_image_reference", "Chat cannot port an opaque image reference", true)
			}
		case PartFile:
			report.Add(fmt.Sprintf("turns[%d]", index), "unsupported_file", "Chat file references require a provider-specific adapter", true)
		}
	}
	return content
}

func encodeResponses(doc Document, profile ProviderProfile, report *LossReport) map[string]any {
	body := map[string]any{"model": doc.Model, "input": encodeResponsesInput(doc, profile, report)}
	var instructions []string
	for _, turn := range doc.Turns {
		if turn.Role == "system" {
			instructions = append(instructions, textFromParts(turn.Parts))
		}
	}
	if len(instructions) > 0 {
		body["instructions"] = joinLines(instructions)
	}
	if len(doc.Tools) > 0 {
		if !profile.SupportsTools {
			report.Add("tools", "unsupported_tools", "target provider does not support tools", true)
		} else {
			body["tools"] = encodeResponsesTools(doc.Tools)
		}
	}
	addGeneration(body, doc.Generation, true)
	if doc.Metadata != nil {
		body["metadata"] = doc.Metadata
	}
	return body
}

func encodeResponsesInput(doc Document, profile ProviderProfile, report *LossReport) []any {
	items := make([]any, 0, len(doc.Turns))
	for i, turn := range doc.Turns {
		if turn.Role == "system" {
			continue
		}
		var textParts []Part
		for _, part := range turn.Parts {
			switch part.Kind {
			case PartToolCall:
				item := map[string]any{"type": "function_call", "call_id": part.CallID, "name": part.ToolName, "arguments": part.Arguments}
				if part.Namespace != "" {
					item["namespace"] = part.Namespace
				}
				items = append(items, item)
			case PartToolResult:
				var output any = part.Output
				if len(part.OutputContent) > 0 {
					output = json.RawMessage(part.OutputContent)
				}
				items = append(items, map[string]any{"type": "function_call_output", "call_id": part.CallID, "output": output})
			case PartText, PartSummary:
				textParts = append(textParts, part)
			case PartReasoning:
				if profile.SupportsReasoning {
					items = append(items, map[string]any{"type": "reasoning", "summary": part.Text})
				} else {
					report.Add(fmt.Sprintf("turns[%d]", i), "unsupported_reasoning", "target provider does not support reasoning summaries", true)
				}
			case PartImage:
				if !profile.SupportsImages {
					report.Add(fmt.Sprintf("turns[%d]", i), "unsupported_image", "target provider does not support images", true)
				} else {
					if part.URL == "" && part.Ref == "" {
						report.Add(fmt.Sprintf("turns[%d]", i), "missing_image_reference", "image requires a URL or reference", true)
					} else {
						item := map[string]any{"type": "input_image"}
						if part.URL != "" {
							item["image_url"] = part.URL
						} else {
							item["file_id"] = part.Ref
						}
						items = append(items, map[string]any{"type": "message", "role": turn.Role, "content": []any{item}})
					}
				}
			case PartFile:
				if !profile.SupportsFiles {
					report.Add(fmt.Sprintf("turns[%d]", i), "unsupported_file", "target provider does not support files", true)
				} else {
					item := map[string]any{"type": "input_file", "file_id": part.Ref}
					if part.URL != "" {
						item["file_url"] = part.URL
					}
					items = append(items, map[string]any{"type": "message", "role": turn.Role, "content": []any{item}})
				}
			}
		}
		if len(textParts) > 0 {
			items = append(items, map[string]any{"type": "message", "role": turn.Role, "content": textFromParts(textParts)})
		}
	}
	return items
}

func encodeTools(tools []ToolDefinition) []any {
	encoded := make([]any, 0, len(tools))
	for _, tool := range tools {
		description := tool.Description
		if tool.NamespaceDescription != "" {
			description = tool.NamespaceDescription + "\n\n" + description
		}
		encoded = append(encoded, map[string]any{"type": "function", "function": map[string]any{"name": qualifiedToolName(tool.Namespace, tool.Name), "description": description, "parameters": tool.Parameters}})
	}
	return encoded
}

func encodeResponsesTools(tools []ToolDefinition) []any {
	encoded := make([]any, 0, len(tools))
	namespaces := make(map[string]map[string]any)
	for _, tool := range tools {
		var item any = map[string]any{
			"type": "function", "name": tool.Name, "description": tool.Description,
			"parameters": tool.Parameters,
		}
		if tool.Type == "custom" && len(tool.RawDeclaration) > 0 {
			item = tool.RawDeclaration
		}
		if tool.Namespace == "" {
			encoded = append(encoded, item)
			continue
		}
		group := namespaces[tool.Namespace]
		if group == nil {
			group = map[string]any{"type": "namespace", "name": tool.Namespace, "tools": []any{}}
			if tool.NamespaceDescription != "" {
				group["description"] = tool.NamespaceDescription
			}
			namespaces[tool.Namespace] = group
			encoded = append(encoded, group)
		}
		group["tools"] = append(group["tools"].([]any), item)
	}
	return encoded
}

func addGeneration(body map[string]any, generation Generation, responses bool) {
	if generation.Temperature != nil {
		body["temperature"] = *generation.Temperature
	}
	if generation.TopP != nil {
		body["top_p"] = *generation.TopP
	}
	if generation.Stream {
		body["stream"] = true
	}
	if generation.ParallelToolCalls != nil {
		body["parallel_tool_calls"] = *generation.ParallelToolCalls
	}
	if generation.MaxOutputTokens != nil {
		if responses {
			body["max_output_tokens"] = *generation.MaxOutputTokens
		} else {
			body["max_tokens"] = *generation.MaxOutputTokens
		}
	}
	if generation.MaxTokens != nil {
		body["max_tokens"] = *generation.MaxTokens
	}
	if generation.ReasoningEffort != "" {
		if responses {
			body["reasoning"] = map[string]any{"effort": generation.ReasoningEffort}
		} else {
			body["reasoning_effort"] = generation.ReasoningEffort
		}
	}
	if generation.ToolChoice != "" {
		body["tool_choice"] = generation.ToolChoice
	} else if generation.ToolChoiceName != "" {
		if responses {
			choice := map[string]any{"type": "function", "name": generation.ToolChoiceName}
			if generation.ToolChoiceNamespace != "" {
				choice["namespace"] = generation.ToolChoiceNamespace
			}
			body["tool_choice"] = choice
		} else {
			body["tool_choice"] = map[string]any{"type": "function", "function": map[string]any{"name": qualifiedToolName(generation.ToolChoiceNamespace, generation.ToolChoiceName)}}
		}
	}
}

func qualifiedToolName(namespace, name string) string {
	if namespace == "" || name == "" || strings.HasPrefix(name, "mcp__") {
		return name
	}
	prefix := strings.TrimSuffix(namespace, "__") + "__"
	if strings.HasPrefix(name, prefix) {
		return name
	}
	return prefix + name
}

func textFromParts(parts []Part) string {
	var out string
	for i, part := range parts {
		if i > 0 && out != "" {
			out += "\n"
		}
		out += part.Text
	}
	return out
}

func joinLines(lines []string) string {
	var out bytes.Buffer
	for i, line := range lines {
		if i > 0 {
			out.WriteByte('\n')
		}
		out.WriteString(line)
	}
	return out.String()
}
