package glmbridge

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"

	"github.com/QuantumNous/new-api/common"
)

type chatTool struct {
	id, name, arguments string
}

// ChatStream accepts Chat chunks, but never declares tool completion until a
// real [DONE] marker follows a valid finish_reason. Its output is Responses JSON.
type ChatStream struct {
	id, model, text, reasoning, finish   string
	tools                                map[int]*chatTool
	extensions                           object
	usage                                json.RawMessage
	created                              json.RawMessage
	seen, started, done                  bool
	failure                              error
	bytes                                int
	sequence                             int
	textIndex, reasoningIndex, nextIndex int
	codec                                *Codec
}

func NewChatStream(id, model string) *ChatStream {
	return &ChatStream{id: id, model: model, tools: map[int]*chatTool{}, extensions: object{}, textIndex: -1, reasoningIndex: -1}
}

// NewChatStream retains the request's custom-tool identities while converting
// Chat envelopes. A converter without a codec remains strictly function-only.
func (c *Codec) NewChatStream(id, model string) *ChatStream {
	s := NewChatStream(id, model)
	s.codec = c
	return s
}

func (s *ChatStream) Push(data []byte) (events [][]byte, err error) {
	if s.failure != nil {
		return nil, s.failure
	}
	// A failed chunk permanently invalidates this stream, including an invalid
	// [DONE]. Never let a later chunk turn failed or truncated calls executable.
	defer func() {
		if err != nil {
			s.failure = err
			s.tools = nil
		}
	}()
	if s.done {
		return nil, invalidCall("Chat data arrived after completion")
	}
	if bytes.Equal(bytes.TrimSpace(data), []byte("[DONE]")) {
		if !s.seen || s.finish == "" {
			return nil, invalidCall("Chat stream ended without a finish reason")
		}
		events, err = s.complete()
		if err == nil {
			s.done = true
		}
		return events, err
	}
	s.bytes += len(data)
	if s.bytes > maxPendingToolBytes {
		return nil, invalidCall("Chat stream exceeds size limit")
	}
	root, err := parseObject(data)
	if err != nil {
		return nil, err
	}
	if value := root["error"]; len(value) != 0 && !isNull(value) {
		// Preserve the complete upstream error object and all extensions.
		root["type"] = rawString("error")
		out, marshalErr := common.Marshal(root)
		s.failure = &Error{Code: "upstream_error", Message: "Chat upstream returned an error"}
		s.tools = nil
		return [][]byte{out}, marshalErr
	}
	s.capture(root)
	var choices []object
	if !isArray(root["choices"]) || common.Unmarshal(root["choices"], &choices) != nil {
		return nil, invalidCall("Chat chunk is missing choices")
	}
	if len(choices) > 1 {
		return nil, invalidCall("Responses requires one Chat choice")
	}
	if !s.started {
		s.started = true
		events = append(events, s.event("response.created", object{"response": s.response("in_progress", nil)}))
	}
	for _, choice := range choices {
		var index int
		if common.GetJsonType(choice["index"]) != "number" || common.Unmarshal(choice["index"], &index) != nil || index != 0 {
			return nil, invalidCall("Chat choice index must be zero")
		}
		delta, err := parseObject(choice["delta"])
		if err != nil {
			return nil, invalidCall("Chat chunk has no delta")
		}
		if s.finish != "" && len(delta) != 0 {
			return nil, invalidCall("Chat content arrived after finish_reason")
		}
		s.seen = true
		for _, field := range []string{"content", "reasoning_content"} {
			value, present := delta[field]
			if !present || isNull(value) {
				continue
			}
			var fragment string
			if common.Unmarshal(value, &fragment) != nil {
				return nil, invalidCall("Chat text delta must be a string")
			}
			if fragment == "" {
				continue
			}
			if field == "content" {
				if s.text == "" {
					s.textIndex = s.nextIndex
					s.nextIndex++
					events = append(events, s.event("response.output_item.added", object{"output_index": rawNumber(s.textIndex), "item": s.message("in_progress", "")}))
					events = append(events, s.event("response.content_part.added", object{"output_index": rawNumber(s.textIndex), "item_id": rawString(s.id + "_message"), "content_index": rawNumber(0), "part": mustRaw(map[string]any{"type": "output_text", "text": "", "annotations": []any{}})}))
				}
				s.text += fragment
				events = append(events, s.event("response.output_text.delta", object{"output_index": rawNumber(s.textIndex), "item_id": rawString(s.id + "_message"), "content_index": rawNumber(0), "delta": rawString(fragment)}))
			} else {
				if s.reasoning == "" {
					s.reasoningIndex = s.nextIndex
					s.nextIndex++
					events = append(events, s.event("response.output_item.added", object{"output_index": rawNumber(s.reasoningIndex), "item": s.reasoningItem("in_progress", "")}))
				}
				s.reasoning += fragment
				events = append(events, s.event("response.reasoning_text.delta", object{"output_index": rawNumber(s.reasoningIndex), "item_id": rawString(s.id + "_reasoning"), "content_index": rawNumber(0), "delta": rawString(fragment)}))
			}
		}
		if raw, ok := delta["refusal"]; ok && !isNull(raw) {
			refusal, valid := stringField(delta, "refusal")
			if !valid || refusal != "" {
				return nil, invalidCall("Chat refusal cannot be represented as successful tool output")
			}
		}
		if calls, ok := delta["tool_calls"]; ok && !isNull(calls) {
			var items []object
			if !isArray(calls) || common.Unmarshal(calls, &items) != nil {
				return nil, invalidCall("Invalid Chat tool calls")
			}
			for _, item := range items {
				var index int
				if common.GetJsonType(item["index"]) != "number" || common.Unmarshal(item["index"], &index) != nil || index < 0 {
					return nil, invalidCall("Missing Chat tool index")
				}
				tool := s.tools[index]
				if tool == nil {
					tool = &chatTool{}
					s.tools[index] = tool
				}
				if raw, present := item["id"]; present && !isNull(raw) {
					id, valid := stringField(item, "id")
					if !valid {
						return nil, invalidCall("Invalid Chat tool call ID")
					}
					if id != "" {
						if tool.id != "" && tool.id != id {
							return nil, invalidCall("Chat tool call ID changed")
						}
						tool.id = id
					}
				}
				if raw, present := item["type"]; present && !isNull(raw) {
					if kind, ok := stringField(item, "type"); !ok || kind != "function" {
						return nil, invalidCall("Unsupported Chat tool type")
					}
				}
				function, err := parseObject(item["function"])
				if err != nil {
					return nil, invalidCall("Chat tool is missing function")
				}
				for _, key := range []string{"name", "arguments"} {
					if raw, ok := function[key]; ok && !isNull(raw) {
						fragment, valid := stringField(function, key)
						if !valid {
							return nil, invalidCall("Invalid Chat tool fragment")
						}
						if key == "name" {
							tool.name += fragment
						} else {
							tool.arguments += fragment
						}
					}
				}
			}
		}
		if raw, present := choice["finish_reason"]; present && !isNull(raw) {
			finish, ok := stringField(choice, "finish_reason")
			if !ok || finish == "" {
				return nil, invalidCall("Invalid Chat finish reason")
			}
			switch finish {
			case "stop", "tool_calls", "length", "content_filter":
			default:
				return nil, invalidCall("Unsupported Chat finish reason")
			}
			if s.finish != "" && s.finish != finish {
				return nil, invalidCall("Chat finish reason changed")
			}
			s.finish = finish
		}
	}
	return events, nil
}

