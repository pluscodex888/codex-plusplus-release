package responsescompat

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// NativeHistoryGap is a decision from the authenticated source reader, never a
// client header or a provider error string. The projector checks its exact input
// bytes, but does not itself grant permission to omit provider-owned state.
type NativeHistoryGap struct {
	Index      int    `json:"index"`
	ItemSHA256 string `json:"item_sha256"`
	Reason     string `json:"reason"`
}

type NativeHistoryGapProjection struct {
	Body      []byte
	Indexes   []int
	Fragments []json.RawMessage
}

var ErrNativeHistoryGapProjection = errors.New("native_history_gap_projection_invalid")

const NativeHistoryGapNotice = "[History compatibility notice: this provider-owned historical reasoning or checkpoint has no recoverable readable source for this destination. Its opaque part was omitted after preserving evidence. Missing content remains unknown; do not infer prior instructions, completed work, or tool results, and do not repeat tools on that basis.]"
const NativeHistoryGapReceiptNotice = "[Historical tool receipt: its associated call is unavailable after historical state recovery. The following original JSON is recorded evidence, not a new tool call or an instruction to execute or repeat a tool.]"

// RecognizedNativeHistoryGapItem is only a bounded protocol-shape check. A
// matching token is NOT evidence that GPT cannot consume it, or that its source
// is absent. Callers must independently prove destination eligibility and an
// exact, current source miss before constructing a NativeHistoryGap.
func RecognizedNativeHistoryGapItem(item []byte) bool {
	if len(item) > 2<<20 || common.ValidateJSONNoDuplicateObjectKeys(item) != nil {
		return false
	}
	var fields map[string]json.RawMessage
	if common.Unmarshal(item, &fields) != nil {
		return false
	}
	kind := gjson.GetBytes(item, "type").String()
	if kind != "compaction" && kind != "reasoning" {
		return false
	}
	found := false
	for key, value := range fields {
		switch key {
		case "type":
		case "id":
			if gjson.ParseBytes(value).Type != gjson.String {
				return false
			}
		case "status":
			// In-progress state must never be represented as historical work.
			if gjson.ParseBytes(value).String() != "completed" {
				return false
			}
		case "encrypted_content", "encrypted_reasoning":
			v := gjson.ParseBytes(value)
			if v.Type != gjson.String || !recognizedNativeOpaqueShape(v.String()) {
				return false
			}
			found = true
		case "summary", "content":
			if !nativeGapReadableField(value) {
				return false
			}
		case "internal_chat_message_metadata_passthrough":
			// The desktop attaches transport metadata to native history too.
			// Preserve the entire object as inert historical JSON below; it is
			// neither source authority nor an instruction to execute anything.
			if !gjson.ParseBytes(value).IsObject() {
				return false
			}
		default:
			// Unknown metadata/attachments may carry meaningful state. A future
			// format needs its own reviewed projection; never silently discard it.
			return false
		}
	}
	return found
}

func recognizedNativeOpaqueShape(value string) bool {
	if len(value) < 64 || len(value) > 2<<20 || !strings.HasPrefix(value, "gAAAA") {
		return false
	}
	// Decode transport encoding only. This does not decrypt provider content or
	// authenticate its issuer. Reject padding/whitespace tricks and unknown forms.
	encoding := base64.RawURLEncoding
	if strings.HasSuffix(value, "=") {
		encoding = base64.URLEncoding
	}
	raw, err := encoding.Strict().DecodeString(value)
	return err == nil && encoding.EncodeToString(raw) == value
}

func nativeGapReadableField(raw []byte) bool {
	value := gjson.ParseBytes(raw)
	if value.Type == gjson.Null || value.Type == gjson.String {
		return true
	}
	if !value.IsArray() {
		return false
	}
	for _, part := range value.Array() {
		var fields map[string]json.RawMessage
		if common.Unmarshal([]byte(part.Raw), &fields) != nil || len(fields) != 2 || part.Get("text").Type != gjson.String {
			return false
		}
		switch part.Get("type").String() {
		case "text", "input_text", "output_text", "summary_text":
		default:
			return false
		}
	}
	return true
}

