package contextcompact

import (
	"bytes"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/contextsummary"
	"github.com/QuantumNous/new-api/pkg/responsescompat"
)

// This recovery does not assert that changed image bytes represent the same
// image. The current image wins. An owned readable window (including completed
// common summaries), with every retained user uniquely matched on all non-image
// business fields, may supply prior readable history and tool receipts. A ready
// summary is not expanded into its lost original text. This path never reuses
// the old native encrypted checkpoint. Without an image, recovery is restricted
// to a complete user match and unchanged runtime authority. A separately
// identified generic guidance, skill catalog and environment date use current
// bytes; the existing v1 replay proof algorithm remains unchanged.
func recoverClientImageReplay(cycle ClientCycle, prefix []Object) ([]Object, bool) {
	if cycle.Validate() != nil || !isClientNativeReplayProfile(cycle.ReplayProfile) ||
		len(prefix) < 2 || len(prefix) > len(cycle.ReplayPrefix) || clientRecoveryPlacement(prefix[0]) != "base" {
		return nil, false
	}
	if recovered, ok := recoverClientReplaySource(cycle, prefix, cycle.Common.Items, cycle.ReplayPrefix); ok {
		return recovered, true
	}
	// An older native snapshot can contain a repeated leading replay block.
	// Coalesce only proven copies of the same stable user event, then match
	// all current authority again. The authenticated cycle/proof stay intact.
	source, proof, ok := coalesceClientReplayEvents(cycle)
	if !ok {
		return nil, false
	}
	return recoverClientReplaySource(cycle, prefix, source, proof)
}

