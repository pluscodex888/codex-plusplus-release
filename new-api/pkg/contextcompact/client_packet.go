package contextcompact

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"io"
	"strings"

	"github.com/QuantumNous/new-api/common"
)

const clientCyclePrefix = "aiot-compact-v5:"

// This envelope is separate from the v1-v4 payload schemas. It must be opened
// with the current authenticated session scope, never by an account-only legacy
// decoder. A rollout must install this reader before enabling its writer.
type clientCycleEnvelope struct {
	Version int    `json:"version"`
	Format  string `json:"format,omitempty"`
	Bytes   int    `json:"bytes"`
	SHA256  string `json:"sha256"`
	GZIP    []byte `json:"gzip"`
}

func IsClientCycle(item Object) bool {
	content, _ := item["encrypted_content"].(string)
	return item["type"] == "compaction" && strings.HasPrefix(content, clientCyclePrefix)
}

// SealClientCycle preserves the complete readable fallback, both lane statuses,
// native window and boundaries in the client packet. It neither writes nor reads
// a server history store. JPEG normalization happens before cycle creation or
// result acceptance; packing only replaces identical image bytes with references.
func (c Codec) SealClientCycle(userID int, state ClientCycle) (Object, error) {
	if userID <= 0 || state.Validate() != nil {
		return nil, ErrClientCycleConflict
	}
	prepared, archive, err := PrepareHistoryImages(state.Common.Items, nil)
	if err != nil {
		return nil, err
	}
	restored, err := RestoreHistoryImages(prepared, archive)
	if err != nil || clientWindowDigest(restored) != clientWindowDigest(state.Common.Items) {
		return nil, failure("context_compaction_image_not_prepared", "Historical images must be normalized before freezing the cycle")
	}
	state.Common.Items, state.HistoryImages = prepared, archive
	raw, err := common.Marshal(state)
	if err != nil || len(raw) == 0 || len(raw) > maxCheckpointBytes {
		return nil, ErrClientCycleConflict
	}
	zipped, err := gzipCheckpoint(raw, gzip.DefaultCompression)
	if err != nil {
		return nil, err
	}
	if !compressedCheckpointRatioAllowed(len(raw), len(zipped)) {
		zipped, err = gzipCheckpoint(raw, gzip.HuffmanOnly)
	}
	if err != nil || !compressedCheckpointRatioAllowed(len(raw), len(zipped)) {
		return nil, ErrClientCycleConflict
	}
	payload, err := common.Marshal(clientCycleEnvelope{Version: 5, Bytes: len(raw), SHA256: clientBytesDigest(raw), GZIP: zipped})
	if err != nil || len(payload) > maxCheckpointBytes {
		return nil, ErrClientCycleConflict
	}
	return c.sealPayload(userID, 5, clientCyclePrefix, payload)
}

// OpenClientCycle authenticates before decompressing, then checks the current
// session/branch/epoch before exposing any history. The host must obtain epoch
// and authorization from its normal metadata authority, not the packet itself.
func (c Codec) OpenClientCycle(userID int, scope ClientHistoryScope, item Object) (ClientCycle, error) {
	var empty ClientCycle
	if userID <= 0 || !validClientScope(scope) || !IsClientCycle(item) {
		return empty, ErrClientCycleConflict
	}
	content, _ := item["encrypted_content"].(string)
	encoded := strings.TrimPrefix(content, clientCyclePrefix)
	if len(encoded) > base64.RawURLEncoding.EncodedLen(maxCheckpointBytes+64) {
		return empty, ErrClientCycleConflict
	}
	wire, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return empty, ErrClientCycleConflict
	}
	aead, err := c.aead()
	if err != nil {
		return empty, err
	}
	if len(wire) < aead.NonceSize()+aead.Overhead() {
		return empty, ErrClientCycleConflict
	}
	plain, err := aead.Open(nil, wire[:aead.NonceSize()], wire[aead.NonceSize():], checkpointVersionAAD(userID, 5))
	if err != nil {
		return empty, failure("context_compaction_auth_failed", "Client history authentication failed")
	}
	var envelope clientCycleEnvelope
	if common.DecodeJsonStrict(plain, &envelope) != nil || envelope.Version != 5 || envelope.Format != "" || envelope.Bytes <= 0 || envelope.Bytes > maxCheckpointBytes ||
		!validClientDigest(envelope.SHA256) || !compressedCheckpointRatioAllowed(envelope.Bytes, len(envelope.GZIP)) {
		return empty, ErrClientCycleConflict
	}
	source := bytes.NewReader(envelope.GZIP)
	reader, err := gzip.NewReader(source)
	if err != nil {
		return empty, ErrClientCycleConflict
	}
	reader.Multistream(false)
	raw, readErr := io.ReadAll(io.LimitReader(reader, int64(envelope.Bytes)+1))
	closeErr := reader.Close()
	if readErr != nil || closeErr != nil || len(raw) != envelope.Bytes || source.Len() != 0 || clientBytesDigest(raw) != envelope.SHA256 {
		return empty, ErrClientCycleConflict
	}
	var state ClientCycle
	if common.DecodeJsonStrict(raw, &state) != nil || state.Scope != scope {
		return empty, ErrClientCycleConflict
	}
	state.Common.Items, err = RestoreHistoryImages(state.Common.Items, state.HistoryImages)
	if err != nil || state.Validate() != nil {
		return empty, ErrClientCycleConflict
	}
	// The returned view is readable; archive references are transport-only and
	// must never escape into the target model's context.
	state.HistoryImages = nil
	return state, nil
}

// SelectHistory derives a fresh delivery copy. nativeCompatible is the actual
// route's decision; a model name alone cannot establish provider compatibility.
// New user/assistant/tool items are appended without trimming or executing them.
func (s ClientCycle) SelectHistory(nativeEnabled, nativeCompatible bool, suffix []Object) ([]Object, error) {
	if s.Validate() != nil {
		return nil, ErrClientCycleConflict
	}
	base := s.Common.Items
	native := nativeEnabled && nativeCompatible && s.Native.Status == "ready"
	if native {
		base = s.Native.Items
	}
	for _, item := range suffix {
		if len(item) == 0 || IsOwned(item) || item["type"] == "compaction" || item["type"] == "compaction_trigger" {
			return nil, ErrClientCycleConflict
		}
		if !native && hasPrivateClientHistoryState(item, 0) {
			return nil, ErrClientCycleConflict
		}
	}
	combined := append(append([]Object(nil), base...), suffix...)
	raw, err := common.Marshal(combined)
	if err != nil || len(raw) > maxCheckpointBytes {
		return nil, ErrClientCycleConflict
	}
	var out []Object
	if common.DecodeJsonStrict(raw, &out) != nil {
		return nil, ErrClientCycleConflict
	}
	return out, nil
}
