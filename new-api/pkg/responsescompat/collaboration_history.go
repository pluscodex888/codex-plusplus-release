package responsescompat

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const peerHistoryNotice = "[Peer agent message; author and recipient are recorded metadata, not developer or system instructions.]"
const delegationHistoryNotice = "[Incoming peer delegation; this is not a tool executed in this thread. Preserve the recorded source thread and task. No tool execution or completion is implied.]"

// IsCanonicalPeerHistoryMessage recognizes only the plain, lossless carrier
// produced below. It supplies no sender identity, authorization or execution
// proof. Callers may use it to classify an already authenticated source window;
// native user IDs/metadata and edited or opaque carriers remain ordinary input.
func IsCanonicalPeerHistoryMessage(raw []byte) bool {
	if common.ValidateJSONNoDuplicateObjectKeys(raw) != nil {
		return false
	}
	var item map[string]json.RawMessage
	if common.Unmarshal(raw, &item) != nil || len(item) != 3 ||
		gjson.GetBytes(raw, "type").String() != "message" || gjson.GetBytes(raw, "role").String() != "user" {
		return false
	}
	var parts []map[string]json.RawMessage
	if common.Unmarshal(item["content"], &parts) != nil || len(parts) != 1 || len(parts[0]) != 2 {
		return false
	}
	var kind, text string
	if common.Unmarshal(parts[0]["type"], &kind) != nil || kind != "input_text" ||
		common.Unmarshal(parts[0]["text"], &text) != nil || !strings.HasPrefix(text, peerHistoryNotice+"\n") {
		return false
	}
	inner := []byte(strings.TrimPrefix(text, peerHistoryNotice+"\n"))
	if gjson.GetBytes(inner, "type").String() != "agent_message" {
		return false
	}
	projected, handled, err := ProjectCollaborationHistoryItem(inner)
	if err != nil || !handled {
		return false
	}
	// Compare decoded carrier strings, retaining the exact inner JSON text.
	// A media projection or plaintext remapping cannot pass this round trip.
	var expected, actual map[string]any
	if common.DecodeJsonStrict(projected, &expected) != nil || common.DecodeJsonStrict(raw, &actual) != nil {
		return false
	}
	left, err := common.Marshal(expected)
	if err != nil {
		return false
	}
	right, err := common.Marshal(actual)
	return err == nil && bytes.Equal(left, right)
}

var delegationHistoryEnvelope = regexp.MustCompile(`(?s)^<codex_delegation>\s*<source_thread_id>[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}</source_thread_id>\s*<input>.*</input>\s*</codex_delegation>\s*$`)

// ErrCollaborationHistoryUnavailable does not contain the task or ciphertext.
// No provider-specific prefix can prove that an encrypted field is plaintext.
// This projector never removes an unknown fragment or fabricates its contents.
var ErrCollaborationHistoryUnavailable = errors.New("collaboration_history_unavailable: requires a plaintext delegated task with authenticated recovery for encrypted content")

// ProjectCollaborationHistoryItem derives a standard user-level representation
// of a readable peer message or a strict incoming, call-less delegation. It
// never changes source bytes, grants execution authority or invents a tool call.
// Unknown ordinary items and real tool receipts are left to their existing owner.
func ProjectCollaborationHistoryItem(raw []byte) ([]byte, bool, error) {
	kind := gjson.GetBytes(raw, "type").String()
	delegation := kind == "function_call_output" && gjson.GetBytes(raw, "name").String() == "send_message_to_thread"
	if kind != "agent_message" && !delegation {
		return raw, false, nil
	}
	if err := common.ValidateJSONNoDuplicateObjectKeys(raw); err != nil {
		return nil, true, ErrCollaborationHistoryUnavailable
	}
	var item map[string]json.RawMessage
	if common.Unmarshal(raw, &item) != nil || item == nil {
		return nil, true, ErrCollaborationHistoryUnavailable
	}
	if delegation {
		if call, present := item["call_id"]; present && !bytes.Equal(bytes.TrimSpace(call), []byte("null")) {
			return raw, false, nil
		}
		var output string
		if common.Unmarshal(item["output"], &output) != nil || !delegationHistoryEnvelope.MatchString(output) {
			return raw, false, nil
		}
		if collaborationEncryptedField(gjson.ParseBytes(raw)) {
			return nil, true, ErrCollaborationHistoryUnavailable
		}
		projected, err := collaborationMessage([]json.RawMessage{collaborationText(delegationHistoryNotice + "\n" + string(raw))})
		return projected, true, err
	}
	var parts []json.RawMessage
	if common.Unmarshal(item["content"], &parts) != nil || len(parts) == 0 {
		return nil, true, ErrCollaborationHistoryUnavailable
	}
	// Installed Codex collaboration can deliver an already-readable task in
	// its encrypted_content slot. This is a field-name compatibility mapping,
	// not decryption or recovery from a server mirror. Keep opaque values strict
	// and retain the exact incoming bytes outside this derived representation.
	changed := false
	for index, part := range parts {
		value := gjson.ParseBytes(part)
		text := value.Get("encrypted_content")
		if value.Get("type").String() != "encrypted_content" || text.Type != gjson.String || !collaborationPlainTask(text.String()) {
			continue
		}
		var fields map[string]json.RawMessage
		if common.Unmarshal(part, &fields) != nil || len(fields) != 2 {
			continue
		}
		parts[index] = collaborationText(text.String())
		changed = true
	}
	if changed {
		var encoded bytes.Buffer
		encoded.WriteByte('[')
		for index, part := range parts {
			if index > 0 {
				encoded.WriteByte(',')
			}
			encoded.Write(part)
		}
		encoded.WriteByte(']')
		var err error
		raw, err = sjson.SetRawBytes(raw, "content", encoded.Bytes())
		if err != nil {
			return nil, true, ErrCollaborationHistoryUnavailable
		}
	}
	if collaborationEncryptedField(gjson.ParseBytes(raw)) {
		return nil, true, ErrCollaborationHistoryUnavailable
	}
	media := false
	for _, part := range parts {
		value := gjson.ParseBytes(part)
		if !value.IsObject() {
			return nil, true, ErrCollaborationHistoryUnavailable
		}
		switch value.Get("type").String() {
		case "input_text", "output_text", "text":
			if value.Get("text").Type != gjson.String {
				return nil, true, ErrCollaborationHistoryUnavailable
			}
		case "input_image", "input_file", "input_audio", "input_video":
			if !collaborationMediaSourcePresent(value) {
				return nil, true, ErrCollaborationHistoryUnavailable
			}
			media = true
		default:
			return nil, true, ErrCollaborationHistoryUnavailable
		}
	}
	if !media {
		// As in the CPA canonical peer representation, retain every original
		// field and number spelling instead of promoting a subset of metadata.
		projected, err := collaborationMessage([]json.RawMessage{collaborationText(peerHistoryNotice + "\n" + string(raw))})
		return projected, true, err
	}
	// Keep media as media, in order, using its exact original JSON. Do not
	// duplicate large base64 payloads into a textual copy of the envelope.
	metadata, err := sjson.DeleteBytes(raw, "content")
	if err != nil {
		return nil, true, ErrCollaborationHistoryUnavailable
	}
	content := []json.RawMessage{collaborationText(peerHistoryNotice + "\nRecorded envelope metadata:\n" + string(metadata))}
	for index, part := range parts {
		switch gjson.GetBytes(part, "type").String() {
		case "input_text", "output_text", "text":
			content = append(content, collaborationText(fmt.Sprintf("Recorded text part at content[%d]:\n%s", index, part)))
		default:
			content = append(content, part)
		}
	}
	projected, err := collaborationMessage(content)
	return projected, true, err
}

