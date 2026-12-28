package responses

import (
	"bytes"
	"context"
	"fmt"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const chatResponsesMaxBytes = 50 << 20

// The underlying formatter owns text/reasoning ordering. This boundary holds
// tool events until a real provider terminal marker confirms every choice.
// Nil input means transport EOF, never a synthesized successful DONE.
type chatResponsesGuard struct {
	legacy     any
	sequence   int
	bytes      int
	id         string
	terminal   bool
	choices    map[int]string
	callIDs    map[string]string
	toolChunks [][]byte
	last       []byte
	usage      []byte
}

func responsesSSEData(raw []byte) ([]byte, string) {
	if bytes.HasPrefix(bytes.TrimSpace(raw), []byte("{")) {
		return bytes.TrimSpace(raw), ""
	}
	var data []string
	event := ""
	for _, line := range strings.Split(strings.ReplaceAll(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\r", "\n"), "\n") {
		if strings.HasPrefix(line, "data:") {
			data = append(data, strings.TrimPrefix(line[5:], " "))
		} else if strings.HasPrefix(line, "event:") {
			event = strings.TrimSpace(line[6:])
		}
	}
	return []byte(strings.Join(data, "\n")), event
}

func preserveResponsesSSE(raw []byte) []byte {
	if bytes.HasPrefix(bytes.TrimSpace(raw), []byte("{")) {
		return append(append([]byte("data: "), raw...), '\n', '\n')
	}
	if bytes.HasSuffix(raw, []byte("\n\n")) || bytes.HasSuffix(raw, []byte("\r\n\r\n")) || bytes.HasSuffix(raw, []byte("\r\r")) {
		return bytes.Clone(raw)
	}
	return append(bytes.TrimRight(raw, "\r\n"), '\n', '\n')
}

func (st *chatResponsesGuard) emit(payload []byte) []byte {
	st.sequence++
	payload, _ = sjson.SetBytes(payload, "sequence_number", st.sequence)
	return emitRespEvent(gjson.GetBytes(payload, "type").String(), payload)
}

func chatResponsesFailure(id, code, message string, upstream []byte) []byte {
	response := []byte(`{"id":"","object":"response","status":"failed","output":[],"error":{"code":"","message":""},"incomplete_details":null}`)
	response, _ = sjson.SetBytes(response, "id", id)
	response, _ = sjson.SetBytes(response, "error.code", code)
	response, _ = sjson.SetBytes(response, "error.message", message)
	if gjson.ValidBytes(upstream) {
		response, _ = sjson.SetRawBytes(response, "upstream", upstream)
		if providerError := gjson.GetBytes(upstream, "error"); providerError.Exists() && providerError.Type != gjson.Null {
			response, _ = sjson.SetRawBytes(response, "error", []byte(providerError.Raw))
		}
	}
	return response
}

func (st *chatResponsesGuard) fail(code, message string, upstream []byte) [][]byte {
	st.terminal = true
	st.toolChunks = nil
	event := []byte(`{"type":"response.failed"}`)
	event, _ = sjson.SetRawBytes(event, "response", chatResponsesFailure(st.id, code, message, upstream))
	return [][]byte{st.emit(event)}
}

func chatFinishStatus(reasons map[int]string) (string, string, bool) {
	if len(reasons) == 0 {
		return "", "", false
	}
	status, reason := "completed", ""
	for _, finish := range reasons {
		switch finish {
		case "stop", "tool_calls":
		case "length":
			status, reason = "incomplete", "max_output_tokens"
		case "content_filter":
			status, reason = "incomplete", "content_filter"
		default:
			return "", "", false
		}
	}
	return status, reason, true
}

func validateResponsesFunctions(response []byte) string {
	seen := make(map[string]bool)
	for _, item := range gjson.GetBytes(response, "output").Array() {
		if item.Get("type").String() != "function_call" {
			continue
		}
		id := item.Get("call_id").String()
		arguments := item.Get("arguments")
		if id == "" || seen[id] || item.Get("name").String() == "" || arguments.Type != gjson.String || !gjson.Valid(arguments.String()) {
			return "Upstream returned an incomplete, duplicate or invalid function call"
		}
		seen[id] = true
	}
	return ""
}

// A completed provider tool is still staged here, before any executable event
// reaches the consumer. Preserve the caller's or physical request's prohibition
// and let the configured pool decide whether another destination is permitted.
func responsesToolChoiceNoneViolated(response, original, request []byte) bool {
	if gjson.GetBytes(original, "tool_choice").String() != "none" && gjson.GetBytes(request, "tool_choice").String() != "none" {
		return false
	}
	for _, item := range gjson.GetBytes(response, "output").Array() {
		if kind := item.Get("type").String(); kind == "function_call" || kind == "custom_tool_call" {
			return true
		}
	}
	return false
}

// Check the actual terminal result against the immutable caller selection.
// Missing capability observations do not gate sending; an optional declaration
// is not a requirement, and an incomplete provider result stays incomplete.
func responsesToolChoiceProblem(response, original, request []byte) string {
	if responsesToolChoiceNoneViolated(response, original, request) {
		return "Upstream returned tools despite tool_choice=none"
	}
	choice := gjson.GetBytes(original, "tool_choice")
	if !choice.Exists() {
		choice = gjson.GetBytes(request, "tool_choice")
	}
	kind := choice.Get("type").String()
	required := choice.String() == "required"
	switch kind {
	case "function", "custom", "image_generation", "web_search", "web_search_preview", "web_search_preview_2025_03_11":
		required = true
	}
	if !required {
		return ""
	}
	// The existing hosted-search adapter selects a caller-supplied function.
	// Use that actual wire selection; never invent a hosted result from text.
	if kind == "web_search" || kind == "web_search_preview" || kind == "web_search_preview_2025_03_11" {
		wire := gjson.GetBytes(request, "tool_choice")
		if wire.Get("type").String() == "function" {
			choice, kind = wire, "function"
		}
	}
	name := choice.Get("name").String()
	if name == "" {
		name = choice.Get("function.name").String()
	}
	for _, item := range gjson.GetBytes(response, "output").Array() {
		actual := item.Get("type").String()
		if choice.String() == "required" && (actual == "function_call" || actual == "custom_tool_call") {
			return ""
		}
		if (kind == "function" || kind == "custom") && (actual == "function_call" || actual == "custom_tool_call") && name != "" && item.Get("name").String() == name && item.Get("namespace").String() == choice.Get("namespace").String() {
			return ""
		}
		if kind != "function" && kind != "custom" && actual == kind+"_call" {
			return ""
		}
	}
	return "Upstream completed without the required tool call"
}

func applyChatTerminalStatus(response []byte, status, reason string) []byte {
	response, _ = sjson.SetBytes(response, "status", status)
	if reason != "" {
		response, _ = sjson.SetBytes(response, "incomplete_details.reason", reason)
	}
	for index, item := range gjson.GetBytes(response, "output").Array() {
		if item.Get("status").Exists() {
			response, _ = sjson.SetBytes(response, fmt.Sprintf("output.%d.status", index), status)
		}
	}
	return response
}

func copyChatResponseMetadata(response, upstream, usage []byte) []byte {
	root := gjson.ParseBytes(upstream)
	root.ForEach(func(key, value gjson.Result) bool {
		switch key.String() {
		case "choices", "object", "created", "usage", "status", "error", "output", "incomplete_details":
		default:
			response, _ = sjson.SetRawBytes(response, key.String(), []byte(value.Raw))
		}
		return true
	})
	if len(usage) > 0 {
		gjson.ParseBytes(usage).ForEach(func(key, value gjson.Result) bool {
			name := key.String()
			switch name {
			case "prompt_tokens":
				name = "input_tokens"
			case "completion_tokens":
				name = "output_tokens"
			case "prompt_tokens_details":
				name = "input_tokens_details"
			case "completion_tokens_details":
				name = "output_tokens_details"
			}
			response, _ = sjson.SetRawBytes(response, "usage."+name, []byte(value.Raw))
			return true
		})
	}
	// Responses consumers require a numeric cache count when usage is present.
	// Zero is a wire compatibility default, not evidence of an observed cache
	// miss: keep the upstream provenance and explicitly retain unknown state.
	if gjson.GetBytes(response, "usage").IsObject() {
		cached := gjson.GetBytes(response, "usage.input_tokens_details.cached_tokens")
		if !cached.Exists() || cached.Type == gjson.Null {
			response, _ = sjson.SetBytes(response, "usage.input_tokens_details.cached_tokens", 0)
			if !gjson.GetBytes(response, "usage.cache_tokens_unknown").Exists() {
				response, _ = sjson.SetBytes(response, "usage.cache_tokens_unknown", true)
			}
		}
	}
	return response
}

func ConvertOpenAIChatCompletionsResponseToOpenAIResponses(ctx context.Context, model string, original, request, raw []byte, param *any) [][]byte {
	if *param == nil {
		*param = &chatResponsesGuard{choices: make(map[int]string), callIDs: make(map[string]string)}
	}
	st := (*param).(*chatResponsesGuard)
	if st.terminal {
		return nil
	}
	if raw == nil {
		return st.fail("upstream_stream_incomplete", "Upstream stream ended without a terminal [DONE] marker", st.last)
	}
	st.bytes += len(raw)
	if st.bytes > chatResponsesMaxBytes {
		return st.fail("upstream_invalid_response", "Upstream response exceeds the translation limit", nil)
	}
	data, eventName := responsesSSEData(raw)
	if len(bytes.TrimSpace(data)) == 0 {
		return [][]byte{preserveResponsesSSE(raw)}
	}
	if bytes.Equal(bytes.TrimSpace(data), []byte("[DONE]")) {
		status, reason, valid := chatFinishStatus(st.choices)
		if !valid {
			return st.fail("upstream_stream_incomplete", "Upstream DONE did not finish every completion choice", st.last)
		}
		terminal := convertOpenAIChatCompletionsResponseToOpenAIResponses(ctx, model, original, request, []byte("data: [DONE]"), &st.legacy)
		if len(terminal) != 1 {
			return st.fail("upstream_stream_incomplete", "Upstream has no completed Chat choice", st.last)
		}
		payload, _ := responsesSSEData(terminal[0])
		response := []byte(gjson.GetBytes(payload, "response").Raw)
		response = copyChatResponseMetadata(response, st.last, st.usage)
		response = applyChatTerminalStatus(response, status, reason)
		if status == "completed" {
			if problem := validateResponsesFunctions(response); problem != "" {
				return st.fail("invalid_tool_call", problem, st.last)
			}
			if problem := responsesToolChoiceProblem(response, original, request); problem != "" {
				events := st.fail("upstream_tool_choice_violation", problem, st.last)
				// A rejected tool still consumed the provider's reported tokens.
				// Keep actual usage; never manufacture a zero-cost failure.
				if usage := gjson.GetBytes(response, "usage"); usage.IsObject() {
					payload, _ := responsesSSEData(events[0])
					payload, _ = sjson.SetRawBytes(payload, "response.usage", []byte(usage.Raw))
					events[0] = emitRespEvent("response.failed", payload)
				}
				return events
			}
			var problem string
			response, problem = restoreResponsesCustomCalls(response, pickRequestJSON(original, request))
			if problem != "" {
				return st.fail("invalid_tool_call", problem, st.last)
			}
		}
		var output [][]byte
		if status == "completed" {
			// Names and arguments can be fragmented and interleaved. Emit one
			// canonical lifecycle per validated call, not an early done followed
			// by later deltas from another unfinished choice.
			for index, item := range gjson.GetBytes(response, "output").Array() {
				custom := item.Get("type").String() == "custom_tool_call"
				if item.Get("type").String() != "function_call" && !custom {
					continue
				}
				argumentField, deltaKind, doneKind := "arguments", "response.function_call_arguments.delta", "response.function_call_arguments.done"
				if custom {
					argumentField, deltaKind, doneKind = "input", "response.custom_tool_call_input.delta", "response.custom_tool_call_input.done"
				}
				for _, kind := range []string{"response.output_item.added", deltaKind, doneKind, "response.output_item.done"} {
					pending := []byte(`{"type":"","output_index":0}`)
					pending, _ = sjson.SetBytes(pending, "type", kind)
					pending, _ = sjson.SetBytes(pending, "output_index", index)
					if kind == "response.output_item.added" || kind == "response.output_item.done" {
						value := []byte(item.Raw)
						if kind == "response.output_item.added" {
							value, _ = sjson.SetBytes(value, argumentField, "")
							value, _ = sjson.SetBytes(value, "status", "in_progress")
						}
						pending, _ = sjson.SetRawBytes(pending, "item", value)
					} else {
						pending, _ = sjson.SetBytes(pending, "item_id", item.Get("id").String())
						field := argumentField
						if kind == deltaKind {
							field = "delta"
						}
						pending, _ = sjson.SetBytes(pending, field, item.Get(argumentField).String())
						pending, _ = sjson.SetBytes(pending, "name", item.Get("name").String())
					}
					output = append(output, st.emit(pending))
				}
			}
		}
		if len(st.toolChunks) > 0 {
			payload, _ = sjson.SetRawBytes(payload, "upstream_tool_chunks", append(append([]byte("["), bytes.Join(st.toolChunks, []byte(","))...), ']'))
		}
		payload, _ = sjson.SetBytes(payload, "type", "response."+status)
		payload, _ = sjson.SetRawBytes(payload, "response", response)
		output = append(output, st.emit(payload))
		st.terminal, st.toolChunks = true, nil
		return output
	}
	if !gjson.ValidBytes(data) {
		return append([][]byte{preserveResponsesSSE(raw)}, st.fail("upstream_invalid_response", "Upstream sent invalid SSE JSON", nil)...)
	}
	root := gjson.ParseBytes(data)
	if st.id == "" && chatResponsesRoleBootstrap(root) {
		// A role-only prelude carries no model output or executable work. Some
		// compatible relays assign it a provisional ID before the model starts.
		// Preserve the event as provenance, without creating a response under
		// that provisional identity. Once meaningful output arrives, the usual
		// strict response and tool identity checks apply unchanged.
		payload := []byte(`{"type":"response.upstream_event"}`)
		payload, _ = sjson.SetRawBytes(payload, "upstream", data)
		payload, _ = sjson.SetBytes(payload, "upstream_sse", string(raw))
		return [][]byte{st.emit(payload)}
	}
	if id := root.Get("id").String(); id != "" {
		if st.id != "" && id != st.id {
			return st.fail("upstream_invalid_response", "Upstream response ID changed during streaming", data)
		}
		st.id = id
	}
	kind := root.Get("type").String()
	if kind == "" {
		kind = eventName
	}
	if eventName == "response.failed" || eventName == "response.incomplete" || eventName == "response.completed" {
		kind = eventName
	}
	if kind == "response.failed" || kind == "response.incomplete" || kind == "response.completed" {
		st.terminal, st.toolChunks = true, nil
		return [][]byte{preserveResponsesSSE(raw)}
	}
	if providerError := root.Get("error"); providerError.Exists() && providerError.Type != gjson.Null || kind == "error" || kind == "response.error" || eventName == "error" || eventName == "response.error" {
		failure := st.fail("upstream_error", "Upstream stream failed", data)
		if !providerError.Exists() || providerError.Type == gjson.Null {
			payload, _ := responsesSSEData(failure[0])
			payload, _ = sjson.SetRawBytes(payload, "response.error", data)
			failure[0] = emitRespEvent("response.failed", payload)
		}
		return append([][]byte{preserveResponsesSSE(raw)}, failure...)
	}
	if !root.Get("choices").IsArray() {
		return [][]byte{preserveResponsesSSE(raw)}
	}
	seenChoices := make(map[int]bool)
	contentPresent := false
	for _, choice := range root.Get("choices").Array() {
		for _, field := range []string{"content", "reasoning_content", "reasoning"} {
			contentPresent = contentPresent || choice.Get("delta."+field).Exists()
		}
		index := int(choice.Get("index").Int())
		if index < 0 || choice.Get("index").Type != gjson.Number || choice.Get("index").Float() != float64(index) || seenChoices[index] {
			return st.fail("upstream_invalid_response", "Upstream returned an invalid or duplicate choice index", data)
		}
		seenChoices[index] = true
		if previous := st.choices[index]; previous != "" {
			return st.fail("upstream_invalid_response", "Upstream sent data after a choice finished", data)
		}
		st.choices[index] = choice.Get("finish_reason").String()
		if finish := st.choices[index]; finish != "" {
			if _, _, valid := chatFinishStatus(map[int]string{index: finish}); !valid {
				return st.fail("upstream_invalid_response", "Upstream returned an unsupported finish_reason", data)
			}
		}
		for _, tool := range choice.Get("delta.tool_calls").Array() {
			toolIndex := tool.Get("index")
			if toolIndex.Type != gjson.Number || toolIndex.Int() < 0 || toolIndex.Float() != float64(toolIndex.Int()) {
				return st.fail("invalid_tool_call", "Upstream returned an invalid tool index", data)
			}
			for _, field := range []string{"id", "function.name", "function.arguments"} {
				if value := tool.Get(field); value.Exists() && value.Type != gjson.Null && value.Type != gjson.String {
					return st.fail("invalid_tool_call", "Upstream returned a non-string tool field", data)
				}
			}
			if kind := tool.Get("type"); kind.Exists() && kind.Type != gjson.Null && kind.String() != "function" {
				return st.fail("invalid_tool_call", "Upstream returned an unsupported tool type", data)
			}
			key := fmt.Sprintf("%d:%d", index, tool.Get("index").Int())
			if id := tool.Get("id").String(); id != "" {
				if previous := st.callIDs[key]; previous != "" && previous != id {
					return st.fail("invalid_tool_call", "Upstream tool call ID changed during streaming", data)
				}
				st.callIDs[key] = id
			}
		}
	}
	if usage := root.Get("usage"); usage.IsObject() {
		st.usage = []byte(usage.Raw)
	}
	st.last = bytes.Clone(data)
	legacyData := data
	// Some Chat-compatible upstreams label tool delta/usage chunks "response"
	// while keeping the complete Chat choices/delta schema. The validation
	// above has already checked those choices and tool fields. Adapt only the
	// parser copy: upstream provenance below retains the exact original bytes.
	// A real Responses event has type/output/status and is never coerced here.
	if root.Get("object").String() == "response" && !root.Get("type").Exists() && !root.Get("output").Exists() && !root.Get("status").Exists() {
		if adapted, err := sjson.SetBytes(data, "object", "chat.completion.chunk"); err == nil {
			legacyData = adapted
		}
	}
	converted := convertOpenAIChatCompletionsResponseToOpenAIResponses(ctx, model, original, request, legacyData, &st.legacy)
	var output [][]byte
	toolChunkRetained := false
	for index, frame := range converted {
		payload, _ := responsesSSEData(frame)
		// Retain the provider chunk including extension fields and numeric lexemes.
		if index == 0 {
			payload, _ = sjson.SetRawBytes(payload, "upstream", data)
			payload, _ = sjson.SetBytes(payload, "upstream_sse", string(raw))
		}
		if strings.HasPrefix(gjson.GetBytes(payload, "type").String(), "response.function_call_arguments.") || gjson.GetBytes(payload, "item.type").String() == "function_call" {
			if !toolChunkRetained {
				st.toolChunks = append(st.toolChunks, bytes.Clone(data))
				toolChunkRetained = true
			}
		} else {
			output = append(output, st.emit(payload))
		}
	}
	if len(converted) == 0 && (!root.Get("usage").IsObject() || contentPresent) {
		// Keep unrecognized chunk content without presenting a Chat frame as
		// a Responses event, even if usage accompanies it. It is informational,
		// never an executable output.
		payload := []byte(`{"type":"response.upstream_event"}`)
		payload, _ = sjson.SetRawBytes(payload, "upstream", data)
		payload, _ = sjson.SetBytes(payload, "upstream_sse", string(raw))
		output = append(output, st.emit(payload))
	}
	return output
}

func chatResponsesRoleBootstrap(root gjson.Result) bool {
	if root.Get("object").String() != "chat.completion.chunk" || root.Get("type").Exists() || root.Get("error").Exists() || root.Get("usage").Exists() {
		return false
	}
	choices := root.Get("choices")
	if !choices.IsArray() || len(choices.Array()) != 1 {
		return false
	}
	choice := choices.Array()[0]
	index := choice.Get("index")
	if index.Type != gjson.Number || index.Float() != 0 || choice.Get("finish_reason").Type != gjson.Null {
		return false
	}
	delta := choice.Get("delta")
	return delta.IsObject() && len(delta.Map()) == 1 && delta.Get("role").String() == "assistant"
}

func ConvertOpenAIChatCompletionsResponseToOpenAIResponsesNonStream(ctx context.Context, model string, original, request, raw []byte, param *any) []byte {
	root := gjson.ParseBytes(raw)
	if !gjson.ValidBytes(raw) || !root.IsObject() {
		return chatResponsesFailure("", "upstream_invalid_response", "Upstream did not return a JSON completion", raw)
	}
	if root.Get("object").String() == "response" && !root.Get("choices").IsArray() {
		return bytes.Clone(raw)
	}
	if providerError := root.Get("error"); providerError.Exists() && providerError.Type != gjson.Null {
		return chatResponsesFailure(root.Get("id").String(), "upstream_error", "Upstream completion failed", raw)
	}
	reasons := make(map[int]string)
	for _, choice := range root.Get("choices").Array() {
		index := choice.Get("index")
		if _, duplicate := reasons[int(index.Int())]; duplicate || index.Type != gjson.Number || index.Int() < 0 || index.Float() != float64(index.Int()) {
			return chatResponsesFailure(root.Get("id").String(), "upstream_invalid_response", "Upstream returned an invalid or duplicate choice index", raw)
		}
		reasons[int(index.Int())] = choice.Get("finish_reason").String()
		for _, tool := range choice.Get("message.tool_calls").Array() {
			if tool.Get("function.arguments").Type != gjson.String || tool.Get("function.name").Type != gjson.String || tool.Get("id").Type != gjson.String {
				return chatResponsesFailure(root.Get("id").String(), "invalid_tool_call", "Upstream returned a non-string tool field", raw)
			}
		}
	}
	status, reason, valid := chatFinishStatus(reasons)
	if !valid {
		return chatResponsesFailure(root.Get("id").String(), "upstream_invalid_response", "Upstream completion has no valid finish_reason", raw)
	}
	response := convertOpenAIChatCompletionsResponseToOpenAIResponsesNonStream(ctx, model, original, request, raw, param)
	response = copyChatResponseMetadata(response, raw, []byte(root.Get("usage").Raw))
	response = applyChatTerminalStatus(response, status, reason)
	if status == "completed" {
		if problem := validateResponsesFunctions(response); problem != "" {
			return chatResponsesFailure(root.Get("id").String(), "invalid_tool_call", problem, raw)
		}
		if problem := responsesToolChoiceProblem(response, original, request); problem != "" {
			failed := chatResponsesFailure(root.Get("id").String(), "upstream_tool_choice_violation", problem, raw)
			if usage := gjson.GetBytes(response, "usage"); usage.IsObject() {
				failed, _ = sjson.SetRawBytes(failed, "usage", []byte(usage.Raw))
			}
			return failed
		}
		var problem string
		response, problem = restoreResponsesCustomCalls(response, pickRequestJSON(original, request))
		if problem != "" {
			return chatResponsesFailure(root.Get("id").String(), "invalid_tool_call", problem, raw)
		}
	}
	response, _ = sjson.SetRawBytes(response, "upstream", raw)
	return response
}
