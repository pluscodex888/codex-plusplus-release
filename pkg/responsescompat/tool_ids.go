// Package responsescompat preserves portable Responses identities across
// providers whose Chat/function wire format differs from the client format.
package responsescompat

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// InternalInputItemRemoval identifies an internal orchestration item removed
// before a provider-facing Responses request. These items are not part of the
// public Responses schema and must never be sent to a model endpoint.
type InternalInputItemRemoval struct {
	Index int    `json:"index"`
	Type  string `json:"type"`
}

// StripInternalResponsesItemsWithAudit projects native additional_tools into
// the provider-neutral current catalog, then removes those input control items.
// They are real native declarations, not disposable private history. Every
// other item remains byte-preserved and in order; native/raw delivery is owned
// by its existing separate route and retains the original caller request.
func StripInternalResponsesItemsWithAudit(body []byte) ([]byte, []InternalInputItemRemoval, error) {
	input := gjson.GetBytes(body, "input")
	if !input.IsArray() {
		return body, nil, nil
	}
	var removals []InternalInputItemRemoval
	for index, item := range input.Array() {
		if item.Get("type").String() == "additional_tools" {
			removals = append(removals, InternalInputItemRemoval{Index: index, Type: "additional_tools"})
		}
	}
	if len(removals) == 0 {
		return body, nil, nil
	}
	body = projectInlineToolCatalog(body)
	// Delete from the end so the original indexes remain valid and the
	// surviving item order is not changed.
	for index := len(removals) - 1; index >= 0; index-- {
		var err error
		body, err = sjson.DeleteBytes(body, "input."+strconv.Itoa(removals[index].Index))
		if err != nil {
			return nil, nil, err
		}
	}
	return body, removals, nil
}

// ToolItemID repairs only the Responses item identity. call_id is a separate
// identity shared by a call and its result and must never be rewritten here.
// Matching native IDs and absent optional IDs are preserved. Prefix swaps are
// reversible so custom -> function -> custom does not keep changing identity.
func ToolItemID(kind, id string) string {
	prefix := ""
	switch kind {
	case "custom_tool_call":
		prefix = "ctc_"
	case "function_call":
		prefix = "fc_"
	default:
		return id
	}
	if id == "" || strings.HasPrefix(id, prefix) && len(id) > len(prefix) && portableIDReason(id) == "" {
		return id
	}
	for _, previous := range []string{"ctc_", "fc_"} {
		if strings.HasPrefix(id, previous) && len(id) > len(previous) && portableIDReason(id) == "" {
			candidate := prefix + strings.TrimPrefix(id, previous)
			if len(candidate) <= 64 {
				return candidate
			}
		}
	}
	// Arbitrary IDs from Chat providers may contain punctuation or be too long
	// for the Responses provider. A stable bounded digest retains their identity.
	digest := sha256.Sum256([]byte(id))
	return prefix + hex.EncodeToString(digest[:16])
}

// NormalizeRequestToolIDs is the final Responses request compatibility boundary,
// including old client histories and passthrough requests. Patch only explicit
// function/custom item IDs and invalid nonempty call IDs (both sides together).
// Tool payloads, legal call IDs, unknown fields, opaque provider references,
// absent IDs and legal OpenAI requests remain byte-for-byte intact.
func NormalizeRequestToolIDs(body []byte) ([]byte, error) {
	normalized, _, err := NormalizeRequestToolIDsWithAudit(body)
	return normalized, err
}

type ToolIDRepair struct {
	Index      int    `json:"index"`
	Type       string `json:"type"`
	Field      string `json:"field"`
	Original   string `json:"original"`
	Normalized string `json:"normalized"`
	Reason     string `json:"reason"`
}

