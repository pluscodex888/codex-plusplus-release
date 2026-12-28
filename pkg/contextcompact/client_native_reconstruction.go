package contextcompact

// Unknown fields are not runtime regeneration. Do not classify arbitrary
// instruction objects as disposable context just because one kind is known.
func clientNativeReconstructionPlacement(item Object) string {
	placement := clientNativeReplayPlacement(item)
	if placement == "user" {
		return placement
	}
	for key := range item {
		switch key {
		case "type", "role", "id", "content", "status", "internal_chat_message_metadata_passthrough":
		default:
			return ""
		}
	}
	if metadata, ok := item["internal_chat_message_metadata_passthrough"].(map[string]any); ok {
		for key := range metadata {
			switch key {
			case "content_item_kinds", "turn_id", "create_time":
			default:
				return ""
			}
		}
	}
	return placement
}

// A completed standalone native compact has two different prefixes: the input
// replay proof and the retained users in its accepted output. Codex rebuilds
// runtime instructions around the latter. It may remove superseded environment
// updates, so this is not an equal-length permutation of the input proof.
// Only that authenticated output authorizes this alternative interpretation.
func clientNativeReconstructedPrefix(cycle *ClientCycle, prefix []Object) bool {
	if cycle == nil || cycle.Accepted == nil || cycle.Accepted.Mode != ClientNativeStandalone ||
		cycle.Native.Status != "ready" || !isClientNativeReplayProfile(cycle.ReplayProfile) ||
		len(prefix) < 3 || clientNativeReconstructionPlacement(prefix[0]) != "base" ||
		clientNativeReconstructionPlacement(prefix[len(prefix)-1]) != "user" {
		return false
	}
	users := []string{}
	contexts := 0
	for i, item := range prefix {
		switch clientNativeReconstructionPlacement(item) {
		case "base":
			if i != 0 {
				return false
			}
		case "context":
			contexts++
		case "user":
			digest, err := clientReplayItemDigest(item, cycle.ReplayProfile)
			if err != nil {
				return false
			}
			users = append(users, digest)
		default:
			return false
		}
	}
	if contexts == 0 || len(users) == 0 {
		return false
	}
	retained := []string{}
	compacted := false
	for i, item := range cycle.Native.Items {
		if item["type"] == "compaction" && i == len(cycle.Native.Items)-1 {
			compacted = true
			continue
		}
		switch clientNativeReconstructionPlacement(item) {
		case "base", "context":
		case "user":
			digest, err := clientReplayItemDigest(item, cycle.ReplayProfile)
			if err != nil {
				return false
			}
			retained = append(retained, digest)
		default:
			return false
		}
	}
	if !compacted || !clientReplacementReplayEqual(users, retained) {
		return false
	}
	// Native output is not allowed to invent, reorder or edit retained users.
	// They must also be an ordered subsequence of the authenticated input proof.
	matched := 0
	for _, proof := range cycle.ReplayPrefix {
		if matched < len(users) && users[matched] == proof {
			matched++
		}
	}
	return matched == len(users)
}

// Keep the original cycle immutable. The complete current prefix remains in
// the existing carry format; derive this projection again on every read. Thus
// rebind packets, task selection and the next Freeze use the same client view
// without adding a new wire format or changing paid cycle identities.
func clientProjectNativeReconstruction(cycle *ClientCycle, prefix, material []Object) ([]Object, []Object) {
	if !clientNativeReconstructedPrefix(cycle, prefix) {
		return prefix, material
	}
	runtime, retained := []Object{}, []Object{}
	for _, item := range prefix {
		if clientNativeReconstructionPlacement(item) == "user" {
			retained = append(retained, item)
		} else {
			runtime = append(runtime, item)
		}
	}
	projected := make([]Object, 0, len(material))
	seen := make(map[string]int)
	for _, item := range material {
		placement := clientNativeReconstructionPlacement(item)
		if placement == "base" || placement == "context" {
			continue
		}
		projected = append(projected, item)
		if placement == "user" {
			if digest, err := clientReplayItemDigest(item, cycle.ReplayProfile); err == nil {
				seen[digest]++
			}
		}
	}
	// A common summary/task slice may not repeat retained users verbatim. Keep
	// every current user occurrence without duplicating ones already in history.
	for _, item := range retained {
		digest, _ := clientReplayItemDigest(item, cycle.ReplayProfile)
		if seen[digest] > 0 {
			seen[digest]--
			continue
		}
		projected = append(projected, item)
	}
	return runtime, projected
}
