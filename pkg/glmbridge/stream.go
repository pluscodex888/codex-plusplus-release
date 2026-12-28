package glmbridge

import (
	"bytes"
	"encoding/json"
	"strings"

	"github.com/QuantumNous/new-api/common"
)

const maxPendingToolBytes = 32 * 1024 * 1024

type streamTool struct {
	item          json.RawMessage
	clientID      string
	arguments     strings.Builder
	argumentsSeen bool
}

// StreamState is a single-consumer Responses SSE data transformer. It does not
// parse SSE framing. The caller must use every returned payload, then call Finish
// at EOF; nil output means the event was deliberately held or consumed.
type StreamState struct {
	codec          *Codec
	tools          map[string]*streamTool
	pending        []json.RawMessage
	pendingBytes   int
	sequence       int64
	terminal       bool
	providerFailed bool
	protocolError  error
	fatalError     error
}

func (c *Codec) NewStream() *StreamState {
	return &StreamState{codec: c, tools: map[string]*streamTool{}, sequence: -1}
}

// TransformEvent accepts one JSON data payload and returns zero or more JSON
// payloads. Unknown non-tool events retain their original bytes. Tool done events
// are emitted only after agreement with a valid, successful terminal response.
func (s *StreamState) TransformEvent(data []byte) ([][]byte, error) {
	if s.fatalError != nil {
		return nil, s.fatalError
	}
	if bytes.Equal(bytes.TrimSpace(data), []byte("[DONE]")) {
		if !s.terminal {
			s.fatalError = &Error{Code: "upstream_stream_incomplete", Message: "Stream ended without a terminal Responses event"}
			return nil, s.fatalError
		}
		return nil, nil
	}
	if s.terminal {
		return nil, invalidCall("Event arrived after the terminal response")
	}
	event, err := parseObject(data)
	if err != nil {
		s.fatalError = invalidCall("Stream event must be a JSON object")
		return nil, s.fatalError
	}
	kind, _ := stringField(event, "type")
	if strings.ContainsAny(kind, "\r\n\x00") {
		s.fatalError = invalidCall("Stream event type must be a single line")
		return nil, s.fatalError
	}
	if kind == "error" || kind == "response.error" || kind == "" && event["error"] != nil {
		s.providerFailed = true
		s.pending, s.tools = nil, map[string]*streamTool{}
		return s.pass(data, event)
	}
	if kind == "response.failed" || kind == "response.incomplete" {
		s.pending, s.tools, s.terminal = nil, nil, true
		return s.pass(data, event)
	}
	if kind == "response.completed" || kind == "response.done" {
		response, responseErr := parseObject(event["response"])
		if responseErr != nil {
			s.fatalError = invalidCall("Terminal stream event has no Responses object")
			return nil, s.fatalError
		}
		if status, _ := stringField(response, "status"); kind == "response.done" && status != "completed" && status != "failed" && status != "incomplete" {
			s.fatalError = invalidCall("response.done is missing a terminal response status")
			return nil, s.fatalError
		}
		if failure, failed := unsuccessful(response); failed {
			s.pending, s.tools, s.terminal = nil, nil, true
			event["type"] = rawString("response." + failure)
			return s.marshalPass(event)
		}
		if s.providerFailed {
			s.fatalError = invalidCall("A provider error cannot be followed by a successful response")
			return nil, s.fatalError
		}
		result, completionErr := s.complete(event)
		if completionErr != nil {
			s.fatalError = completionErr
			return nil, completionErr
		}
		s.terminal, s.pending, s.tools = true, nil, nil
		return result, nil
	}
	if s.providerFailed {
		return nil, nil
	}
	if strings.HasPrefix(kind, "response.custom_tool_call_input.") {
		s.recordError(invalidCall("Unexpected native custom stream bypasses the function envelope"))
		return nil, nil
	}
	if kind == "response.output_item.added" || kind == "response.output_item.done" {
		item, itemErr := parseObject(event["item"])
		if itemErr != nil {
			s.recordError(invalidCall("Stream output item is invalid"))
			return nil, nil
		}
		itemKind, _ := stringField(item, "type")
		if itemKind == "custom_tool_call" {
			s.recordError(invalidCall("Unexpected native custom stream bypasses the function envelope"))
			return nil, nil
		}
		if itemKind != "function_call" {
			if strings.HasSuffix(itemKind, "_call") && !s.codec.nativeTypes[strings.TrimSuffix(itemKind, "_call")] {
				s.recordError(invalidCall("Unadvertised provider tool stream"))
				return nil, nil
			}
			return s.pass(data, event)
		}
		if kind == "response.output_item.done" {
			return nil, s.hold(data)
		}
		id, _ := stringField(item, "id")
		if id == "" || s.tools[id] != nil {
			s.recordError(invalidCall("Missing or duplicate streamed tool item ID"))
			return nil, nil
		}
		arguments, _ := stringField(item, "arguments")
		tool := &streamTool{item: bytes.Clone(event["item"]), argumentsSeen: arguments != ""}
		tool.arguments.WriteString(arguments)
		s.tools[id] = tool
		restored, restoreErr := s.codec.restoreItem(item, true)
		if restoreErr != nil {
			s.recordError(restoreErr)
			return nil, nil
		}
		tool.clientID, _ = stringField(restored, "id")
		event["item"], err = common.Marshal(restored)
		if err != nil {
			return nil, err
		}
		return s.marshalPass(event)
	}
	if kind == "response.function_call_arguments.delta" || kind == "response.function_call_arguments.done" {
		id, _ := stringField(event, "item_id")
		tool := s.tools[id]
		if tool == nil {
			s.recordError(invalidCall("Arguments arrived before their tool item"))
			return nil, nil
		}
		if kind == "response.function_call_arguments.done" {
			return nil, s.hold(data)
		}
		delta, ok := stringField(event, "delta")
		if !ok {
			s.recordError(invalidCall("Tool argument delta must be a string"))
			return nil, nil
		}
		s.pendingBytes += len(delta)
		if s.pendingBytes > maxPendingToolBytes {
			s.fatalError = invalidCall("Pending tool stream exceeds its size limit")
			return nil, s.fatalError
		}
		tool.arguments.WriteString(delta)
		tool.argumentsSeen = true
		item, _ := parseObject(tool.item)
		wire, _ := stringField(item, "name")
		record, advertised := s.codec.responseToolRecord(wire)
		if !advertised {
			s.recordError(invalidCall("Unadvertised function stream"))
			return nil, nil
		}
		if record.Kind == "custom" || record.integerArguments != nil {
			// A custom envelope is not raw input. Schema integer arguments also
			// wait until terminal validation so delta/done/JSON agree exactly.
			return nil, nil
		}
		if tool.clientID != id {
			event["item_id"] = rawString(tool.clientID)
		}
		if _, hasName := event["name"]; hasName {
			event["name"] = rawString(record.Name)
			return s.marshalPass(event)
		}
		if tool.clientID != id {
			return s.marshalPass(event)
		}
		return s.pass(data, event)
	}
	return s.pass(data, event)
}

