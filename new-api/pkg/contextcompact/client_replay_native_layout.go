package contextcompact

import "github.com/QuantumNous/new-api/common"

// clientReplayCoverage still requires the entire adjacent authenticated proof.
// The only alternative placement is the observed native compact reinjection:
// base, retained users, current context group, last user. Restore that group to
// its authenticated original position for comparison, never change request bytes or
// the relative order of users/context items. Legacy byte proofs stay exact.
func clientReplayCoverage(preceding []Object, proof []string, profile string) int {
	if len(proof) == 0 || len(preceding) < len(proof) {
		return 0
	}
	window := preceding[len(preceding)-len(proof):]
	digests := make([]string, len(window))
	matched := true
	for i, item := range window {
		if !replayPrefixItem(item) {
			return 0
		}
		digest, err := clientReplayItemDigest(item, profile)
		if err != nil {
			return 0
		}
		digests[i] = digest
		matched = matched && digest == proof[i]
	}
	if matched {
		return len(proof)
	}
	if !isClientNativeReplayProfile(profile) || len(window) < 4 ||
		clientNativeReplayPlacement(window[0]) != "base" || clientNativeReplayPlacement(window[len(window)-1]) != "user" {
		return 0
	}
	contextStart := len(window) - 1
	for contextStart > 1 && clientNativeReplayPlacement(window[contextStart-1]) == "context" {
		contextStart--
	}
	if contextStart == 1 || contextStart == len(window)-1 {
		return 0
	}
	for _, item := range window[1:contextStart] {
		if clientNativeReplayPlacement(item) != "user" {
			return 0
		}
	}
	// After more than one compact the authenticated source can itself contain
	// older retained users before its context group. Moving the group all the
	// way to index 1 only recognizes the first compact. Find its original slot
	// at the first digest mismatch; context and user roles are digest-bound,
	// so no sorting, omitted item or alternate user ordering is authorized.
	position := 1
	for position < contextStart && digests[position] == proof[position] {
		position++
	}
	ordered := append([]string{}, digests[:position]...)
	ordered = append(ordered, digests[contextStart:len(window)-1]...)
	ordered = append(ordered, digests[position:contextStart]...)
	ordered = append(ordered, digests[len(window)-1])
	if !clientReplacementReplayEqual(ordered, proof) {
		return 0
	}
	return len(proof)
}

// Metadata selects a known native placement, never grants permission to omit
// content: the proof above continues binding all kinds and business fields.
func clientNativeReplayPlacement(item Object) string {
	if item["type"] != "message" {
		return ""
	}
	metadata, ok := item["internal_chat_message_metadata_passthrough"].(map[string]any)
	if !ok {
		if item["role"] == "user" && item["internal_chat_message_metadata_passthrough"] == nil {
			return "user"
		}
		return ""
	}
	raw, err := common.Marshal(metadata["content_item_kinds"])
	var kinds []string
	if err != nil || common.DecodeJsonStrict(raw, &kinds) != nil || len(kinds) == 0 {
		return ""
	}
	if item["role"] == "developer" && len(kinds) == 1 && kinds[0] == "model.base_instructions" {
		return "base"
	}
	context := true
	for _, kind := range kinds {
		switch kind {
		case "generic.developer_instructions", "host_skills.instructions", "permissions.instructions", "collaboration_mode.instructions",
			"multi_agent.role_instructions", "multi_agent.mode_instructions", "multi_agent.usage_hint", "plugins.recommendations":
			context = context && item["role"] == "developer"
		case "environments.environment_context", "agents_md.instructions":
			context = context && item["role"] == "user"
		default:
			context = false
		}
	}
	if context {
		return "context"
	}
	if item["role"] != "user" {
		return ""
	}
	for _, kind := range kinds {
		if kind != "unknown" && kind != "user.text" && kind != "user.image" {
			return ""
		}
	}
	return "user"
}