func recoverClientReplaySource(cycle ClientCycle, prefix, sourceItems []Object, replayProof []string) ([]Object, bool) {
	if len(prefix) > len(replayProof) {
		return nil, false
	}
	type sourceUser struct {
		index            int
		exact, transport []byte
	}
	sources := []sourceUser{}
	sourceRuntime := []Object{}
	unknownSourceUser := false
	peerNotices := make(map[string]bool)
	for i, item := range sourceItems {
		// The common projection retains peer reports in a reserved user-level
		// carrier. They are not human replay turns. Classify only the exact
		// projector output in this authenticated window and keep its full bytes
		// in the recovered history; never promote its contents to authority.
		if item["role"] == "user" {
			raw, err := common.Marshal(item)
			if err == nil && responsescompat.IsCanonicalPeerHistoryMessage(raw) {
				digest, err := clientReplayItemDigest(item, cycle.ReplayProfile)
				if err != nil {
					return nil, false
				}
				peerNotices[digest] = true
				continue
			}
		}
		placement := clientRecoveryPlacement(item)
		if placement == "base" || placement == "context" {
			sourceRuntime = append(sourceRuntime, item)
		} else if item["role"] == "user" && placement != "user" {
			unknownSourceUser = true
		}
		if item["role"] == "developer" && placement != "base" && placement != "context" && !isClientAbortedNotice(item) {
			return nil, false
		}
		if placement != "user" {
			continue
		}
		exact, _, ok := clientRecoveryUserKey(item, false)
		if !ok {
			return nil, false
		}
		normalized, _, ok := clientRecoveryUserKey(item, true)
		if !ok {
			return nil, false
		}
		sources = append(sources, sourceUser{i, exact, normalized})
	}
	runtime := []Object{}
	replacements := map[int]Object{}
	last := -1
	hasImage := false
	currentPeerNotices := make(map[string]int)
	for i, item := range prefix {
		if item["role"] == "user" {
			raw, err := common.Marshal(item)
			if err == nil && responsescompat.IsCanonicalPeerHistoryMessage(raw) {
				digest, err := clientReplayItemDigest(item, cycle.ReplayProfile)
				if err != nil || !peerNotices[digest] {
					return nil, false
				}
				currentPeerNotices[digest]++
				continue
			}
		}
		switch clientRecoveryPlacement(item) {
		case "base":
			if i != 0 {
				return nil, false
			}
			runtime = append(runtime, item)
		case "context":
			runtime = append(runtime, item)
		case "user":
			exact, image, ok := clientRecoveryUserKey(item, false)
			if !ok {
				return nil, false
			}
			normalized, _, ok := clientRecoveryUserKey(item, true)
			if !ok {
				return nil, false
			}
			match := -1
			count := 0
			for _, source := range sources {
				if bytes.Equal(exact, source.exact) {
					match = source.index
					count++
				}
			}
			if count == 0 {
				for _, source := range sources {
					if bytes.Equal(normalized, source.transport) {
						match = source.index
						count++
					}
				}
			}
			// Repeated captions with ambiguous identities cannot select historical
			// messages. Reordered/deleted users are not an image transport change.
			if count != 1 || match <= last {
				return nil, false
			}
			last = match
			replacements[match] = item
			hasImage = hasImage || image
		default:
			return nil, false
		}
	}
	// Native reconstruction can omit superseded runtime instructions. A
	// shorter prefix is recoverable only when every readable source user is
	// still uniquely matched in order; omitted users are real client edits.
	if len(prefix) != len(replayProof) && len(replacements) != len(sources) {
		return nil, false
	}
	if len(replacements) == 0 {
		return nil, false
	}
	if !hasImage {
		// Some native runtime kinds (for example agents_md.instructions) were
		// intentionally byte-bound by v1. Do not reinterpret that old proof or
		// reuse its native checkpoint. Authenticate the readable source and
		// require every business user and every runtime message independently.
		if unknownSourceUser || len(replacements) != len(sources) {
			return nil, false
		}
		omitted := len(replayProof) - len(prefix)
		// The client can omit an authenticated aborted-turn notice as well as
		// superseded runtime messages. Keep the notice in recovered history;
		// account only for notice hashes actually present in the replay proof.
		notices := make(map[string]bool)
		for _, item := range sourceItems {
			if isClientAbortedNotice(item) {
				if digest, err := clientReplayItemDigest(item, cycle.ReplayProfile); err == nil {
					notices[digest] = true
				}
			}
		}
		for _, digest := range replayProof {
			if peerNotices[digest] && currentPeerNotices[digest] > 0 {
				currentPeerNotices[digest]--
			} else if notices[digest] || peerNotices[digest] {
				omitted--
			}
		}
		for _, count := range currentPeerNotices {
			if count != 0 {
				return nil, false
			}
		}
		// Native reconstruction can fold one standalone model-switch notice
		// into the leading part of the current runtime message. Only identical
		// notice bytes may be coalesced; the remaining runtime authority still
		// goes through the ordinary exact/typed comparison below.
		if index := clientRecoveryCoalescedSwitchIndex(sourceRuntime, runtime); index >= 0 {
			digest, err := clientReplayItemDigest(sourceRuntime[index], cycle.ReplayProfile)
			if err != nil {
				return nil, false
			}
			for _, proof := range replayProof {
				if proof == digest {
					omitted--
				}
			}
			remaining := append([]Object{}, sourceRuntime[:index]...)
			sourceRuntime = append(remaining, sourceRuntime[index+1:]...)
		}
		if omitted < 0 || !clientRecoveryRuntimeMatches(runtime, sourceRuntime, omitted) {
			return nil, false
		}
	}
	// A current prefix cannot silently remove a proved user while selecting a
	// different older user from the archive. Preserve edits, not old authority.
	proof := make(map[string]bool, len(replayProof))
	for _, hash := range replayProof {
		proof[hash] = true
	}
	for _, source := range sources {
		hash, err := clientReplayItemDigest(sourceItems[source.index], cycle.ReplayProfile)
		if err != nil {
			return nil, false
		}
		if proof[hash] {
			if _, exists := replacements[source.index]; !exists {
				return nil, false
			}
		}
	}
	result := append([]Object{}, runtime...)
	for i, item := range sourceItems {
		placement := clientRecoveryPlacement(item)
		if placement == "base" || placement == "context" {
			continue
		}
		if current, ok := replacements[i]; ok {
			item = current
		}
		// Compact storage uses a role/content shorthand. An injected Responses
		// assistant history item needs the already-supported output_text carrier.
		// Project only our recognized summary; preserve its exact text and leave
		// the authenticated packet, caller messages and tool receipts unchanged.
		if text, ok := contextsummary.HistoricalMessageText(item); ok {
			item = Object{"type": "message", "role": "assistant", "status": "completed",
				"content": []any{Object{"type": "output_text", "text": text}}}
		}
		result = append(result, item)
	}
	if len(result) > 32768 {
		return nil, false
	}
	raw, err := common.Marshal(result)
	if err != nil || len(raw) > maxCheckpointBytes {
		return nil, false
	}
	var cloned []Object
	if common.DecodeJsonStrict(raw, &cloned) != nil {
		return nil, false
	}
	return cloned, true
}