// NormalizeRequestToolIDsWithAudit reports each changed field for the caller's
// request-correlated conversion log. It never logs payloads from this package.
func NormalizeRequestToolIDsWithAudit(body []byte) ([]byte, []ToolIDRepair, error) {
	input := gjson.GetBytes(body, "input")
	if !input.IsArray() {
		return body, nil, nil
	}
	items := input.Array()
	used := make(map[string]bool, len(items))
	usedCallIDs := make(map[string]bool, len(items))
	callIDMap := make(map[string]string)
	callIDReasons := make(map[string]string)
	var repairs []ToolIDRepair
	for _, item := range items {
		if id := item.Get("id"); id.Type == gjson.String && id.String() != "" {
			used[id.String()] = true
		}
		if callID := item.Get("call_id"); callID.Type == gjson.String && callID.String() != "" {
			usedCallIDs[callID.String()] = true
		}
	}
	for index, item := range items {
		kind := item.Get("type").String()
		id := item.Get("id")
		// Older Chat bridges emitted chatcmpl-..._message/_reasoning IDs.
		// They are local history items, not provider-owned Responses objects.
		// Repair only this known synthetic spelling when switching to GPT;
		// leave native IDs, opaque references and all message content intact.
		if id.Type == gjson.String {
			if normalized := legacyChatHistoryID(kind, id.String(), used); normalized != id.String() {
				var err error
				body, err = sjson.SetBytes(body, "input."+strconv.Itoa(index)+".id", normalized)
				if err != nil {
					return nil, nil, err
				}
				repairs = append(repairs, ToolIDRepair{Index: index, Type: kind, Field: "id", Original: id.String(), Normalized: normalized, Reason: "legacy_chat_history_prefix"})
			}
		}
		if id.Type == gjson.String && ToolItemID(kind, id.String()) != id.String() {
			normalized := UniqueToolItemID(kind, id.String(), used)
			reason := portableIDReason(id.String())
			if reason == "" {
				reason = "wrong_type_prefix"
			}
			if normalized != ToolItemID(kind, id.String()) {
				reason += ",collision"
			}
			var err error
			body, err = sjson.SetBytes(body, "input."+strconv.Itoa(index)+".id", normalized)
			if err != nil {
				return nil, nil, err
			}
			repairs = append(repairs, ToolIDRepair{Index: index, Type: kind, Field: "id", Original: id.String(), Normalized: normalized, Reason: reason})
		}
		switch kind {
		case "function_call", "custom_tool_call", "function_call_output", "custom_tool_call_output":
		default:
			continue
		}
		callID := item.Get("call_id")
		if callID.Type != gjson.String || callID.String() == "" || portableIDReason(callID.String()) == "" {
			continue
		}
		original := callID.String()
		normalized, exists := callIDMap[original]
		if !exists {
			digest := sha256.Sum256([]byte(original))
			normalized = "call_" + hex.EncodeToString(digest[:16])
			reason := portableIDReason(original)
			if usedCallIDs[normalized] {
				reason += ",collision"
			}
			for suffix := 0; usedCallIDs[normalized]; suffix++ {
				digest = sha256.Sum256([]byte(original + "\x00" + strconv.Itoa(suffix)))
				normalized = "call_" + hex.EncodeToString(digest[:16])
			}
			usedCallIDs[normalized] = true
			callIDMap[original], callIDReasons[original] = normalized, reason
		}
		var err error
		body, err = sjson.SetBytes(body, "input."+strconv.Itoa(index)+".call_id", normalized)
		if err != nil {
			return nil, nil, err
		}
		repairs = append(repairs, ToolIDRepair{Index: index, Type: kind, Field: "call_id", Original: original, Normalized: normalized, Reason: callIDReasons[original]})
	}
	return body, repairs, nil
}

func legacyChatHistoryID(kind, id string, used map[string]bool) string {
	prefix, suffix := "", ""
	switch kind {
	case "message":
		prefix, suffix = "msg_", "_message"
	case "reasoning":
		prefix, suffix = "rs_", "_reasoning"
	default:
		return id
	}
	if !strings.HasPrefix(id, "chatcmpl-") || !strings.HasSuffix(id, suffix) {
		return id
	}
	digest := sha256.Sum256([]byte(kind + "\x00" + id))
	candidate := prefix + hex.EncodeToString(digest[:16])
	for index := 0; used[candidate]; index++ {
		digest = sha256.Sum256([]byte(kind + "\x00" + id + "\x00" + strconv.Itoa(index)))
		candidate = prefix + hex.EncodeToString(digest[:16])
	}
	used[candidate] = true
	return candidate
}

// Responses call IDs are limited to 64 bytes, as enforced by the existing
// Codex relay. A conservative portable spelling also avoids provider-specific
// rejection of spaces, control characters, Unicode or separators in opaque IDs.
func portableIDReason(id string) string {
	if len(id) > 64 {
		return "length"
	}
	for _, char := range []byte(id) {
		if !(char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || char >= '0' && char <= '9' || char == '_' || char == '-') {
			return "invalid_characters"
		}
	}
	return ""
}

// UniqueToolItemID allocates a typed ID without collapsing distinct native
// fc_x and ctc_x items when both are rendered as function calls. A stream caller
// must retain the returned identity for all later events of the same item.
func UniqueToolItemID(kind, id string, used map[string]bool) string {
	candidate := ToolItemID(kind, id)
	if candidate == "" {
		return ""
	}
	prefix := "fc_"
	if kind == "custom_tool_call" {
		prefix = "ctc_"
	}
	for suffix := 0; used[candidate]; suffix++ {
		digest := sha256.Sum256([]byte(kind + "\x00" + id + "\x00" + strconv.Itoa(suffix)))
		candidate = prefix + hex.EncodeToString(digest[:16])
	}
	used[candidate] = true
	return candidate
}