// Finish rejects a truncated stream even when text or partial tool progress was
// already emitted. It never fabricates a completed response at EOF.
func (s *StreamState) Finish() error {
	if s.fatalError != nil {
		return s.fatalError
	}
	if !s.terminal {
		return &Error{Code: "upstream_stream_incomplete", Message: "Stream closed without a terminal Responses event"}
	}
	return nil
}

func (s *StreamState) recordError(err error) {
	if s.protocolError == nil {
		s.protocolError = err
	}
}

func (s *StreamState) hold(data []byte) error {
	s.pendingBytes += len(data)
	if s.pendingBytes > maxPendingToolBytes {
		s.fatalError = invalidCall("Pending tool stream exceeds its size limit")
		return s.fatalError
	}
	s.pending = append(s.pending, bytes.Clone(data))
	return nil
}

func (s *StreamState) complete(event object) ([][]byte, error) {
	if s.protocolError != nil {
		return nil, s.protocolError
	}
	restoredBody, err := s.codec.RestoreResponse(event["response"])
	if err != nil {
		return nil, err
	}
	response, _ := parseObject(restoredBody)
	var output []json.RawMessage
	_ = common.Unmarshal(response["output"], &output)
	completed := map[string]object{}
	for _, raw := range output {
		item, _ := parseObject(raw)
		id, _ := stringField(item, "id")
		if id != "" {
			if completed[id] != nil {
				return nil, invalidCall("Duplicate terminal output item ID")
			}
			completed[id] = item
		}
	}
	for _, tool := range s.tools {
		item := completed[tool.clientID]
		if item == nil {
			return nil, invalidCall("Streamed tool is absent from the terminal response")
		}
		source, _ := parseObject(tool.item)
		source["status"] = rawString("completed")
		if tool.argumentsSeen {
			source["arguments"] = rawString(tool.arguments.String())
			restored, restoreErr := s.codec.restoreItem(source, false)
			if restoreErr != nil || !sameCall(restored, item) {
				return nil, invalidCall("Streamed arguments differ from the terminal tool call")
			}
		} else {
			restored, restoreErr := s.codec.restoreItem(source, true)
			if restoreErr != nil {
				return nil, restoreErr
			}
			for _, field := range []string{"type", "name", "namespace", "call_id"} {
				left, present := stringField(restored, field)
				right, _ := stringField(item, field)
				if present && left != right {
					return nil, invalidCall("Streamed identity differs from the terminal tool call")
				}
			}
		}
	}
	// Validate all held events before emitting even the first executable done.
	translated := make([]object, 0, len(s.pending)+1)
	emittedIntegerDelta := map[string]bool{}
	for _, raw := range s.pending {
		held, _ := parseObject(raw)
		kind, _ := stringField(held, "type")
		id, _ := stringField(held, "item_id")
		var source object
		if kind == "response.output_item.done" {
			source, err = parseObject(held["item"])
			if err != nil {
				return nil, invalidCall("Invalid tool completion event")
			}
			id, _ = stringField(source, "id")
		} else {
			tool := s.tools[id]
			if tool == nil {
				return nil, invalidCall("Tool completion has no matching start event")
			}
			source, _ = parseObject(tool.item)
			source["arguments"], source["status"] = held["arguments"], rawString("completed")
		}
		wire, _ := stringField(source, "name")
		restored, restoreErr := s.codec.restoreItem(source, false)
		clientID, _ := stringField(restored, "id")
		item := completed[clientID]
		if restoreErr != nil || item == nil || !sameCall(restored, item) {
			return nil, invalidCall("Tool completion differs from the terminal response")
		}
		record, _ := s.codec.responseToolRecord(wire)
		if record.integerArguments != nil && !emittedIntegerDelta[clientID] {
			// Release a single normalized delta before either done event. The
			// provider's partial float spelling has never reached the client.
			delta := object{"type": rawString("response.function_call_arguments.delta"),
				"item_id": item["id"], "name": item["name"], "delta": item["arguments"]}
			for _, field := range []string{"output_index", "sequence_number"} {
				if value, exists := held[field]; exists {
					delta[field] = value
				}
			}
			if value, exists := item["namespace"]; exists {
				delta["namespace"] = value
			}
			translated = append(translated, delta)
			emittedIntegerDelta[clientID] = true
		}
		if kind == "response.output_item.done" {
			held["item"], err = common.Marshal(item)
			if err != nil {
				return nil, err
			}
			translated = append(translated, held)
			continue
		}
		name, _ := stringField(item, "name")
		held["item_id"] = item["id"]
		held["name"] = rawString(name)
		delete(held, "namespace")
		if namespace, ok := stringField(item, "namespace"); ok {
			held["namespace"] = rawString(namespace)
		}
		if itemKind, _ := stringField(item, "type"); itemKind == "custom_tool_call" {
			input, _ := stringField(item, "input")
			delete(held, "arguments")
			delta := make(object, len(held)+1)
			for key, value := range held {
				delta[key] = value
			}
			delta["type"], delta["delta"] = rawString("response.custom_tool_call_input.delta"), rawString(input)
			held["type"], held["input"] = rawString("response.custom_tool_call_input.done"), rawString(input)
			translated = append(translated, delta, held)
		} else {
			held["arguments"] = item["arguments"]
			translated = append(translated, held)
		}
	}
	event["response"] = restoredBody
	translated = append(translated, event)
	result := make([][]byte, 0, len(translated))
	for _, item := range translated {
		payloads, emitErr := s.marshalPass(item)
		if emitErr != nil {
			return nil, emitErr
		}
		result = append(result, payloads...)
	}
	return result, nil
}

func (s *StreamState) marshalPass(event object) ([][]byte, error) {
	encoded, err := common.Marshal(event)
	if err != nil {
		return nil, err
	}
	return s.pass(encoded, event)
}

func (s *StreamState) pass(raw []byte, event object) ([][]byte, error) {
	if sequence, exists := event["sequence_number"]; exists {
		var value int64
		if common.Unmarshal(sequence, &value) != nil || value < 0 {
			return nil, invalidCall("Invalid stream sequence number")
		}
		if value <= s.sequence {
			value = s.sequence + 1
			event["sequence_number"], _ = common.Marshal(value)
			var err error
			raw, err = common.Marshal(event)
			if err != nil {
				return nil, err
			}
		}
		s.sequence = value
	}
	return [][]byte{bytes.Clone(raw)}, nil
}