func (s *ChatStream) Finish() error {
	if s.failure == nil && !s.done {
		s.failure = &Error{Code: "upstream_stream_incomplete", Message: "Chat stream closed without [DONE]"}
		s.tools = nil
	}
	return s.failure
}

func (s *ChatStream) capture(root object) {
	if id, ok := stringField(root, "id"); ok && id != "" && !s.started {
		s.id = id
	}
	if model, ok := stringField(root, "model"); ok && model != "" {
		s.model = model
	}
	if root["created"] != nil {
		s.created = root["created"]
	}
	if raw := root["usage"]; raw != nil && !isNull(raw) {
		s.usage = chatUsage(raw)
	}
	for k, v := range root {
		switch k {
		case "id", "object", "model", "created", "choices", "usage", "error":
		default:
			s.extensions[k] = v
		}
	}
}

func (s *ChatStream) response(status string, output []json.RawMessage) json.RawMessage {
	r := object{}
	for k, v := range s.extensions {
		r[k] = v
	}
	if output == nil {
		output = []json.RawMessage{}
	}
	r["id"], r["object"], r["model"], r["status"] = rawString(s.id), rawString("response"), rawString(s.model), rawString(status)
	r["output"] = mustRaw(output)
	r["created_at"] = s.created
	if r["created_at"] == nil {
		r["created_at"] = rawNumber(0)
	}
	if s.usage != nil {
		r["usage"] = s.usage
	}
	if status == "incomplete" {
		reason := s.finish
		if reason == "length" {
			reason = "max_output_tokens"
		}
		r["incomplete_details"] = mustRaw(map[string]string{"reason": reason})
	}
	return mustRaw(r)
}

