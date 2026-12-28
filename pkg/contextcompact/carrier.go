package contextcompact

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"io"
	"strings"

	"github.com/QuantumNous/new-api/common"
)

// V4 carries provider state without claiming to decrypt it, make it portable,
// or measure its hidden token cost. V1-v3 retain their no-nesting contract.
// A rollout must install this reader before enabling the explicit writer. Once
// v4 is issued, rollback must retain this reader and its stable deployment key.
var nativeCarrierMagic = [4]byte{'a', 'i', 'c', 4}

type nativeCarrierCheckpoint struct {
	Version        int             `json:"version"`
	Items          []Object        `json:"items"`
	ReplayPrefix   []string        `json:"replay_prefix,omitempty"`
	SummaryBinding *SummaryBinding `json:"summary_binding"`
	CarrierIndex   int             `json:"carrier_index"`
	CarrierSHA256  string          `json:"carrier_sha256"`
}

// IsProtectedNativeCarrier recognizes only an inert provider checkpoint shape.
// It grants neither provider compatibility nor source/classification authority.
func IsProtectedNativeCarrier(item Object) bool {
	if item["type"] != "compaction" || len(item) < 2 || len(item) > 4 {
		return false
	}
	for key := range item {
		if key != "type" && key != "id" && key != "encrypted_content" && key != "internal_chat_message_metadata_passthrough" {
			return false
		}
	}
	// The actual native checkpoint can carry historical metadata. Preserve it
	// as inert data, including null; it never grants scope or execution rights.
	if value, exists := item["internal_chat_message_metadata_passthrough"]; exists && value != nil {
		if _, ok := value.(map[string]any); !ok {
			return false
		}
	}
	if value, exists := item["id"]; exists {
		id, ok := value.(string)
		if !ok || id == "" || len(id) > 256 || strings.TrimSpace(id) != id {
			return false
		}
	}
	content, ok := item["encrypted_content"].(string)
	if !ok || content == "" || len(content) > maxCheckpointBytes || strings.TrimSpace(content) != content {
		return false
	}
	lower := strings.ToLower(content)
	return !strings.HasPrefix(lower, "aiot-compact-") && !strings.HasPrefix(lower, "codexpp_compact_")
}

