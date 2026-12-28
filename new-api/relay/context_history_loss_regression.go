package relay

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/errorregression"
	"github.com/gin-gonic/gin"
)

type contextHistoryLoss struct {
	Index  int    `json:"input_index"`
	Reason string `json:"reason"`
}

// Persist losses even when the current request continues successfully. The
// existing degradation store keeps pending review and an outbox if SQL fails.
// A disk/index failure must not reintroduce a history admission gate.
func recordContextHistoryLoss(c *gin.Context, userID int, modelName, stage, format string, original, projected []byte, losses []contextHistoryLoss) {
	if len(losses) == 0 {
		return
	}
	indexes := make([]int, 0, len(losses))
	for _, loss := range losses {
		if loss.Index >= 0 {
			indexes = append(indexes, loss.Index)
		}
	}
	fragment, err := common.Marshal(map[string]any{"schema": "aiot.history-loss.v1", "stage": stage, "losses": losses, "original_bytes": len(original), "projected_bytes": len(projected), "continuation": "derived_input_prepared"})
	if err != nil {
		return
	}
	owner := strconv.Itoa(userID)
	scope := sha256.Sum256([]byte(owner))
	_, err = errorregression.RecordDegradation(c.Request.Context(), "context_history_discarded", original, projected, errorregression.DegradationMetadata{
		RequestID: c.GetString(common.RequestIdKey), Model: modelName, Stage: stage, Reason: "unusable_history_discarded", EvidenceFormat: format,
		Scope: hex.EncodeToString(scope[:]), RegisteredUserID: owner, UserIDSource: "authenticated_relay", RemovedIndexes: indexes, Fragments: []json.RawMessage{fragment},
	})
	if err != nil {
		logContextCompactionSkip(c, modelName, -1, "", "context_history_loss_archive_unavailable", nil)
	}
}
