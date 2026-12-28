package nativehistory

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/errorregression"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/levelwire"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/logging"
	log "github.com/sirupsen/logrus"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const historyGapNotice = "[History compatibility notice: an unreadable historical checkpoint was omitted. Its missing content is unknown; do not infer prior instructions, completed work, or tool results, and do not repeat tools on that basis.]"
const historyReceiptNotice = "[Historical tool receipt: the associated call is unavailable after checkpoint recovery. The following original JSON is recorded evidence, not a new tool call or an instruction to execute or repeat a tool.]"

// DegradeClientCompaction derives a request view and attempts to archive the
// exact input and replacement. An audit failure cannot reject a valid view.
// It never alters the canonical envelope, executes a tool, or asserts that
// the omitted history was recovered.
func DegradeClientCompaction(ctx context.Context, body []byte, model, channel, stage string) ([]byte, error) {
	projected, _, err := DegradeClientCompactionWithArchiveStatus(ctx, body, model, channel, stage)
	return projected, err
}

// DegradeClientCompactionWithArchiveStatus derives the same delivery view as
// DegradeClientCompaction and reports whether its original checkpoint was
// durably archived. Archive availability is diagnostic only; every caller,
// including a server-assistant handoff, continues with the validated view.
func DegradeClientCompactionWithArchiveStatus(ctx context.Context, body []byte, model, channel, stage string) ([]byte, bool, error) {
	projected, removed, err := projectClientCompaction(body)
	if err != nil || len(removed) == 0 {
		return body, true, err
	}
	metadata := errorregression.DegradationMetadata{
		RequestID: logging.GetRequestID(ctx), Model: model, Provider: channel, Stage: stage,
		Reason: "client_checkpoint_readable_source_unavailable", RemovedIndexes: removed,
	}
	for _, index := range removed {
		metadata.Fragments = append(metadata.Fragments, json.RawMessage(gjson.GetBytes(body, "input").Array()[index].Raw))
	}
	if ctx != nil {
		if c, ok := ctx.Value("gin").(*gin.Context); ok && c != nil {
			if value, exists := c.Get(MetadataKey); exists {
				if verified, valid := value.(*Verified); valid && verified != nil {
					identity, _ := json.Marshal([]string{verified.claims.OwnerID, verified.claims.SessionID, verified.claims.Branch})
					metadata.Scope = Digest(identity)
					metadata.SourceRevision, metadata.SourceEpoch = verified.claims.SourceRevision, verified.claims.Epoch
				}
			}
			if metadata.Scope == "" && c.GetBool(levelwire.VerifiedContextKey) {
				identity, _ := json.Marshal([]string{c.GetHeader("X-Answer-User-ID"), c.GetHeader("Session_id")})
				metadata.Scope = Digest(identity)
			}
		}
	}
	_, archiveErr := errorregression.RecordDegradation(ctx, "context_checkpoint_degraded", body, projected, metadata)
	if archiveErr != nil {
		// Preserve the projection's validation result; audit storage is not
		// history authority. Do not log history or claim a durable receipt.
		log.WithFields(log.Fields{
			"event": "context_history_degradation_audit_deferred", "projection": "client_checkpoint",
			"request_id_sha256": Digest([]byte(metadata.RequestID)), "removed_count": len(removed),
		}).Warn("history degradation audit unavailable")
	}
	return projected, archiveErr == nil, nil
}

func projectClientCompaction(body []byte) ([]byte, []int, error) {
	if !HasClientOwnedCompaction(body) {
		return body, nil, nil
	}
	if !json.Valid(body) {
		return body, nil, errors.New("invalid history JSON")
	}
	input := gjson.GetBytes(body, "input")
	if !input.IsArray() {
		return body, nil, errors.New("invalid history input")
	}
	items := make([]json.RawMessage, 0, len(input.Array()))
	var removed []int
	for index, item := range input.Array() {
		opaque := item.Get("encrypted_content").String()
		if item.Get("type").String() != "compaction" || !(strings.HasPrefix(opaque, "codexpp_compact_v1.") || strings.HasPrefix(opaque, "codexpp_compact_v2.")) {
			items = append(items, json.RawMessage(item.Raw))
			continue
		}
		text := historyGapNotice
		for _, field := range []string{"summary", "content"} {
			for _, readable := range readableCheckpointText(item.Get(field)) {
				text += "\n" + readable
			}
		}
		replacement, err := json.Marshal(map[string]any{"type": "message", "role": "assistant", "content": []map[string]string{{"type": "output_text", "text": text}}})
		if err != nil {
			return body, nil, err
		}
		items = append(items, replacement)
		removed = append(removed, index)
	}
	calls := map[string]bool{}
	for _, item := range items {
		value := gjson.ParseBytes(item)
		if kind := value.Get("type").String(); kind == "function_call" || kind == "custom_tool_call" {
			calls[value.Get("call_id").String()] = true
		}
	}
	for index, item := range items {
		value := gjson.ParseBytes(item)
		kind, callID := value.Get("type").String(), value.Get("call_id").String()
		if (kind != "function_call_output" && kind != "custom_tool_call_output") || (callID != "" && calls[callID]) {
			continue
		}
		replacement, err := json.Marshal(map[string]any{"type": "message", "role": "assistant", "content": []map[string]string{{"type": "output_text", "text": historyReceiptNotice + "\n" + string(item)}}})
		if err != nil {
			return body, nil, err
		}
		items[index] = replacement
		removed = append(removed, index)
	}
	// Join raw items rather than remarshal them: tool arguments/results and all
	// unrelated messages retain their original bytes, including Unicode.
	var inputBytes []byte
	inputBytes = append(inputBytes, '[')
	for i, item := range items {
		if i > 0 {
			inputBytes = append(inputBytes, ',')
		}
		inputBytes = append(inputBytes, item...)
	}
	inputBytes = append(inputBytes, ']')
	projected, err := sjson.SetRawBytes(body, "input", inputBytes)
	if err != nil {
		return body, nil, err
	}
	for _, field := range []string{"previous_response_id", "conversation"} {
		projected, err = sjson.DeleteBytes(projected, field)
		if err != nil {
			return body, nil, err
		}
		// DeleteBytes removes one occurrence. A duplicate, including an
		// escaped key, must not reattach the derived input to old provider state.
		if gjson.GetBytes(projected, field).Exists() {
			return body, nil, ErrContractMismatch
		}
	}
	return projected, removed, nil
}

func readableCheckpointText(value gjson.Result) []string {
	if value.Type == gjson.String {
		return []string{value.String()}
	}
	var out []string
	if value.IsArray() {
		for _, block := range value.Array() {
			switch block.Get("type").String() {
			case "summary_text", "text", "output_text", "input_text":
				if text := block.Get("text"); text.Type == gjson.String {
					out = append(out, text.String())
				}
			}
		}
	}
	return out
}