func nativeCarrierDigest(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func nativeCarrierHash(value string) bool {
	if len(value) != 64 || strings.ToLower(value) != value {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func validNativeCarrierBinding(binding *SummaryBinding) bool {
	if binding == nil || !nativeCarrierHash(binding.SessionSHA256) || !nativeCarrierHash(binding.SummarySHA256) ||
		binding.Branch == "" || len(binding.Branch) > 256 || binding.Epoch <= 0 || binding.SourceRevision <= 0 || binding.SummaryRevision <= 0 ||
		len(binding.SourceFingerprints) == 0 || len(binding.SourceFingerprints) > 256 {
		return false
	}
	for ref, digest := range binding.SourceFingerprints {
		if ref == "" || len(ref) > 256 || !nativeCarrierHash(digest) {
			return false
		}
	}
	return true
}

func validateNativeCarrierState(state nativeCarrierCheckpoint) error {
	invalid := failure("context_compaction_invalid", "Invalid protected native checkpoint carrier")
	if state.Version != 4 || len(state.Items) == 0 || !validNativeCarrierBinding(state.SummaryBinding) ||
		state.CarrierIndex < 0 || state.CarrierIndex >= len(state.Items) || !nativeCarrierHash(state.CarrierSHA256) || len(state.ReplayPrefix) > len(state.Items) {
		return invalid
	}
	for _, digest := range state.ReplayPrefix {
		if !nativeCarrierHash(digest) {
			return invalid
		}
	}
	carriers := 0
	for index, item := range state.Items {
		if item == nil || item["type"] == "compaction_trigger" {
			return invalid
		}
		if item["type"] != "compaction" {
			continue
		}
		carriers++
		if index != state.CarrierIndex || !IsProtectedNativeCarrier(item) {
			return invalid
		}
		raw, err := common.Marshal(item)
		if err != nil || nativeCarrierDigest(raw) != state.CarrierSHA256 {
			return invalid
		}
	}
	if carriers != 1 {
		return invalid
	}
	return nil
}

// SealNativeCarrierWithSummary is an explicit writer, never selected by the
// existing Seal methods. The caller proves real readable-background reduction,
// scope/lineage, protected-order preservation and final wire savings first.
// originalCarrier must be the unmodified item from the immutable request.
// All item order is authenticated; unlike legacy writers, no context is
// coalesced here. The host must validate returned lineage in the current session.
func (c Codec) SealNativeCarrierWithSummary(userID int, items, originalPrefix []Object, binding *SummaryBinding, originalCarrier Object) (Object, error) {
	if userID <= 0 || !IsProtectedNativeCarrier(originalCarrier) {
		return nil, failure("context_compaction_invalid", "Invalid protected native checkpoint carrier")
	}
	original, err := common.Marshal(originalCarrier)
	if err != nil {
		return nil, err
	}
	state := nativeCarrierCheckpoint{Version: 4, Items: items, SummaryBinding: binding, CarrierIndex: -1, CarrierSHA256: nativeCarrierDigest(original)}
	for index, item := range items {
		if item["type"] == "compaction" {
			state.CarrierIndex = index
		}
	}
	for _, item := range originalPrefix {
		if !replayPrefixItem(item) {
			return nil, failure("context_compaction_invalid", "Replay proof may only cover original user and developer messages")
		}
		digest, err := replayItemDigest(item)
		if err != nil {
			return nil, err
		}
		state.ReplayPrefix = append(state.ReplayPrefix, digest)
	}
	if err = validateNativeCarrierState(state); err != nil {
		return nil, err
	}
	raw, err := common.Marshal(state)
	if err != nil || len(raw) == 0 || len(raw) > maxCheckpointBytes {
		return nil, failure("context_compaction_invalid", "Protected native checkpoint exceeds its size limit")
	}
	payload, err := compressNativeCarrier(raw)
	if err != nil {
		return nil, err
	}
	return c.sealPayload(userID, 4, checkpointCarrierPrefix, payload)
}

func compressNativeCarrier(raw []byte) ([]byte, error) {
	compressed, err := gzipCheckpoint(raw, gzip.DefaultCompression)
	if err != nil {
		return nil, err
	}
	if !compressedCheckpointRatioAllowed(len(raw), len(compressed)) {
		compressed, err = gzipCheckpoint(raw, gzip.HuffmanOnly)
		if err != nil {
			return nil, err
		}
	}
	const header = 4 + 4 + sha256.Size
	if len(raw) == 0 || len(raw) > maxCheckpointBytes || !compressedCheckpointRatioAllowed(len(raw), len(compressed)) || len(compressed) > maxCheckpointBytes-header {
		return nil, ErrCompressedCheckpointBudgetExceeded
	}
	payload := make([]byte, header+len(compressed))
	copy(payload[:4], nativeCarrierMagic[:])
	binary.BigEndian.PutUint32(payload[4:8], uint32(len(raw)))
	digest := sha256.Sum256(raw)
	copy(payload[8:header], digest[:])
	copy(payload[header:], compressed)
	return payload, nil
}

// Authentication is completed by ExpandItemWithSummary before this bounded
// single-member decompression. No recursion or provider decryption occurs.
func expandNativeCarrierCheckpoint(payload []byte) (checkpoint, error) {
	invalid := failure("context_compaction_invalid", "Invalid protected native checkpoint carrier")
	const header = 4 + 4 + sha256.Size
	if len(payload) <= header || len(payload) > maxCheckpointBytes || !bytes.Equal(payload[:4], nativeCarrierMagic[:]) {
		return checkpoint{}, invalid
	}
	declared := int64(binary.BigEndian.Uint32(payload[4:8]))
	if declared <= 0 || declared > maxCheckpointBytes || !compressedCheckpointRatioAllowed(int(declared), len(payload)-header) {
		return checkpoint{}, invalid
	}
	source := bytes.NewReader(payload[header:])
	reader, err := gzip.NewReader(source)
	if err != nil {
		return checkpoint{}, invalid
	}
	reader.Multistream(false)
	raw, readErr := io.ReadAll(io.LimitReader(reader, declared+1))
	closeErr := reader.Close()
	digest := sha256.Sum256(raw)
	if readErr != nil || closeErr != nil || int64(len(raw)) != declared || source.Len() != 0 || !bytes.Equal(digest[:], payload[8:header]) {
		return checkpoint{}, invalid
	}
	var state nativeCarrierCheckpoint
	if common.ValidateJSONNoDuplicateObjectKeys(raw) != nil || common.DecodeJsonStrict(raw, &state) != nil || validateNativeCarrierState(state) != nil {
		return checkpoint{}, invalid
	}
	return checkpoint{Version: 4, Items: state.Items, ReplayPrefix: state.ReplayPrefix, SummaryBinding: state.SummaryBinding}, nil
}

func nativeCarrierReplayCoverage(proof []string, preceding []Object) int {
	if len(proof) == 0 || len(preceding) < len(proof) {
		return 0
	}
	start := len(preceding) - len(proof)
	for index, want := range proof {
		if !replayPrefixItem(preceding[start+index]) {
			return 0
		}
		got, err := replayItemDigest(preceding[start+index])
		if err != nil || want != got {
			return 0
		}
	}
	return len(proof)
}
