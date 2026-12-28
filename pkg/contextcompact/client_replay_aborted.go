package contextcompact

import "github.com/QuantumNous/new-api/common"

// Native compact retains user messages and reinjects runtime context, but can
// omit the synthetic notice about an aborted turn. Only a notice present in
// authenticated readable material may account for a missing proof entry. The
// full notice stays in that material (including warnings about partial tools);
// this only recognizes the smaller client replay, never deletes source data.
func clientReplayWithoutAbortedNotice(preceding []Object, proof []string, profile string, authenticated []Object) int {
	if !isClientNativeReplayProfile(profile) || len(proof) == 0 || len(preceding) == 0 {
		return 0
	}
	known := make(map[string]bool)
	for _, item := range authenticated {
		if !isClientAbortedNotice(item) {
			continue
		}
		if digest, err := clientReplayItemDigest(item, profile); err == nil {
			known[digest] = true
		}
	}
	filtered := make([]string, 0, len(proof))
	for _, digest := range proof {
		if !known[digest] {
			filtered = append(filtered, digest)
		}
	}
	if len(filtered) == 0 || len(filtered) == len(proof) {
		return 0
	}
	return clientReplayCoverage(preceding, filtered, profile)
}

func isClientAbortedNotice(item Object) bool {
	if item["type"] != "message" || item["role"] != "developer" {
		return false
	}
	metadata, ok := item["internal_chat_message_metadata_passthrough"].(map[string]any)
	if !ok {
		return false
	}
	raw, err := common.Marshal(metadata["content_item_kinds"])
	var kinds []string
	if err != nil || common.DecodeJsonStrict(raw, &kinds) != nil || len(kinds) != 1 || kinds[0] != "generic.turn_aborted" {
		return false
	}
	for key := range item {
		switch key {
		case "type", "role", "id", "content", "status", "internal_chat_message_metadata_passthrough":
		default:
			return false
		}
	}
	for key := range metadata {
		if key != "content_item_kinds" && key != "turn_id" && key != "create_time" {
			return false
		}
	}
	return true
}
