package relay

import (
	"encoding/json"
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/contextcompact"
)

// contextSummaryWireSize contains representation measurements only. A smaller
// wire does not prove source authority, a valid summary, or provider capacity.
type contextSummaryWireSize struct {
	OriginalInputBytes  int
	CheckpointBytes     int
	ReplayedPrefixBytes int
	FinalInputBytes     int
	OriginalItems       int
	ReplayedPrefixItems int
}

// checkContextSummaryWireReduction compares the original legal client input
// against the entire next-turn representation: actual replayed prefix plus the
// final sealed checkpoint. The caller must capture originalInput before any
// history recovery/projection and supply the prefix the client actually replays.
// This helper neither authenticates/decrypts checkpoints nor predicts that
// prefix. It never deduplicates records or changes the caller's data.
func checkContextSummaryWireReduction(originalInput json.RawMessage, checkpoint contextcompact.Object, replayedPrefix []contextcompact.Object) (contextSummaryWireSize, error) {
	var sizes contextSummaryWireSize
	invalidInput := errors.New("context_summary_v2_wire_input_invalid")
	if len(originalInput) == 0 || len(originalInput) > 16<<20 {
		return sizes, invalidInput
	}
	var original []contextcompact.Object
	if err := common.DecodeJsonStrict(originalInput, &original); err != nil || len(original) == 0 {
		return sizes, invalidInput
	}
	for index, item := range original {
		if len(item) == 0 {
			return sizes, invalidInput
		}
		if item["type"] == "compaction_trigger" && index != len(original)-1 {
			return sizes, invalidInput
		}
	}
	if original[len(original)-1]["type"] == "compaction_trigger" {
		original = original[:len(original)-1]
	}
	if len(original) == 0 {
		return sizes, invalidInput
	}
	originalWire, err := common.Marshal(original)
	if err != nil {
		return sizes, invalidInput
	}
	// Validate only the representation shape. Cryptographic ownership and the
	// complete codec schema are the authenticated producer/reader's contract.
	content, ok := checkpoint["encrypted_content"].(string)
	if checkpoint["type"] != "compaction" || !ok || strings.TrimSpace(content) == "" {
		return sizes, errors.New("context_summary_v2_wire_checkpoint_invalid")
	}
	prefix := make([]contextcompact.Object, 0, len(replayedPrefix))
	for _, item := range replayedPrefix {
		kind, kindExists := item["type"]
		role, _ := item["role"].(string)
		if len(item) == 0 || (kindExists && kind != "message") ||
			(role != "user" && role != "developer" && role != "system") {
			return sizes, errors.New("context_summary_v2_wire_prefix_invalid")
		}
		prefix = append(prefix, item)
	}
	// Use one serialization convention on both sides. Raw client JSON may
	// contain literal HTML/Unicode while common.Marshal escapes some bytes.
	checkpointWire, err := common.Marshal(checkpoint)
	if err != nil {
		return sizes, errors.New("context_summary_v2_wire_checkpoint_invalid")
	}
	prefixWire, err := common.Marshal(prefix)
	if err != nil {
		return sizes, errors.New("context_summary_v2_wire_prefix_invalid")
	}
	final := make([]contextcompact.Object, 0, len(prefix)+1)
	final = append(final, prefix...)
	final = append(final, checkpoint)
	finalWire, err := common.Marshal(final)
	if err != nil {
		return sizes, errors.New("context_summary_v2_wire_checkpoint_invalid")
	}
	sizes = contextSummaryWireSize{
		OriginalInputBytes: len(originalWire), CheckpointBytes: len(checkpointWire),
		ReplayedPrefixBytes: len(prefixWire), FinalInputBytes: len(finalWire),
		OriginalItems: len(original), ReplayedPrefixItems: len(prefix),
	}
	if sizes.FinalInputBytes >= sizes.OriginalInputBytes {
		return sizes, errors.New("context_summary_v2_wire_no_reduction")
	}
	return sizes, nil
}