func (s *ChatStream) event(kind string, fields object) []byte {
	fields["type"] = rawString(kind)
	fields["sequence_number"] = rawNumber(s.sequence)
	s.sequence++
	return mustRaw(fields)
}

func (s *ChatStream) message(status, text string) json.RawMessage {
	return mustRaw(map[string]any{"id": s.id + "_message", "type": "message", "role": "assistant", "status": status, "content": []any{map[string]any{"type": "output_text", "text": text, "annotations": []any{}}}})
}

func (s *ChatStream) reasoningItem(status, text string) json.RawMessage {
	return mustRaw(map[string]any{"id": s.id + "_reasoning", "type": "reasoning", "status": status, "summary": []any{}, "content": []any{map[string]any{"type": "reasoning_text", "text": text}}})
}

func (s *ChatStream) complete() ([][]byte, error) {
	status := "completed"
	switch s.finish {
	case "stop", "tool_calls":
	case "length", "content_filter":
		status = "incomplete"
	default:
		return nil, invalidCall("Unsupported Chat finish reason")
	}
	if s.finish == "tool_calls" && len(s.tools) == 0 {
		return nil, invalidCall("Chat tool finish reason has no calls")
	}
	if len(s.tools) > 0 && s.finish != "tool_calls" && status == "completed" {
		return nil, invalidCall("Chat calls lack tool_calls finish reason")
	}
	indexes := make([]int, 0, len(s.tools))
	if status == "completed" {
		seen := map[string]bool{}
		for i, tool := range s.tools {
			if tool.id == "" || tool.name == "" || seen[tool.id] {
				return nil, invalidCall("Missing or duplicate Chat tool identity")
			}
			if _, err := parseObject([]byte(tool.arguments)); err != nil && !s.codec.acceptsRepeatedCustomInput(tool.name, tool.arguments) {
				return nil, invalidCall("Invalid completed Chat tool arguments")
			}
			seen[tool.id] = true
			indexes = append(indexes, i)
		}
		sort.Ints(indexes)
	}
	output := make([]json.RawMessage, s.nextIndex)
	var events [][]byte
	if s.reasoning != "" {
		output[s.reasoningIndex] = s.reasoningItem(status, s.reasoning)
		events = append(events, s.event("response.reasoning_text.done", object{"item_id": rawString(s.id + "_reasoning"), "output_index": rawNumber(s.reasoningIndex), "content_index": rawNumber(0), "text": rawString(s.reasoning)}))
		events = append(events, s.event("response.output_item.done", object{"output_index": rawNumber(s.reasoningIndex), "item": output[s.reasoningIndex]}))
	}
	if s.text != "" {
		output[s.textIndex] = s.message(status, s.text)
		events = append(events, s.event("response.output_text.done", object{"item_id": rawString(s.id + "_message"), "output_index": rawNumber(s.textIndex), "content_index": rawNumber(0), "text": rawString(s.text)}))
		events = append(events, s.event("response.content_part.done", object{"item_id": rawString(s.id + "_message"), "output_index": rawNumber(s.textIndex), "content_index": rawNumber(0), "part": mustRaw(map[string]any{"type": "output_text", "text": s.text, "annotations": []any{}})}))
		events = append(events, s.event("response.output_item.done", object{"output_index": rawNumber(s.textIndex), "item": output[s.textIndex]}))
	}
	if status == "completed" {
		for _, i := range indexes {
			tool := s.tools[i]
			item := object{"id": rawString("fc_" + tool.id), "type": rawString("function_call"), "call_id": rawString(tool.id), "name": rawString(tool.name), "arguments": rawString(tool.arguments), "status": rawString("completed")}
			output = append(output, mustRaw(item))
			index := rawNumber(len(output) - 1)
			started := object{}
			for k, v := range item {
				started[k] = v
			}
			started["arguments"] = rawString("")
			started["status"] = rawString("in_progress")
			events = append(events, s.event("response.output_item.added", object{"output_index": index, "item": mustRaw(started)}))
			events = append(events, s.event("response.function_call_arguments.delta", object{"output_index": index, "item_id": item["id"], "delta": item["arguments"]}))
			events = append(events, s.event("response.function_call_arguments.done", object{"output_index": index, "item_id": item["id"], "arguments": item["arguments"], "name": item["name"]}))
			events = append(events, s.event("response.output_item.done", object{"output_index": index, "item": mustRaw(item)}))
		}
	}
	events = append(events, s.event("response."+status, object{"response": s.response(status, output)}))
	return events, nil
}

