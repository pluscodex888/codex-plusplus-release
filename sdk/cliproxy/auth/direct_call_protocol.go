package auth

import (
	"bytes"
	"github.com/tidwall/gjson"
)

func directCallResponseCompleted(payload []byte) bool {
	if glmGatewayResponseCompleted(payload) {
		return true
	}
	root := gjson.ParseBytes(payload)
	if root.Get("error").Exists() {
		return false
	}
	if root.Get("type").String() == "message" {
		switch root.Get("stop_reason").String() {
		case "end_turn", "tool_use", "stop_sequence":
			return true
		}
	}
	if candidates := root.Get("candidates"); candidates.IsArray() && len(candidates.Array()) > 0 {
		for _, candidate := range candidates.Array() {
			if candidate.Get("finishReason").String() != "STOP" {
				return false
			}
		}
		return true
	}
	// Completed image API responses have data rather than token finish markers.
	if data := root.Get("data"); data.IsArray() && len(data.Array()) > 0 {
		for _, item := range data.Array() {
			if !item.Get("b64_json").Exists() && !item.Get("url").Exists() {
				return false
			}
		}
		return true
	}
	return false
}

func directCallFrame(payload []byte) (bootstrap bool, failure error, complete bool) {
	if bytes.HasPrefix(bytes.TrimSpace(payload), []byte("data:")) || bytes.Contains(payload, []byte("\ndata:")) {
		bootstrap = true
		for _, line := range bytes.Split(payload, []byte("\n")) {
			if !bytes.HasPrefix(line, []byte("data:")) {
				continue
			}
			b, err, done := directCallFrame(bytes.TrimSpace(bytes.TrimPrefix(line, []byte("data:"))))
			bootstrap = bootstrap && b
			complete = complete || done
			if err != nil {
				failure = err
			}
		}
		return
	}
	data := bytes.TrimSpace(payload)
	root := gjson.ParseBytes(data)
	if root.Get("error").Exists() {
		return gatewayFrame(payload)
	}
	switch root.Get("type").String() {
	case "message_start", "ping":
		return true, nil, false
	case "message_stop":
		return false, nil, true
	case "message_delta":
		reason := root.Get("delta.stop_reason").String()
		if reason != "" && reason != "end_turn" && reason != "tool_use" && reason != "stop_sequence" {
			return false, &Error{Code: "direct_call_incomplete_response", Message: string(data), HTTPStatus: 502}, false
		}
	}
	if candidates := root.Get("candidates"); candidates.IsArray() && len(candidates.Array()) > 0 {
		complete = true
		for _, candidate := range candidates.Array() {
			reason := candidate.Get("finishReason").String()
			if reason == "" {
				complete = false
				continue
			}
			if reason != "STOP" {
				return false, &Error{Code: "direct_call_incomplete_response", Message: string(data), HTTPStatus: 502}, false
			}
		}
		return false, nil, complete
	}
	return gatewayFrame(payload)
}
