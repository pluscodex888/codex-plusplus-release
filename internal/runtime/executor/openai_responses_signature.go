package executor

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/filecompat"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/responsescompat"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/runtime/executor/helps"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/signature"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

func sanitizeOpenAIResponsesReasoningEncryptedContent(ctx context.Context, provider string, body []byte) ([]byte, error) {
	gptTarget := strings.HasPrefix(provider, "codex ") || filecompat.IsGPTTarget(gjson.GetBytes(body, "model").String())
	if gptTarget {
		target := gjson.GetBytes(body, "model").String()
		if strings.HasPrefix(provider, "codex ") {
			target = "gpt-codex"
		}
		var err error
		body, err = responsescompat.ProjectHistoryForGPT(body, target)
		if err != nil {
			return nil, err
		}
		// Only the official Codex executor reaches the ChatGPT Codex wire. Keep
		// normal OpenAI Responses requests untouched, while removing relay-owned
		// identity fields from this provider-facing copy.
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(provider)), "codex ") {
			body, err = responsescompat.FilterOfficialGPTOutbound(body, target)
			if err != nil {
				return nil, err
			}
		}
	}
	input := gjson.GetBytes(body, "input")
	if !input.Exists() || !input.IsArray() {
		return body, nil
	}
	provider = strings.TrimSpace(provider)
	if provider == "" {
		provider = "openai responses upstream"
	}

	inputItems := input.Array()
	filtered := make([]json.RawMessage, 0, len(inputItems))
	changed := false
	preserved, empty, unavailable := 0, 0, 0
	for _, item := range inputItems {
		if strings.TrimSpace(item.Get("type").String()) != "reasoning" {
			filtered = append(filtered, json.RawMessage(item.Raw))
			continue
		}

		encryptedContent := item.Get("encrypted_content")
		// The common projector intentionally leaves native summary-only and
		// unknown plaintext shapes intact. Do not run a second lossy projection.
		if gptTarget && (!encryptedContent.Exists() || encryptedContent.Type == gjson.Null || encryptedContent.Type == gjson.String && encryptedContent.Str == "") {
			filtered = append(filtered, json.RawMessage(item.Raw))
			continue
		}

		reason := ""
		switch {
		case !encryptedContent.Exists():
			reason = "encrypted_content is missing"
		case encryptedContent.Type == gjson.String:
			rawSignature := encryptedContent.String()
			if rawSignature != strings.TrimSpace(rawSignature) {
				reason = "encrypted_content has leading or trailing whitespace"
			} else if _, err := signature.InspectGPTReasoningSignature(rawSignature); err != nil {
				reason = err.Error()
			}
		case encryptedContent.Type == gjson.Null:
			reason = "encrypted_content is null"
		default:
			reason = fmt.Sprintf("encrypted_content must be a string, got %s", encryptedContent.Type.String())
		}
		if reason == "" {
			filtered = append(filtered, json.RawMessage(item.Raw))
			continue
		}

		changed = true
		// Other Responses adapters can return visible reasoning or summary
		// without a GPT replay token. The token is not portable, but its visible
		// text is history and must not disappear when the destination is GPT.
		// Project it as ordinary historical assistant text; do not manufacture
		// encrypted state, execute tools, or invoke another summarization model.
		if replacement := portableReasoningMessage(item); replacement != nil {
			filtered = append(filtered, replacement)
			preserved++
		} else {
			// A content-free placeholder carries no history. Opaque state does:
			// only its owner can restore the matching authenticated source. Never
			// send an apparently successful request with that history removed.
			opaque := false
			for _, field := range []string{"encrypted_content", "encrypted_reasoning"} {
				value := item.Get(field)
				opaque = opaque || value.Exists() && value.Type != gjson.Null && (value.Type != gjson.String || value.String() != "")
			}
			if opaque {
				unavailable++
			} else {
				empty++
			}
		}
	}
	if unavailable > 0 {
		audit, _ := json.Marshal(map[string]any{
			"event": "channel_history_conversion", "destination": provider,
			"actual_model": gjson.GetBytes(body, "model").String(), "protocol": "openai-responses",
			"action": "unrecoverable", "reason": "context_compaction_history_unavailable",
			"before_items": len(inputItems), "before_bytes": len(body),
			"source_sha256": fmt.Sprintf("%x", sha256.Sum256(body)), "unrecoverable_items": unavailable,
		})
		helps.LogWithRequestID(ctx).Warn(string(audit))
		return body, statusErr{code: http.StatusBadRequest, msg: `{"error":{"type":"invalid_request_error","code":"context_compaction_history_unavailable","message":"The destination cannot replay opaque reasoning without its matching authenticated readable history. Restore the source summary or history before sending this request.","param":"input"}}`}
	}
	if !changed {
		return body, nil
	}
	filteredJSON, errMarshal := json.Marshal(filtered)
	if errMarshal != nil {
		helps.LogWithRequestID(ctx).Debugf("%s: failed to rebuild input after dropping non-replayable reasoning: %v", provider, errMarshal)
		return body, nil
	}
	updated, errSet := sjson.SetRawBytes(body, "input", filteredJSON)
	if errSet != nil {
		helps.LogWithRequestID(ctx).Debugf("%s: failed to replace input after dropping non-replayable reasoning: %v", provider, errSet)
		return body, nil
	}
	// This is an actual pre-send projection, not a capability probe. Persist
	// fingerprints/counts only so regression can distinguish preserved text
	// from unavailable opaque state without exporting customer history.
	audit, _ := json.Marshal(map[string]any{
		"event": "channel_history_conversion", "destination": provider,
		"actual_model": gjson.GetBytes(body, "model").String(), "protocol": "openai-responses",
		"action": "portable_reasoning_projection", "before_items": len(inputItems), "after_items": len(filtered),
		"before_bytes": len(body), "after_bytes": len(updated),
		"source_sha256": fmt.Sprintf("%x", sha256.Sum256(body)), "result_sha256": fmt.Sprintf("%x", sha256.Sum256(updated)),
		"preserved_visible_items": preserved, "unrecoverable_items": 0, "empty_reasoning_items": empty,
	})
	helps.LogWithRequestID(ctx).Info(string(audit))
	return updated, nil
}

// This legacy malformed-token recovery is separate from plaintext projection.
// Retain segment boundaries and text bytes; never invent explanatory prose.
func portableReasoningMessage(item gjson.Result) json.RawMessage {
	var parts []string
	item.ForEach(func(key, value gjson.Result) bool {
		if key.Str != "content" && key.Str != "summary" || !value.IsArray() {
			return true
		}
		for _, part := range value.Array() {
			kind, text := part.Get("type").Str, part.Get("text")
			if text.Type == gjson.String && (kind == "text" || key.Str == "content" && kind == "reasoning_text" || key.Str == "summary" && kind == "summary_text") {
				parts = append(parts, "{\"type\":\"output_text\",\"text\":"+text.Raw+"}")
			}
		}
		return true
	})
	if len(parts) == 0 {
		return nil
	}
	return json.RawMessage("{\"type\":\"message\",\"role\":\"assistant\",\"content\":[" + strings.Join(parts, ",") + "]}")
}
