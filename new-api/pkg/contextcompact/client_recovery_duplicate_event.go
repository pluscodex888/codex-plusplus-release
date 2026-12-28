package contextcompact

import (
	"bytes"

	"github.com/QuantumNous/new-api/common"
)

// coalesceClientReplayEvents derives a readable matching view, never a new
// authenticated cycle. Native reconstruction sometimes repeats its leading
// runtime block and the exact same user event. A stable event ID plus identical
// complete user bytes proves a copy; equal text from another event does not.
// Only the authenticated replay messages are considered. Tool history, receipts
// and all later messages are retained without deduplication or execution.
func coalesceClientReplayEvents(cycle ClientCycle) ([]Object, []string, bool) {
	count := len(cycle.ReplayPrefix)
	if count == 0 || count > len(cycle.Common.Items) || len(cycle.HistoryImages) != 0 {
		return nil, nil, false
	}
	// Replay proofs contain user/developer messages, not a count of adjacent
	// source items. Returned tools and assistant output can occur between them.
	// Verify the complete ordered proof before deriving a matching view, and
	// leave every interleaved item at its original position.
	leader := make([]Object, 0, count)
	positions := make([]int, 0, count)
	for index, item := range cycle.Common.Items {
		if !replayPrefixItem(item) {
			continue
		}
		leader = append(leader, item)
		positions = append(positions, index)
		if len(leader) == count {
			break
		}
	}
	if len(leader) != count {
		return nil, nil, false
	}
	proof, err := clientReplayProof(leader, cycle.ReplayProfile)
	if err != nil || len(proof) != count {
		return nil, nil, false
	}
	for i, digest := range proof {
		if digest != cycle.ReplayPrefix[i] {
			return nil, nil, false
		}
	}
	users := make(map[string][]byte)
	runtime := make(map[string]bool)
	coalesced := make([]Object, 0, count)
	removed := make(map[int]bool)
	duplicateUsers := 0
	for index, item := range leader {
		if item["type"] != "message" {
			return nil, nil, false
		}
		for key := range item {
			switch key {
			case "type", "role", "id", "content", "status", "internal_chat_message_metadata_passthrough":
			default:
				return nil, nil, false
			}
		}
		// A proven aborted-turn notice is retained, including any warning
		// about uncertain tools. It is never a repeated runtime authority.
		if isClientAbortedNotice(item) {
			coalesced = append(coalesced, item)
			continue
		}
		switch clientRecoveryPlacement(item) {
		case "user":
			id, ok := item["id"].(string)
			if !ok || !clientReplayMessageID.MatchString(id) {
				return nil, nil, false
			}
			raw, err := common.Marshal(item)
			if err != nil {
				return nil, nil, false
			}
			if previous, exists := users[id]; exists {
				if !bytes.Equal(raw, previous) {
					return nil, nil, false
				}
				duplicateUsers++
				removed[positions[index]] = true
				continue
			}
			users[id] = raw
		case "base", "context":
			key, ok := clientRecoveryRuntimeKey(item)
			if !ok {
				return nil, nil, false
			}
			// RuntimeKey can compare a coalesced model-switch notice. Here the
			// full content is additionally bound: only transport fields differ.
			raw, err := common.Marshal([]any{string(key), item["content"]})
			if err != nil {
				return nil, nil, false
			}
			// The same authenticated event can be repeated across a catalog
			// refresh. Compare only the guidance/catalog fields already allowed
			// to refresh; permissions, modes and unknown fields remain bound.
			// All current runtime bytes are rechecked by recovery below.
			if refreshed, ok := clientRecoveryDuplicateRefreshKey(item); ok {
				raw = refreshed
			}
			if runtime[string(raw)] {
				removed[positions[index]] = true
				continue
			}
			runtime[string(raw)] = true
		default:
			return nil, nil, false
		}
		coalesced = append(coalesced, item)
	}
	if duplicateUsers == 0 {
		return nil, nil, false
	}
	proof, err = clientReplayProof(coalesced, cycle.ReplayProfile)
	if err != nil {
		return nil, nil, false
	}
	source := make([]Object, 0, len(cycle.Common.Items)-len(removed))
	for index, item := range cycle.Common.Items {
		if !removed[index] {
			source = append(source, item)
		}
	}
	return source, proof, true
}

// Narrowly coalesce a repeated runtime guidance/catalog snapshot after the
// original complete replay proof and identical user event have been verified.
// A switch notice is never masked here, even when combined with guidance.
func clientRecoveryDuplicateRefreshKey(item Object) ([]byte, bool) {
	if item["role"] != "developer" {
		return nil, false
	}
	raw, ok := clientRecoveryRuntimeKey(item)
	if !ok {
		return nil, false
	}
	// Inspect the original kinds: RuntimeKey can fold a switch notice into
	// the runtime comparison, which must not hide it from this stricter gate.
	original, err := common.Marshal(item)
	var value Object
	if err != nil || common.DecodeJsonStrict(original, &value) != nil {
		return nil, false
	}
	metadata := value["internal_chat_message_metadata_passthrough"].(map[string]any)
	kinds, ok := metadata["content_item_kinds"].([]any)
	if !ok {
		return nil, false
	}
	refresh := false
	for _, kind := range kinds {
		if kind == "model_switch.instructions" {
			return nil, false
		}
		refresh = refresh || kind == "generic.developer_instructions" || kind == "host_skills.instructions"
	}
	if !refresh {
		return nil, false
	}
	key, ok := clientRecoveryGenericRuntimeKey(item)
	return key, ok && !bytes.Equal(key, raw)
}
