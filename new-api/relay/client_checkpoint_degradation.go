package relay

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/errorregression"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const clientCheckpointGapNotice = "[History compatibility notice: an unreadable historical checkpoint was omitted. Its missing content is unknown; do not infer prior instructions, completed work, or tool results, and do not repeat tools on that basis.]"
const clientCheckpointReceiptNotice = "[Historical tool receipt: the associated call is unavailable after checkpoint recovery. The following original JSON is recorded evidence, not a new tool call or an instruction to execute or repeat a tool.]"
const clientCheckpointDegradationReceiptsKey = "client_checkpoint_degradation_receipts"

// Optional audit availability never changes a validated delivery view.
// Cache failures as attempts too, so a single request cannot loop on storage.
type checkpointDegradationAudit struct {
	receipt  errorregression.DegradationReceipt
	deferred bool
}

// Only unmistakably desktop-owned checkpoints activate the default projection.
// Their orphan receipts become inert history; unrelated state and complete tool
// pairs retain their original bytes and semantics. A separate foreign-opaque
// mode is used only when the GPT/native provider binding is absent, so a stale
// provider checkpoint cannot turn a valid client request into a 400.
func projectClientCheckpointGaps(body []byte) ([]byte, []int, []json.RawMessage, error) {
	return projectCheckpointGaps(body, false)
}

func projectOpaqueCheckpointGaps(body []byte) ([]byte, []int, []json.RawMessage, error) {
	return projectCheckpointGaps(body, true)
}

