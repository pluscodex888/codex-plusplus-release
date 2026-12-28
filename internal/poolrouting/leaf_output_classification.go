package poolrouting

import (
	"bytes"
	"encoding/json"
	"fmt"

	"github.com/tidwall/gjson"
)

type LeafError struct {
	Code       string
	Message    string
	HTTPStatus int
}

func (e *LeafError) Error() string {
	if e == nil {
		return ""
	}
	return fmt.Sprintf("pool leaf error: %s", e.Code)
}

// ClassifyLeafPacket is the shared replay-boundary classifier used both when
// forwarding model output and when validating a correction evidence capture.
func ClassifyLeafPacket(packet []byte) (terminal, business bool, eventErr error) {
	packets := leafJSONPackets(packet)
	if len(packets) == 0 {
		return false, len(bytes.TrimSpace(packet)) > 0, nil
	}
	for _, raw := range packets {
		if bytes.Equal(raw, []byte("[DONE]")) {
			terminal = true
			continue
		}
		if !json.Valid(raw) {
			business = true
			continue
		}
		v := gjson.ParseBytes(raw)
		kind := v.Get("type").String()
		if v.Get("error").Exists() && v.Get("error").Type != gjson.Null || kind == "error" || kind == "response.failed" || kind == "response.incomplete" {
			terminal = true
			if eventErr == nil {
				eventErr = &LeafError{Code: v.Get("error.code").String(), Message: string(raw), HTTPStatus: int(v.Get("error.status").Int())}
			}
			continue
		}
		switch kind {
		case "response.completed", "response.done", "message_stop":
			terminal = true
			continue
		case "response.created", "response.in_progress", "ping", "keepalive", "message_start":
			continue
		case "response.metadata":
			if responseMetadataOnly(v) {
				continue
			}
		case "message_delta":
			if v.Get("delta.stop_reason").Exists() {
				terminal = true
				continue
			}
		case "response.output_item.added":
			if v.Get("item.type").String() == "message" && len(v.Get("item.content").Array()) == 0 {
				continue
			}
		}
		if choices := v.Get("choices"); choices.IsArray() {
			for _, choice := range choices.Array() {
				if reason := choice.Get("finish_reason"); reason.Exists() && reason.Type != gjson.Null && reason.String() != "" {
					terminal = true
				}
				delta := choice.Get("delta")
				if delta.Get("content").String() != "" || delta.Get("reasoning_content").String() != "" || delta.Get("reasoning").String() != "" || len(delta.Get("tool_calls").Array()) > 0 || delta.Get("function_call").Exists() {
					business = true
				}
			}
			continue
		}
		if candidates := v.Get("candidates"); candidates.IsArray() {
			for _, candidate := range candidates.Array() {
				if candidate.Get("finishReason").String() != "" {
					terminal = true
				}
				if len(candidate.Get("content.parts").Array()) > 0 {
					business = true
				}
			}
			continue
		}
		if kind == "" && v.Get("usage").Exists() {
			continue
		}
		business = true
	}
	return
}

func responseMetadataOnly(v gjson.Result) bool {
	if !v.IsObject() || !v.Get("metadata").IsObject() {
		return false
	}
	valid := true
	seen := make(map[string]bool, 4)
	v.ForEach(func(key, value gjson.Result) bool {
		name := key.String()
		if seen[name] {
			valid = false
			return false
		}
		seen[name] = true
		switch name {
		case "type":
			valid = value.Type == gjson.String && value.String() == "response.metadata"
		case "response_id":
			valid = value.Type == gjson.String
		case "sequence_number":
			valid = value.Type == gjson.Number && value.Num >= 0 && value.Num == float64(value.Int())
		case "metadata":
			valid = value.IsObject()
		default:
			valid = false
		}
		return valid
	})
	return valid
}

func leafJSONPackets(packet []byte) [][]byte {
	trimmed := bytes.TrimSpace(packet)
	if json.Valid(trimmed) {
		return [][]byte{trimmed}
	}
	var out [][]byte
	var event []byte
	for _, line := range bytes.Split(packet, []byte{'\n'}) {
		line = bytes.TrimSuffix(line, []byte{'\r'})
		if len(line) == 0 {
			if len(event) > 0 {
				out = append(out, bytes.TrimSuffix(event, []byte{'\n'}))
				event = nil
			}
			continue
		}
		if bytes.HasPrefix(line, []byte("data:")) {
			event = append(event, bytes.TrimPrefix(line, []byte("data:"))...)
			event = append(event, '\n')
		}
	}
	return out
}
