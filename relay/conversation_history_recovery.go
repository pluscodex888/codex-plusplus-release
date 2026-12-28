package relay

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/pkg/responsescompat"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
)

// historyDiagnosticForLog keeps only the stable correlation metadata. The
// diagnostic builder also carries a bounded, redacted Text preview for local
// debugging, but request-path history audits must never emit history or tool
// payload text (redacted or otherwise).
func historyDiagnosticForLog(diagnostic common.HistoryDiagnostic) common.HistoryDiagnostic {
	diagnostic.Text = ""
	return diagnostic
}

// Body diagnostics are sanitized at the point of removal. Loader error strings
// and unrelated retained messages are never added to this record.
func logConversationHistoryDrop(c *gin.Context, info *relaycommon.RelayInfo, index int, kind, id, reason string, diagnostic ...responsescompat.HistoryDrop) {
	if len(id) > 160 {
		id = id[:160]
	}
	if len(kind) > 80 {
		kind = kind[:80]
	}
	record := map[string]any{"event": "conversation_history_item_skipped", "input_index": index, "item_type": kind, "item_id": id, "reason": reason}
	if len(diagnostic) > 0 {
		record["field"] = diagnostic[0].Field
		record["body"] = historyDiagnosticForLog(diagnostic[0].Body)
	}
	if info != nil {
		record["request_id"] = info.RequestId
		record["model"] = info.OriginModelName
		if info.ChannelMeta != nil {
			record["channel_id"] = info.ChannelId
		}
	}
	if data, err := common.Marshal(record); err == nil {
		logger.LogWarn(c, string(data))
	}
}

func recoverConversationHistory(c *gin.Context, info *relaycommon.RelayInfo, body []byte) ([]byte, error) {
	if c != nil && c.GetBool(contextCompactionNativeRound) {
		return body, nil
	}
	body, err := projectCompletedConversationHistory(c, info, body)
	if err != nil {
		return nil, err
	}
	return recoverProviderConversationHistory(c, info, body)
}

// recoverProviderConversationHistory operates on a source-checked destination
// copy. It does not compare a provider-facing representation with canonical
// source history a second time.
func recoverProviderConversationHistory(c *gin.Context, info *relaycommon.RelayInfo, body []byte) ([]byte, error) {
	if c != nil && c.GetBool(contextCompactionNativeRound) {
		return body, nil
	}
	if deferNativeHistoryToCPA(c, info, body) {
		return body, nil
	}
	models := responseTargetModels(info, body)
	recovered, drops, err := responsescompat.RecoverHistoryWithAudit(body, models...)
	// Validate the destination's derived view after unavailable foreign history
	// has been omitted. The immutable ingress remains available to other targets.
	if err == nil {
		err = validateNativeCheckpointDestination(info, recovered)
	}
	if err == nil {
		err = bindClientHistoryWireTransform(c, info, body, recovered)
	}
	if err == nil {
		recordUnavailableHistoryProjection(c, info, body, recovered, drops)
	}
	for _, drop := range drops {
		id := drop.ID
		if id == "" {
			id = drop.CallID
		}
		logConversationHistoryDrop(c, info, drop.Index, drop.Type, id, drop.Reason, drop)
	}
	return recovered, err
}
