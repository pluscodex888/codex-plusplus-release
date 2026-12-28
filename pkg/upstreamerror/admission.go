// Package upstreamerror recognizes structured, provider-independent error semantics.
package upstreamerror

import (
	"encoding/json"
	"github.com/QuantumNous/new-api/common"
)

// ChannelAdmission recognizes an explicit gateway classification, never prompt
// text, a numeric HTTP/provider code, or an arbitrary JSON string in a message.
func ChannelAdmission(raw string) bool {
	if len(raw) > 256<<10 {
		return false
	}
	var value map[string]json.RawMessage
	if common.Unmarshal([]byte(raw), &value) != nil {
		return false
	}
	return channelAdmission(value, 0)
}

func channelAdmission(value map[string]json.RawMessage, depth int) bool {
	if depth > 4 {
		return false
	}
	var kind string
	_ = common.Unmarshal(value["upstream_error_kind"], &kind)
	if kind == "channel_verification_rejected" || kind == "channel_admission_rejected" {
		return true
	}
	for _, key := range []string{"error", "response"} {
		var child map[string]json.RawMessage
		if common.Unmarshal(value[key], &child) == nil && channelAdmission(child, depth+1) {
			return true
		}
	}
	return false
}
