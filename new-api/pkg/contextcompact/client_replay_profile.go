package contextcompact

import (
	"math"
	"regexp"
	"strconv"

	"github.com/QuantumNous/new-api/common"
)

// ClientReplayNativeMessageV1 is an explicit v5-only proof profile. It never
// changes source/response digests or the legacy replayItemDigest contract.
const ClientReplayNativeMessageV1 = "native-message-transport-v1"

// V2 recognizes the observed user/AGENTS kinds without changing any V1 hash.
// Old packets retain their original proof contract, including unknown metadata.
const ClientReplayNativeMessageV2 = "native-message-transport-v2"

var clientReplayMessageID = regexp.MustCompile(`^msg_[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func validClientReplayProfile(profile string) bool {
	return profile == "" || isClientNativeReplayProfile(profile)
}

func isClientNativeReplayProfile(profile string) bool {
	return profile == ClientReplayNativeMessageV1 || profile == ClientReplayNativeMessageV2
}

// Select V2 only at a new proof boundary that actually needs its known kinds.
// Existing cycles are never relabelled or rehashed by this selection.
func preferredClientReplayProfile(items []Object) string {
	for _, item := range items {
		metadata, ok := item["internal_chat_message_metadata_passthrough"].(map[string]any)
		if !ok || !validClientReplayMetadataForProfile(metadata, ClientReplayNativeMessageV2) {
			continue
		}
		raw, err := common.Marshal(metadata["content_item_kinds"])
		var kinds []string
		if err != nil || common.DecodeJsonStrict(raw, &kinds) != nil {
			continue
		}
		for _, kind := range kinds {
			switch kind {
			case "user.text", "user.image", "agents_md.instructions":
				return ClientReplayNativeMessageV2
			}
		}
	}
	return ClientReplayNativeMessageV1
}

// Only observed transport fields may be projected out. Unknown metadata stays
// byte-bound; it does not make an edited message eligible for deletion. Kinds
// remain bound even though timestamps, turn IDs and generated message IDs vary.
func clientReplayItemDigest(item Object, profile string) (string, error) {
	if profile == "" {
		return replayItemDigest(item)
	}
	if !isClientNativeReplayProfile(profile) || !replayPrefixItem(item) {
		return "", ErrClientCycleConflict
	}
	raw, err := common.Marshal(item)
	var projected Object
	if err != nil || common.DecodeJsonStrict(raw, &projected) != nil {
		return "", ErrClientCycleConflict
	}
	if value, exists := projected["internal_chat_message_metadata_passthrough"]; exists {
		metadata, ok := value.(map[string]any)
		if !ok || !validClientReplayMetadataForProfile(metadata, profile) {
			return replayItemDigest(item)
		}
		delete(metadata, "turn_id")
		delete(metadata, "create_time")
		if len(metadata) == 0 {
			delete(projected, "internal_chat_message_metadata_passthrough")
		}
	}
	if id, ok := projected["id"].(string); ok && clientReplayMessageID.MatchString(id) {
		delete(projected, "id")
	}
	return replayItemDigest(projected)
}

func validClientReplayMetadata(metadata map[string]any) bool {
	return validClientReplayMetadataForProfile(metadata, ClientReplayNativeMessageV1)
}

func validClientReplayMetadataForProfile(metadata map[string]any, profile string) bool {
	for key, value := range metadata {
		switch key {
		case "turn_id":
			text, ok := value.(string)
			if !ok || text == "" || len(text) > 256 {
				return false
			}
		case "create_time":
			raw, err := common.Marshal(value)
			if err != nil || len(raw) > 64 {
				return false
			}
			number, err := strconv.ParseFloat(string(raw), 64)
			if err != nil || math.IsNaN(number) || math.IsInf(number, 0) || number < 0 {
				return false
			}
		case "content_item_kinds":
			raw, err := common.Marshal(value)
			var kinds []string
			if err != nil || common.DecodeJsonStrict(raw, &kinds) != nil || len(kinds) == 0 || len(kinds) > 16 {
				return false
			}
			for _, kind := range kinds {
				switch kind {
				case "unknown", "model.base_instructions", "host_skills.instructions", "permissions.instructions",
					"collaboration_mode.instructions", "multi_agent.role_instructions", "multi_agent.mode_instructions",
					"multi_agent.usage_hint", "generic.developer_instructions", "environments.environment_context":
				case "user.text", "user.image", "agents_md.instructions":
					if profile != ClientReplayNativeMessageV2 {
						return false
					}
				default:
					return false
				}
			}
		default:
			return false
		}
	}
	return true
}

func clientReplayProof(items []Object, profile string) ([]string, error) {
	if !validClientReplayProfile(profile) {
		return nil, ErrClientCycleConflict
	}
	var proof []string
	developerCaptured := false
	for _, item := range items {
		if !replayPrefixItem(item) {
			return nil, ErrClientCycleConflict
		}
		if profile == "" && item["role"] == "developer" && developerCaptured {
			continue
		}
		developerCaptured = developerCaptured || item["role"] == "developer"
		digest, err := clientReplayItemDigest(item, profile)
		if err != nil {
			return nil, err
		}
		proof = append(proof, digest)
	}
	return proof, nil
}

// Legacy authenticated replacements must still reproduce the exact old proof
// algorithm. Only a genuinely new boundary may choose its historical profile;
// a same-cycle update cannot reinterpret or erase the carried replay contract.
func clientExpectedReplayProfile(view ClientHistoryView, expected ClientCycle, profile string) (ClientCycle, error) {
	if !validClientReplayProfile(profile) {
		return ClientCycle{}, ErrClientCycleConflict
	}
	if view.cycle != nil && expected.ID == view.cycle.ID {
		if expected.ReplayProfile != profile {
			return ClientCycle{}, ErrClientCycleConflict
		}
		return expected, nil
	}
	proof, err := clientReplayProof(view.wireReplay, profile)
	if err != nil {
		return ClientCycle{}, err
	}
	expected.ReplayProfile, expected.ReplayPrefix = profile, proof
	return expected, expected.Validate()
}