// A single identical switch notice may move from its own historical message
// into the current runtime block. Ambiguous, malformed or changed notices do
// not grant recovery, and this comparison never changes the original packet.
func clientRecoveryCoalescedSwitchIndex(source, current []Object) int {
	index, sourceCount, currentCount := -1, 0, 0
	var sourceNotice, currentNotice []byte
	for i, item := range source {
		if notice, ok := clientRecoverySwitchNotice(item, true); ok {
			index, sourceNotice = i, notice
			sourceCount++
		}
	}
	for _, item := range current {
		if notice, ok := clientRecoverySwitchNotice(item, false); ok {
			currentNotice = notice
			currentCount++
		}
	}
	if sourceCount != 1 || currentCount != 1 || !bytes.Equal(sourceNotice, currentNotice) {
		return -1
	}
	return index
}

func clientRecoverySwitchNotice(item Object, standalone bool) ([]byte, bool) {
	if standalone {
		if id, exists := item["id"]; exists {
			value, ok := id.(string)
			if !ok || !clientReplayMessageID.MatchString(value) {
				return nil, false
			}
		}
		if status, exists := item["status"]; exists && status != "completed" {
			return nil, false
		}
	}
	if item["role"] != "developer" || clientRecoveryPlacement(item) != "context" {
		return nil, false
	}
	if _, ok := clientRecoveryRuntimeKey(item); !ok {
		return nil, false
	}
	metadata, ok := item["internal_chat_message_metadata_passthrough"].(map[string]any)
	if !ok {
		return nil, false
	}
	raw, err := common.Marshal(metadata["content_item_kinds"])
	var kinds []string
	if err != nil || common.DecodeJsonStrict(raw, &kinds) != nil || len(kinds) == 0 || kinds[0] != "model_switch.instructions" || (len(kinds) == 1) != standalone {
		return nil, false
	}
	raw, err = common.Marshal(item["content"])
	var parts []Object
	if err != nil || common.DecodeJsonStrict(raw, &parts) != nil || len(parts) != len(kinds) {
		return nil, false
	}
	text, ok := parts[0]["text"].(string)
	if !ok || text == "" || len(parts[0]) != 2 || parts[0]["type"] != "input_text" {
		return nil, false
	}
	raw, err = common.Marshal(parts[0])
	return raw, err == nil
}

// Native reconstruction can omit old runtime updates while retaining every
// business user. Match the current runtime as an unambiguous ordered subset,
// accounting for every omitted replay-prefix item. Only recognized, valid
// runtime objects may disappear. Tagged generic guidance, skill catalogs and a
// valid environment date may refresh, and the current bytes always win.
// A typed same-project refresh may also append workspace roots while keeping
// all other environment bytes. Permission/cwd edits, unknown fields, project
// switches, ambiguity and runtime reordering still reject recovery.
func clientRecoveryRuntimeMatches(current, source []Object, omitted int) bool {
	if len(current) > len(source) {
		return false
	}
	keys := make([][]byte, len(source))
	for i, item := range source {
		key, ok := clientRecoveryGenericRuntimeKey(item)
		if !ok {
			return false
		}
		keys[i] = key
	}
	if len(current) == len(source) {
		for i, item := range current {
			key, ok := clientRecoveryGenericRuntimeKey(item)
			if !ok || !bytes.Equal(key, keys[i]) && !clientRecoveryProjectContextMatches(item, source[i]) {
				return false
			}
		}
		return true
	}
	if len(source)-len(current) != omitted {
		return false
	}
	last := -1
	for _, item := range current {
		key, ok := clientRecoveryGenericRuntimeKey(item)
		if !ok {
			return false
		}
		match, count := -1, 0
		for i, sourceKey := range keys {
			if bytes.Equal(key, sourceKey) || clientRecoveryProjectContextMatches(item, source[i]) {
				match, count = i, count+1
			}
		}
		if count != 1 || match <= last {
			return false
		}
		last = match
	}
	return true
}