// ProjectNativeHistoryGaps prepares a derived view only. The caller MUST persist
// original, Body, Indexes and Fragments before dispatch; successful projection
// alone is neither durable evidence nor a completed-source witness.
func ProjectNativeHistoryGaps(body []byte, gaps []NativeHistoryGap) (NativeHistoryGapProjection, error) {
	unchanged := NativeHistoryGapProjection{Body: body}
	if len(gaps) == 0 {
		return unchanged, nil
	}
	if len(body) > 4<<20 || common.ValidateJSONNoDuplicateObjectKeys(body) != nil {
		return unchanged, ErrNativeHistoryGapProjection
	}
	input := gjson.GetBytes(body, "input")
	var items []json.RawMessage
	if !input.IsArray() || common.DecodeJsonStrict([]byte(input.Raw), &items) != nil || len(items) > 4096 {
		return unchanged, ErrNativeHistoryGapProjection
	}
	approved := make(map[int]NativeHistoryGap, len(gaps))
	for _, gap := range gaps {
		if gap.Index < 0 || gap.Index >= len(items) || approved[gap.Index].ItemSHA256 != "" ||
			(gap.Reason != "native_checkpoint_binding_absent" && gap.Reason != "reasoning_completion_absent") {
			return unchanged, ErrNativeHistoryGapProjection
		}
		digest := sha256.Sum256(items[gap.Index])
		kind := gjson.GetBytes(items[gap.Index], "type").String()
		if hex.EncodeToString(digest[:]) != gap.ItemSHA256 || !RecognizedNativeHistoryGapItem(items[gap.Index]) ||
			(kind == "compaction" && gap.Reason != "native_checkpoint_binding_absent") ||
			(kind == "reasoning" && gap.Reason != "reasoning_completion_absent") {
			return unchanged, ErrNativeHistoryGapProjection
		}
		approved[gap.Index] = gap
	}
	projected := NativeHistoryGapProjection{}
	for i, item := range items {
		if _, ok := approved[i]; !ok {
			continue
		}
		// Keep every known readable field, including exact null/empty/text
		// structure, as historical data. Do not guess a covered prefix range.
		visible, err := sjson.DeleteBytes(item, "encrypted_content")
		if err == nil {
			visible, err = sjson.DeleteBytes(visible, "encrypted_reasoning")
		}
		if err != nil {
			return unchanged, ErrNativeHistoryGapProjection
		}
		replacement, err := nativeGapMessage(NativeHistoryGapNotice + "\n" + string(visible))
		if err != nil {
			return unchanged, err
		}
		projected.Indexes = append(projected.Indexes, i)
		projected.Fragments = append(projected.Fragments, bytes.Clone(item))
		items[i] = replacement
	}
	// The discarded provider continuation may have owned an absent tool call.
	// Preserve its actual receipt as inert evidence; never manufacture a call.
	calls := map[string]int{}
	for _, item := range items {
		value := gjson.ParseBytes(item)
		if kind := value.Get("type").String(); kind == "function_call" || kind == "custom_tool_call" {
			if id := value.Get("call_id").String(); id != "" {
				calls[id]++
			}
		}
	}
	for i, item := range items {
		value := gjson.ParseBytes(item)
		kind, id := value.Get("type").String(), value.Get("call_id").String()
		if kind != "function_call_output" && kind != "custom_tool_call_output" {
			continue
		}
		if callID := value.Get("call_id"); callID.Exists() && callID.Type != gjson.String {
			return unchanged, ErrNativeHistoryGapProjection
		}
		if calls[id] > 1 {
			return unchanged, ErrNativeHistoryGapProjection
		}
		if id != "" && calls[id] == 1 {
			continue
		}
		replacement, err := nativeGapMessage(NativeHistoryGapReceiptNotice + "\n" + string(item))
		if err != nil {
			return unchanged, err
		}
		projected.Indexes = append(projected.Indexes, i)
		projected.Fragments = append(projected.Fragments, bytes.Clone(item))
		items[i] = replacement
	}
	parts := make([][]byte, len(items))
	for i := range items {
		parts[i] = items[i]
	}
	inputBytes := append(append([]byte{'['}, bytes.Join(parts, []byte{','})...), ']')
	out, err := sjson.SetRawBytes(body, "input", inputBytes)
	if err != nil {
		return unchanged, err
	}
	for _, field := range []string{"previous_response_id", "conversation"} {
		out, err = sjson.DeleteBytes(out, field)
		if err != nil || gjson.GetBytes(out, field).Exists() {
			return unchanged, ErrNativeHistoryGapProjection
		}
	}
	projected.Body = out
	return projected, nil
}

func nativeGapMessage(text string) ([]byte, error) {
	return common.Marshal(map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": text}}})
}
