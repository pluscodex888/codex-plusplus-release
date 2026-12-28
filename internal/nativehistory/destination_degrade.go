package nativehistory

import (
	"bytes"
	"context"
	"encoding/json"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/errorregression"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/levelwire"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/logging"
	log "github.com/sirupsen/logrus"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// DegradeUnavailableNativeHistory is the last physical-destination boundary,
// after authenticated readable/gap projections have already been attempted.
// The operator authorizes using the readable current request when GPT state
// cannot be represented by the configured foreign destination. This is not a
// completed-source witness or a new fallback route. Signed proof conflicts are
// rejected by the caller before this function is reached.
func DegradeUnavailableNativeHistory(ctx context.Context, body []byte, model, provider string) ([]byte, bool, error) {
	if ctx == nil {
		return body, false, nil
	}
	if err := ctx.Err(); err != nil {
		return body, false, err
	}
	c, ok := ctx.Value("gin").(*gin.Context)
	if !ok || c == nil || c.Request == nil {
		return body, false, nil
	}
	var scopeParts []string
	if principal := c.GetString("userApiKey"); principal != "" {
		// AuthMiddleware owns this context value. Direct authenticated callers
		// need no signed pool sidecar to derive their own current request. Never
		// use an unverified owner/session header to load or claim stored history.
		scopeParts = []string{"authenticated-request", Digest([]byte(principal)), logging.GetRequestID(ctx), Digest(body)}
	} else if c.GetBool(levelwire.VerifiedContextKey) && c.GetHeader("X-Answer-User-ID") != "" {
		scopeParts = []string{c.GetHeader("X-Answer-User-ID"), c.GetHeader("Session_id")}
	} else {
		return body, false, nil
	}
	if len(scopeParts) == 2 && scopeParts[1] == "" {
		// Ordinary API callers need not supply a conversation ID. This path
		// never reads stored history: it archives only the current request's
		// bytes, so a signed, matching request ID provides a narrower scope.
		// Do not trust an unsigned header or borrow another request's identity.
		requestID := c.GetHeader("X-Client-Request-Id")
		if requestID == "" || requestID != logging.GetRequestID(ctx) {
			return body, false, nil
		}
		scopeParts = []string{"request", scopeParts[0], requestID}
	}
	projected, err := projectUnavailableNativeHistory(body)
	if err != nil || len(projected.Indexes) == 0 {
		return body, false, err
	}
	scope, _ := json.Marshal(scopeParts)
	_, err = errorregression.RecordDegradation(ctx, "context_native_history_degraded", body, projected.Body, errorregression.DegradationMetadata{
		RequestID: logging.GetRequestID(ctx), Model: model, Provider: provider,
		Stage: "physical_native_history_unavailable", Reason: "destination_native_state_unavailable",
		Scope: Digest(scope), RemovedIndexes: projected.Indexes, Fragments: projected.Fragments,
	})
	if err != nil {
		// The request's usable history is independent of diagnostic storage.
		// Keep the missing receipt visible without logging customer content.
		log.WithFields(log.Fields{"event": "context_history_degradation_audit_deferred",
			"projection": "physical_native_history", "request_id_sha256": Digest([]byte(logging.GetRequestID(ctx))),
			"removed_count": len(projected.Indexes)}).Warn("history degradation audit unavailable")
	}
	if err := ctx.Err(); err != nil {
		return body, false, err
	}
	return projected.Body, true, nil
}

func projectUnavailableNativeHistory(body []byte) (NativeHistoryGapProjection, error) {
	unchanged := NativeHistoryGapProjection{Body: body}
	// Match the existing server-assistant multipart JSON part budget. Images
	// can make a valid accepted history larger than the former 32 MiB limit.
	// Signed sidecar limits remain independent and unchanged. Diagnostic
	// capture has its own budget; its failure cannot reject usable history.
	if len(body) > maxProjectionBodyBytes {
		return unchanged, ErrProjectionTooLarge
	}
	if validateGapJSONBounded(body, maxProjectionBodyBytes) != nil {
		return unchanged, ErrContractMismatch
	}
	input := gjson.GetBytes(body, "input")
	if !input.IsArray() || len(input.Array()) > 4096 {
		return unchanged, ErrUnavailable
	}
	items := make([]json.RawMessage, 0, len(input.Array()))
	projection := NativeHistoryGapProjection{}
	for i, item := range input.Array() {
		raw := json.RawMessage(item.Raw)
		kind := item.Get("type").String()
		if kind == "compaction" || kind == "reasoning" && (item.Get("encrypted_content").Exists() || item.Get("encrypted_reasoning").Exists()) {
			if !RecognizedNativeHistoryGapItem(raw) {
				// Unknown/in-progress state is not a reviewed historical fragment.
				return unchanged, ErrUnavailable
			}
			visible, err := sjson.DeleteBytes(raw, "encrypted_content")
			if err == nil {
				visible, err = sjson.DeleteBytes(visible, "encrypted_reasoning")
			}
			if err != nil {
				return unchanged, err
			}
			replacement, err := nativeGapMessage(NativeHistoryGapNotice + "\n" + string(visible))
			if err != nil {
				return unchanged, err
			}
			projection.Indexes = append(projection.Indexes, i)
			projection.Fragments = append(projection.Fragments, bytes.Clone(raw))
			raw = replacement
		}
		items = append(items, raw)
	}
	if len(projection.Indexes) == 0 {
		return unchanged, nil
	}
	calls := map[string]int{}
	for _, raw := range items {
		item := gjson.ParseBytes(raw)
		if kind := item.Get("type").String(); kind == "function_call" || kind == "custom_tool_call" {
			calls[item.Get("call_id").String()]++
		}
	}
	for i, raw := range items {
		item := gjson.ParseBytes(raw)
		kind, id := item.Get("type").String(), item.Get("call_id")
		if kind != "function_call_output" && kind != "custom_tool_call_output" {
			continue
		}
		if id.Exists() && id.Type != gjson.String || calls[id.String()] > 1 {
			return unchanged, ErrContractMismatch
		}
		if id.String() != "" && calls[id.String()] == 1 {
			continue
		}
		replacement, err := nativeGapMessage(NativeHistoryGapReceiptNotice + "\n" + string(raw))
		if err != nil {
			return unchanged, err
		}
		projection.Indexes = append(projection.Indexes, i)
		projection.Fragments = append(projection.Fragments, bytes.Clone(raw))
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
	for _, key := range []string{"previous_response_id", "conversation"} {
		out, err = sjson.DeleteBytes(out, key)
		if err != nil || gjson.GetBytes(out, key).Exists() {
			return unchanged, ErrContractMismatch
		}
	}
	projection.Body = out
	return projection, nil
}
