package relay

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/pkg/errorregression"
	"github.com/QuantumNous/new-api/pkg/responsescompat"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

// A successful delivery is not closure of the omitted historical state. Keep
// exact source fragments in the private regression archive, never ordinary logs.
// Archive failure remains diagnostic and cannot become a history admission gate.
func recordUnavailableHistoryProjection(c *gin.Context, info *relaycommon.RelayInfo, original, projected []byte, drops []responsescompat.HistoryDrop) {
	if c == nil || c.Request == nil || info == nil || info.UserId <= 0 {
		return
	}
	input := gjson.GetBytes(original, "input").Array()
	indexes := []int{}
	fragments := []json.RawMessage{}
	seen := map[int]bool{}
	for _, drop := range drops {
		switch drop.Reason {
		case "history_compaction_unavailable", "history_reasoning_unavailable", "history_compaction_readable_text_preserved", "history_compaction_unavailable_marked", "history_reasoning_unavailable_marked", "history_agent_message_encrypted_part_unavailable", "history_agent_message_unavailable":
			if drop.Index >= 0 && drop.Index < len(input) && !seen[drop.Index] {
				seen[drop.Index] = true
				indexes = append(indexes, drop.Index)
				fragments = append(fragments, json.RawMessage(input[drop.Index].Raw))
			}
		}
	}
	if len(indexes) == 0 {
		return
	}
	channelID := ""
	if info.ChannelMeta != nil {
		channelID = strconv.Itoa(info.ChannelId)
	}
	scope := fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%d\x00%s\x00%s", info.UserId, contextSummarySessionID(c), contextSummaryBranch))))
	receipt, err := errorregression.RecordDegradation(c.Request.Context(), "context_unavailable_history_omitted", original, projected, errorregression.DegradationMetadata{Scope: scope, RequestID: info.RequestId, Model: info.OriginModelName, Channel: channelID, Stage: "context_history_degradation", Reason: "unreadable_provider_history_omitted", EvidenceFormat: "rendered_request", RemovedIndexes: indexes, Fragments: fragments})
	if err != nil {
		logContextCompactionSkip(c, info.OriginModelName, -1, "", "context_history_loss_archive_unavailable", nil)
		return
	}
	if raw, e := common.Marshal(map[string]any{"event": "channel_history_conversion", "action": "unavailable_history_omitted", "request_id": info.RequestId, "input_indexes": indexes, "regression_id": receipt.ID, "regression_indexed": receipt.Indexed, "model_requests": 0}); e == nil {
		logger.LogInfo(c, string(raw))
	}
}