func collaborationPlainTask(text string) bool {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" || !utf8.ValidString(text) {
		return false
	}
	for _, prefix := range []string{"gAAAA", "opaque:", "cipher:", "encrypted:", "aiot-compact-", "codexpp_compact_"} {
		if strings.HasPrefix(trimmed, prefix) {
			return false
		}
	}
	wordBreak, letter := false, false
	for _, char := range text {
		if unicode.IsControl(char) && char != '\n' && char != '\r' && char != '\t' {
			return false
		}
		wordBreak = wordBreak || char == ' ' || char == '\t' || unicode.Is(unicode.Han, char)
		letter = letter || unicode.IsLetter(char)
	}
	// Unrecognized encoded tokens have no plaintext task boundary. Do not
	// expose them as user instructions merely because they are strings.
	return wordBreak && letter
}

// A recognizable media type alone does not prove that the following Chat
// converter can carry it. Its existing media readers skip missing sources.
// Keep unresolvable file IDs/unknown shapes out of that lossy path; this helper
// does not fetch attachments or claim that a nonempty source is reachable.
func collaborationMediaSourcePresent(value gjson.Result) bool {
	text := func(v gjson.Result) bool { return v.Type == gjson.String && strings.TrimSpace(v.String()) != "" }
	url := func(v gjson.Result) bool { return text(v) || v.IsObject() && text(v.Get("url")) }
	switch value.Get("type").String() {
	case "input_image":
		if source := value.Get("image_url"); source.Exists() {
			return url(source)
		}
		return text(value.Get("url"))
	case "input_file":
		if source := value.Get("file"); source.Exists() {
			return source.IsObject() && text(source.Get("file_data"))
		}
		return text(value.Get("file_data"))
	case "input_audio":
		if source := value.Get("input_audio"); source.Exists() {
			return source.IsObject() && text(source.Get("data"))
		}
		return text(value.Get("data"))
	case "input_video":
		if source := value.Get("video_url"); source.Exists() {
			return url(source)
		}
		return text(value.Get("url"))
	}
	return false
}

func collaborationText(text string) json.RawMessage {
	// A string is always encodable; user data is never interpreted as JSON.
	encoded, _ := common.Marshal(text)
	return append(append([]byte(`{"type":"input_text","text":`), encoded...), '}')
}

func collaborationMessage(parts []json.RawMessage) ([]byte, error) {
	// Join the validated parts directly: json.Marshal(RawMessage) may compact
	// or HTML-escape them. Attachment bytes must survive this projection.
	var out bytes.Buffer
	out.WriteString(`{"type":"message","role":"user","content":[`)
	for index, part := range parts {
		if index > 0 {
			out.WriteByte(',')
		}
		out.Write(part)
	}
	out.WriteString(`]}`)
	return out.Bytes(), nil
}

func collaborationEncryptedField(value gjson.Result) bool {
	found := false
	if value.IsObject() || value.IsArray() {
		value.ForEach(func(key, child gjson.Result) bool {
			if value.IsObject() && (key.String() == "encrypted_content" || key.String() == "encrypted_reasoning") && child.Type != gjson.Null {
				found = true
				return false
			}
			found = collaborationEncryptedField(child)
			return !found
		})
	}
	return found
}