// Runtime kind, content, roles and unknown fields stay bound. Only valid native
// transport fields and generated message IDs may differ in this comparison.
func clientRecoveryRuntimeKey(item Object) ([]byte, bool) {
	placement := clientRecoveryPlacement(item)
	if placement != "base" && placement != "context" {
		return nil, false
	}
	raw, err := common.Marshal(item)
	var projected Object
	if err != nil || common.DecodeJsonStrict(raw, &projected) != nil {
		return nil, false
	}
	metadata, ok := projected["internal_chat_message_metadata_passthrough"].(map[string]any)
	if !ok {
		return nil, false
	}
	validation := Object{}
	for key, value := range metadata {
		if key != "content_item_kinds" {
			validation[key] = value
		}
	}
	if !validClientReplayMetadata(validation) {
		return nil, false
	}
	delete(metadata, "turn_id")
	delete(metadata, "create_time")
	if id, ok := projected["id"].(string); ok && clientReplayMessageID.MatchString(id) {
		delete(projected, "id")
	}
	if projected["role"] == "developer" && placement == "context" {
		kindsRaw, _ := common.Marshal(metadata["content_item_kinds"])
		var kinds []string
		parts, partsOK := projected["content"].([]any)
		if common.DecodeJsonStrict(kindsRaw, &kinds) == nil && len(kinds) > 1 &&
			kinds[0] == "model_switch.instructions" && partsOK && len(parts) == len(kinds) {
			notice, ok := parts[0].(map[string]any)
			text, textOK := notice["text"].(string)
			if !ok || len(notice) != 2 || notice["type"] != "input_text" || !textOK || text == "" {
				return nil, false
			}
			metadata["content_item_kinds"] = kinds[1:]
			projected["content"] = parts[1:]
		}
	}
	raw, err = common.Marshal(projected)
	return raw, err == nil
}

func clientRecoveryPlacement(item Object) string {
	if placement := clientNativeReconstructionPlacement(item); placement != "" {
		return placement
	}
	if item["type"] != "message" || item["role"] != "developer" {
		return ""
	}
	for key := range item {
		switch key {
		case "type", "role", "id", "content", "status", "internal_chat_message_metadata_passthrough":
		default:
			return ""
		}
	}
	metadata, ok := item["internal_chat_message_metadata_passthrough"].(map[string]any)
	if !ok {
		return ""
	}
	for key := range metadata {
		if key != "content_item_kinds" && key != "turn_id" && key != "create_time" {
			return ""
		}
	}
	raw, err := common.Marshal(metadata["content_item_kinds"])
	var kinds []string
	if err != nil || common.DecodeJsonStrict(raw, &kinds) != nil || len(kinds) == 0 {
		return ""
	}
	for _, kind := range kinds {
		switch kind {
		case "generic.developer_instructions", "host_skills.instructions", "permissions.instructions", "collaboration_mode.instructions",
			"multi_agent.role_instructions", "multi_agent.mode_instructions", "multi_agent.usage_hint", "plugins.recommendations", "memories.instructions", "images.resize_notice", "model_switch.instructions":
		default:
			return ""
		}
	}
	return "context"
}

func clientRecoveryUserKey(item Object, normalize bool) ([]byte, bool, bool) {
	raw, err := common.Marshal(item)
	var value Object
	if err != nil || common.DecodeJsonStrict(raw, &value) != nil || value["role"] != "user" {
		return nil, false, false
	}
	if normalize {
		if metadata, exists := value["internal_chat_message_metadata_passthrough"]; exists {
			meta, ok := metadata.(map[string]any)
			if !ok {
				return nil, false, false
			}
			// Keep all unknown metadata and kinds bound. Only transport fields vary.
			kinds, err := common.Marshal(meta["content_item_kinds"])
			var list []string
			if err != nil || common.DecodeJsonStrict(kinds, &list) != nil || len(list) == 0 {
				return nil, false, false
			}
			for _, kind := range list {
				if kind != "unknown" && kind != "user.text" && kind != "user.image" {
					return nil, false, false
				}
			}
			validation := Object{}
			for key, v := range meta {
				if key != "content_item_kinds" {
					validation[key] = v
				}
			}
			if !validClientReplayMetadata(validation) {
				return nil, false, false
			}
			delete(meta, "turn_id")
			delete(meta, "create_time")
		}
		if id, ok := value["id"].(string); ok && clientReplayMessageID.MatchString(id) {
			delete(value, "id")
		}
	}
	image := false
	if content, ok := value["content"].([]any); ok {
		for _, part := range content {
			node, ok := part.(map[string]any)
			if !ok || node["type"] != "input_image" {
				continue
			}
			url, ok := node["image_url"].(string)
			if !ok || !strings.HasPrefix(url, "data:image/") || !strings.Contains(url, ";base64,") {
				return nil, false, false
			}
			// This is a comparison-only projection, never a model input.
			node["image_url"] = "<current-inline-image>"
			image = true
		}
	}
	raw, err = common.Marshal(value)
	return raw, image, err == nil
}
