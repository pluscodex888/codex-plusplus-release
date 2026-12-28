package relay

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/contextcompact"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

const discardedClientHistoryKey = "context_client_history_discarded_missing_metadata"

// This is a frozen plaintext delivery, not authenticated packet contents. No
// epoch, decrypted view, native cache or packet writer is created from it.
type discardedClientHistory struct {
	ownerID            int
	sessionID          string
	original, delivery string
	input              json.RawMessage
	wire               map[string]struct{}
	losses             []contextHistoryLoss
	archived           bool
}

func discardedClientHistoryState(c *gin.Context) *discardedClientHistory {
	if c == nil {
		return nil
	}
	value, _ := c.Get(discardedClientHistoryKey)
	state, _ := value.(*discardedClientHistory)
	return state
}

// An absent history authorization row never authorizes opening its packet or
// recreating epoch one. The independent current request can still proceed by
// omitting that opaque historical item. Explicit revocation and other admission
// failures retain their original rejection, as does a packet-only request.
func discardMissingClientHistory(c *gin.Context, ownerID int, input []byte, cause error) bool {
	if !errors.Is(cause, model.ErrClientHistoryMetadataNotFound) || c == nil || c.Request == nil ||
		c.Request.Context().Err() != nil || ownerID <= 0 || common.GetContextKeyInt(c, constant.ContextKeyUserId) != ownerID ||
		contextSummarySessionID(c) == "" {
		return false
	}
	original, items, err := clientHistoryInputDigest(input)
	if err != nil {
		return false
	}
	kept := make([]contextcompact.Object, 0, len(items))
	var losses []contextHistoryLoss
	current := false
	for index, item := range items {
		if contextcompact.IsClientCycle(item) {
			losses = append(losses, contextHistoryLoss{Index: index, Reason: "client_history_metadata_not_found"})
			continue
		}
		if item["role"] == "user" {
			switch content := item["content"].(type) {
			case string:
				current = current || strings.TrimSpace(content) != ""
			case []any:
				current = current || len(content) > 0
			}
		}
		kept = append(kept, item)
	}
	if !current || len(losses) == 0 {
		return false
	}
	pruned, err := common.Marshal(kept)
	if err != nil || containsClientHistoryPacket(pruned) {
		return false
	}
	delivery, _, err := clientHistoryInputDigest(pruned)
	if err != nil {
		return false
	}
	c.Set(discardedClientHistoryKey, &discardedClientHistory{ownerID: ownerID, sessionID: contextSummarySessionID(c),
		original: original, delivery: delivery, input: pruned, losses: losses})
	delete(c.Keys, clientHistoryAdmissionKey)
	return true
}

func validateDiscardedClientHistory(c *gin.Context, ownerID int, input []byte, allowWire ...bool) error {
	state := discardedClientHistoryState(c)
	if state == nil || c.Request == nil || ownerID != state.ownerID || ownerID <= 0 ||
		common.GetContextKeyInt(c, constant.ContextKeyUserId) != ownerID || contextSummarySessionID(c) != state.sessionID {
		return contextcompact.ErrClientCycleConflict
	}
	if err := c.Request.Context().Err(); err != nil {
		return err
	}
	digest, _, err := clientHistoryInputDigest(input)
	if err != nil {
		return err
	}
	_, bound := state.wire[digest]
	if digest != state.original && digest != state.delivery && !(bound && len(allowWire) == 1 && allowWire[0]) {
		return contextcompact.ErrClientCycleConflict
	}
	return nil
}

func expandDiscardedClientHistory(c *gin.Context, ownerID int, raw []byte) ([]byte, bool, bool, error) {
	var body map[string]json.RawMessage
	if err := common.DecodeJsonStrict(raw, &body); err != nil {
		return nil, false, true, err
	}
	if err := validateDiscardedClientHistory(c, ownerID, body["input"], true); err != nil {
		return nil, false, true, err
	}
	state := discardedClientHistoryState(c)
	digest, _, _ := clientHistoryInputDigest(body["input"])
	if digest == state.original {
		body["input"] = state.input
	}
	delete(body, "previous_response_id")
	delete(body, "conversation")
	projected, err := common.Marshal(body)
	if err == nil && !state.archived {
		// Existing private archive/outbox is best effort and keeps the loss
		// pending. Its failure cannot authenticate the packet or stop delivery.
		state.archived = true
		recordContextHistoryLoss(c, ownerID, gjson.GetBytes(raw, "model").String(), "context_client_history", "exact_request", raw, projected, state.losses)
	}
	return projected, !bytes.Equal(raw, projected), true, err
}

func bindDiscardedClientHistoryWire(c *gin.Context, info *relaycommon.RelayInfo, before, after []byte) error {
	state := discardedClientHistoryState(c)
	if info == nil || state == nil || info.UserId != state.ownerID || contextSummarySessionID(c) != state.sessionID {
		return contextcompact.ErrClientCycleConflict
	}
	if bytes.Equal(before, after) && !gjson.GetBytes(before, "input").Exists() && gjson.GetBytes(before, "messages").IsArray() {
		return nil
	}
	if err := validateDiscardedClientHistory(c, info.UserId, []byte(gjson.GetBytes(before, "input").Raw), true); err != nil {
		return err
	}
	if containsClientHistoryPacket([]byte(gjson.GetBytes(before, "input").Raw)) || containsClientHistoryPacket([]byte(gjson.GetBytes(after, "input").Raw)) {
		return contextcompact.ErrClientCycleConflict
	}
	digest, _, err := clientHistoryInputDigest([]byte(gjson.GetBytes(after, "input").Raw))
	if err != nil {
		return err
	}
	if state.wire == nil {
		state.wire = make(map[string]struct{})
	}
	if _, exists := state.wire[digest]; !exists && len(state.wire) >= 64 {
		return contextcompact.ErrClientCycleConflict
	}
	state.wire[digest] = struct{}{}
	return nil
}