func ChatResponse(data []byte, id, model string) ([]byte, error) {
	return (*Codec)(nil).ChatResponse(data, id, model)
}

// ChatResponse applies only compatibility authorized by the request's tool map.
func (c *Codec) ChatResponse(data []byte, id, model string) ([]byte, error) {
	r, err := parseObject(data)
	if err != nil {
		return nil, err
	}
	if value := r["error"]; value != nil && !isNull(value) {
		return bytes.Clone(data), nil
	}
	var choices []object
	if common.Unmarshal(r["choices"], &choices) != nil || len(choices) != 1 {
		return nil, invalidCall("Chat response requires one choice")
	}
	message, err := parseObject(choices[0]["message"])
	if err != nil {
		return nil, err
	}
	if calls := message["tool_calls"]; calls != nil && !isNull(calls) {
		var items []object
		if common.Unmarshal(calls, &items) != nil {
			return nil, invalidCall("Invalid Chat tool calls")
		}
		for i, item := range items {
			if item == nil {
				return nil, invalidCall("Invalid Chat tool call")
			}
			item["index"] = rawNumber(i)
		}
		message["tool_calls"] = mustRaw(items)
	}
	choices[0]["delta"] = mustRaw(message)
	choices[0]["index"] = rawNumber(0)
	delete(choices[0], "message")
	r["choices"] = mustRaw(choices)
	s := c.NewChatStream(id, model)
	if _, err = s.Push(mustRaw(r)); err != nil {
		return nil, err
	}
	events, err := s.Push([]byte("[DONE]"))
	if err != nil {
		return nil, err
	}
	last, _ := parseObject(events[len(events)-1])
	return last["response"], nil
}

func chatUsage(raw json.RawMessage) json.RawMessage {
	u, err := parseObject(raw)
	if err != nil {
		return nil
	}
	for from, to := range map[string]string{"prompt_tokens": "input_tokens", "completion_tokens": "output_tokens", "prompt_tokens_details": "input_tokens_details", "completion_tokens_details": "output_tokens_details"} {
		if v, ok := u[from]; ok {
			u[to] = v
			delete(u, from)
		}
	}
	if cached, ok := u["prompt_cache_hit_tokens"]; ok {
		details := object{}
		_ = common.Unmarshal(u["input_tokens_details"], &details)
		if details == nil {
			details = object{}
		}
		if _, present := details["cached_tokens"]; !present {
			details["cached_tokens"] = cached
		}
		u["input_tokens_details"] = mustRaw(details)
	}
	// The desktop Responses consumer requires this integer even when the
	// provider did not report cache usage. Preserve uncertainty for billing
	// and statistics instead of presenting the wire default as measured data.
	details := object{}
	_ = common.Unmarshal(u["input_tokens_details"], &details)
	if details == nil {
		details = object{}
	}
	if cached, present := details["cached_tokens"]; !present || isNull(cached) {
		details["cached_tokens"] = rawNumber(0)
		if _, present := u["cache_tokens_unknown"]; !present {
			u["cache_tokens_unknown"] = mustRaw(true)
		}
		u["input_tokens_details"] = mustRaw(details)
	}
	return mustRaw(u)
}

func rawNumber(value int) json.RawMessage { return json.RawMessage(fmt.Sprint(value)) }
func mustRaw(value any) json.RawMessage {
	raw, err := common.Marshal(value)
	if err != nil {
		panic(err)
	}
	return raw
}
