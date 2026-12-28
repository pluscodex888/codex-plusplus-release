package helps

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/signature"
	"github.com/tidwall/gjson"
)

type responsesHistoryUnavailable struct{}

func (responsesHistoryUnavailable) StatusCode() int { return http.StatusBadRequest }
func (responsesHistoryUnavailable) Error() string {
	return `{"error":{"type":"invalid_request_error","code":"context_compaction_history_unavailable","message":"The destination cannot represent opaque history without a matching authenticated readable summary or source. Restore that history before translating this request.","param":"input"}}`
}

func portableOpaqueReasoningCanBeMarkedUnavailable(model, kind string) bool {
	if kind != "reasoning" {
		return false
	}
	name := strings.ToLower(strings.TrimSpace(model))
	return strings.HasPrefix(name, "glm-") || name == "glm" || strings.HasPrefix(name, "deepseek-") || name == "deepseek"
}

// RequireResponsesHistoryForTranslation runs at the physical executor before a
// lossy protocol translator. It is not a capability observer or route selector.
// Readable history may be projected; opaque state must have a native replay
// representation. The owning service, not this boundary, restores durable data.
func RequireResponsesHistoryForTranslation(ctx context.Context, source, destination, model string, body []byte) error {
	if source != "openai-response" && source != "codex" || destination != "openai" && destination != "gemini" {
		return nil
	}
	input := gjson.GetBytes(body, "input")
	for index, item := range input.Array() {
		kind := item.Get("type").String()
		if kind != "reasoning" && kind != "compaction" {
			continue
		}
		visible := false
		for _, field := range []string{"content", "summary"} {
			for _, part := range item.Get(field).Array() {
				typ, text := part.Get("type").String(), part.Get("text")
				if text.Type == gjson.String && strings.TrimSpace(text.String()) != "" && (typ == "text" || field == "content" && typ == "reasoning_text" || field == "summary" && typ == "summary_text" || destination == "gemini" && typ == "") {
					visible = true
				}
			}
		}
		if kind == "reasoning" && visible {
			continue
		}
		unavailable := kind == "compaction" // Neither translator can expand checkpoints.
		for _, field := range []string{"encrypted_content", "encrypted_reasoning"} {
			value := item.Get(field)
			if !value.Exists() || value.Type == gjson.Null || value.Type == gjson.String && value.String() == "" {
				continue
			}
			if kind == "reasoning" && field == "encrypted_content" && value.Type == gjson.String && destination == "gemini" {
				if decision := signature.DecideSignatureCompatibility(signature.SignatureProviderGemini, value.String(), signature.SignatureBlockKindGeminiModelPart); decision.Compatible {
					continue
				}
			}
			unavailable = true
		}
		if !unavailable {
			continue
		}
		// GLM and DeepSeek Chat-compatible request translators already emit the explicit
		// `[reasoning unavailable]` marker for an opaque reasoning item. Permit
		// that narrow, auditable projection so a GPT session can continue on GLM
		// when no readable provider summary exists. Compaction checkpoints remain
		// hard failures because a marker cannot stand in for their state.
		if portableOpaqueReasoningCanBeMarkedUnavailable(model, kind) {
			audit, _ := json.Marshal(map[string]any{
				"event": "channel_history_conversion", "action": "portable_placeholder",
				"reason": "opaque_reasoning_explicitly_marked_unavailable", "actual_model": model,
				"protocol": destination, "input_index": index, "before_items": len(input.Array()), "before_bytes": len(body),
				"source_sha256": fmt.Sprintf("%x", sha256.Sum256(body)),
			})
			LogWithRequestID(ctx).Warn(string(audit))
			continue
		}
		audit, _ := json.Marshal(map[string]any{
			"event": "channel_history_conversion", "action": "unrecoverable",
			"reason": "context_compaction_history_unavailable", "actual_model": model,
			"protocol": destination, "input_index": index, "before_items": len(input.Array()), "before_bytes": len(body),
			"source_sha256": fmt.Sprintf("%x", sha256.Sum256(body)),
		})
		LogWithRequestID(ctx).Warn(string(audit))
		return responsesHistoryUnavailable{}
	}
	return nil
}