func projectCheckpointGaps(body []byte, includeForeignOpaque bool) ([]byte, []int, []json.RawMessage, error) {
	input := gjson.GetBytes(body, "input")
	if !input.IsArray() || !gjson.ValidBytes(body) {
		return body, nil, nil, nil
	}
	var items []json.RawMessage
	if err := common.DecodeJsonStrict([]byte(input.Raw), &items); err != nil {
		return nil, nil, nil, err
	}
	indexes := []int{}
	fragments := []json.RawMessage{}
	for i, item := range items {
		checkpoint := gjson.ParseBytes(item)
		content := checkpoint.Get("encrypted_content").String()
		reasoning := checkpoint.Get("encrypted_reasoning").String()
		owned := strings.HasPrefix(content, "codexpp_compact_v1.") || strings.HasPrefix(content, "codexpp_compact_v2.")
		foreignOpaque := includeForeignOpaque && (content != "" || reasoning != "")
		if checkpoint.Get("type").String() != "compaction" || (!owned && !foreignOpaque) {
			continue
		}
		indexes = append(indexes, i)
		fragments = append(fragments, bytes.Clone(item))
		text := clientCheckpointGapNotice
		for _, field := range []string{"summary", "content"} {
			value := checkpoint.Get(field)
			if value.Type == gjson.String {
				text += "\n" + value.String()
			} else if value.IsArray() {
				for _, part := range value.Array() {
					kind, visible := part.Get("type").String(), part.Get("text")
					if visible.Type == gjson.String && (kind == "summary_text" || kind == "text" || kind == "output_text" || kind == "input_text") {
						text += "\n" + visible.String()
					}
				}
			}
		}
		replacement, err := common.Marshal(map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": text}}})
		if err != nil {
			return nil, nil, nil, err
		}
		items[i] = replacement
	}
	if len(indexes) == 0 {
		return body, nil, nil, nil
	}
	// Clearing the unusable continuation reference makes provider-held calls
	// unavailable. Preserve their receipts as non-executable history instead of
	// letting later protocol validation discard orphan tool results.
	calls := map[string]bool{}
	for _, item := range items {
		value := gjson.ParseBytes(item)
		if kind := value.Get("type").String(); kind == "function_call" || kind == "custom_tool_call" {
			calls[value.Get("call_id").String()] = true
		}
	}
	for i, item := range items {
		value := gjson.ParseBytes(item)
		kind, callID := value.Get("type").String(), value.Get("call_id").String()
		if (kind != "function_call_output" && kind != "custom_tool_call_output") || (callID != "" && calls[callID]) {
			continue
		}
		replacement, err := common.Marshal(map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": clientCheckpointReceiptNotice + "\n" + string(item)}}})
		if err != nil {
			return nil, nil, nil, err
		}
		indexes = append(indexes, i)
		fragments = append(fragments, bytes.Clone(item))
		items[i] = replacement
	}
	// Avoid re-encoding untouched messages/tool arguments. This is an attempt
	// projection only; neither BodyStorage nor the admitted source is changed.
	parts := make([][]byte, len(items))
	for i := range items {
		parts[i] = items[i]
	}
	inputBytes := append([]byte{'['}, bytes.Join(parts, []byte{','})...)
	inputBytes = append(inputBytes, ']')
	out, err := sjson.SetRawBytes(body, "input", inputBytes)
	if err != nil {
		return nil, nil, nil, err
	}
	for _, field := range []string{"previous_response_id", "conversation"} {
		out, err = sjson.DeleteBytes(out, field)
		if err != nil {
			return nil, nil, nil, err
		}
	}
	return out, indexes, fragments, nil
}

func degradeClientCheckpointHistory(c *gin.Context, info *relaycommon.RelayInfo, original, prepared []byte, admission *contextSummaryAdmission, snapshot *model.ContextSummarySnapshot, reason string) ([]byte, error) {
	return degradeCheckpointHistoryWithProjector(c, info, original, prepared, admission, snapshot, reason, projectClientCheckpointGaps)
}

func degradeOpaqueCheckpointHistory(c *gin.Context, info *relaycommon.RelayInfo, original, prepared []byte, admission *contextSummaryAdmission, snapshot *model.ContextSummarySnapshot, reason string) ([]byte, error) {
	return degradeCheckpointHistoryWithProjector(c, info, original, prepared, admission, snapshot, reason, projectOpaqueCheckpointGaps)
}

type checkpointGapProjector func([]byte) ([]byte, []int, []json.RawMessage, error)

func degradeCheckpointHistoryWithProjector(c *gin.Context, info *relaycommon.RelayInfo, original, prepared []byte, admission *contextSummaryAdmission, snapshot *model.ContextSummarySnapshot, reason string, project checkpointGapProjector) ([]byte, error) {
	if info.UserId <= 0 || c == nil || c.Request == nil {
		return nil, model.ErrContextSummaryConflict
	}
	if contextSummarySessionID(c) == "" && (c.GetHeader("X-CodexPP-Session-Id") != "" || c.GetHeader("Session_id") != "") {
		return nil, model.ErrContextSummaryConflict
	}
	projected, indexes, fragments, err := project(prepared)
	if err != nil || len(indexes) == 0 {
		return projected, err
	}
	branch := contextSummaryBranch
	if admission != nil {
		branch = admission.branch
	}
	scope := fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%d\x00%s\x00%s", info.UserId, contextSummarySessionID(c), branch))))
	meta := errorregression.DegradationMetadata{RequestID: info.RequestId, Model: info.OriginModelName, Channel: strconv.Itoa(info.ChannelId), Stage: "context_history_degradation", Reason: reason, Scope: scope, RemovedIndexes: indexes, Fragments: fragments}
	if snapshot != nil {
		meta.SourceRevision, meta.SourceEpoch = snapshot.Revision, snapshot.LifecycleEpoch
	}
	// DTO projection may omit extension fields. Prefer the intact ingress bytes
	// when they contain the same failed checkpoint set; never replace the stored
	// request itself. Ordinary and signed-raw paths share this archive identity.
	if storage, readErr := common.GetBodyStorage(c); readErr == nil {
		if ingress, readErr := storage.Bytes(); readErr == nil {
			_, ingressIndexes, ingressFragments, projectErr := project(ingress)
			if projectErr == nil && sameClientCheckpointFragments(fragments, ingressFragments) {
				original, meta.RemovedIndexes, meta.Fragments = ingress, ingressIndexes, ingressFragments
			}
		}
	}
	cacheKey := fmt.Sprintf("%x:%x:%s:%d:%d:%s:%s", sha256.Sum256(original), sha256.Sum256(projected), scope, meta.SourceRevision, meta.SourceEpoch, meta.Model, meta.Channel)
	receipts, _ := c.Get(clientCheckpointDegradationReceiptsKey)
	cache, _ := receipts.(map[string]checkpointDegradationAudit)
	audit, found := cache[cacheKey]
	if !found {
		audit.receipt, err = errorregression.RecordDegradation(c.Request.Context(), "context_checkpoint_degraded", original, projected, meta)
		audit.deferred = err != nil
		if err != nil {
			// The current instruction/tool-pair checks already produced a valid
			// projection. Missing evidence must not become another history gate.
			// Do not claim a successful archive or log its body/error details.
			if raw, marshalErr := common.Marshal(map[string]any{"event": "context_history_degradation_audit_deferred", "projection": "client_checkpoint", "request_id_sha256": fmt.Sprintf("%x", sha256.Sum256([]byte(info.RequestId))), "removed_count": len(indexes)}); marshalErr == nil {
				logger.LogWarn(c, string(raw))
			}
		}
		if cache == nil {
			cache = map[string]checkpointDegradationAudit{}
		}
		cache[cacheKey] = audit
		c.Set(clientCheckpointDegradationReceiptsKey, cache)
	}
	receipt := audit.receipt
	c.Set("codexpp_history_projection", true)
	c.Writer.Header().Del("X-AiOpenTool-Compaction-Recovery")
	if raw, marshalErr := common.Marshal(map[string]any{"event": "channel_history_conversion", "action": "degraded_checkpoint_omitted", "request_id": info.RequestId, "regression_id": receipt.ID, "regression_indexed": receipt.Indexed, "audit_deferred": audit.deferred, "reason": reason, "input_indexes": indexes, "model_requests": 0}); marshalErr == nil {
		logger.LogInfo(c, string(raw))
	}
	return projected, nil
}

func sameClientCheckpointFragments(a, b []json.RawMessage) bool {
	if len(a) != len(b) || len(a) == 0 {
		return false
	}
	for i := range a {
		if gjson.GetBytes(a[i], "type").String() != "compaction" || gjson.GetBytes(b[i], "type").String() != "compaction" {
			if !bytes.Equal(a[i], b[i]) {
				return false
			}
			continue
		}
		if gjson.GetBytes(a[i], "encrypted_content").String() != gjson.GetBytes(b[i], "encrypted_content").String() {
			return false
		}
	}
	return true
}
