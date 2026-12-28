package contextcompact

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/binary"
	"io"
)

const (
	compressedCheckpointHeaderBytes = 4 + 1 + 4 + sha256.Size
	compressedCheckpointRatioLimit  = 256
	compressedCheckpointRatioSlack  = 64 << 10
)

var compressedCheckpointMagic = [4]byte{'a', 'i', 'g', 3}

// ErrCompressedCheckpointBudgetExceeded permits a caller to try the existing
// inline representation under its own final wire-size gate. Other compression,
// randomness, key or validation errors do not grant that fallback.
var ErrCompressedCheckpointBudgetExceeded = failure("context_compaction_invalid", "Compressed compaction checkpoint exceeds its size limit")

// SealWithSummaryCompressed is an explicit, opt-in representation operation.
// Existing Seal methods still write their original v1/v2 formats. No relay or
// rollout setting invokes this writer by default. A caller must independently
// verify semantic compaction and final wire reduction before publishing it.
func (c Codec) SealWithSummaryCompressed(userID int, items, originalPrefix []Object, binding *SummaryBinding) (Object, error) {
	raw, version, err := checkpointPayload(userID, items, originalPrefix, binding)
	if err != nil {
		return nil, err
	}
	payload, err := compressCheckpoint(raw, version)
	if err != nil {
		return nil, err
	}
	return c.sealPayload(userID, 3, checkpointCompressedPrefix, payload)
}

func compressedCheckpointRatioAllowed(rawBytes, compressedBytes int) bool {
	// The independent absolute limit applies before this call; use int64 so
	// the arithmetic cannot wrap on 32-bit hosts or attacker-supplied lengths.
	return int64(rawBytes) <= int64(compressedBytes)*compressedCheckpointRatioLimit+compressedCheckpointRatioSlack
}

func gzipCheckpoint(raw []byte, level int) ([]byte, error) {
	var compressed bytes.Buffer
	writer, err := gzip.NewWriterLevel(&compressed, level)
	if err != nil {
		return nil, err
	}
	if _, err = writer.Write(raw); err != nil {
		_ = writer.Close()
		return nil, err
	}
	if err = writer.Close(); err != nil {
		return nil, err
	}
	return compressed.Bytes(), nil
}

func compressCheckpoint(raw []byte, version int) ([]byte, error) {
	if len(raw) == 0 || len(raw) > maxCheckpointBytes || (version != 1 && version != 2) {
		return nil, failure("context_compaction_invalid", "Invalid compressed compaction payload")
	}
	compressed, err := gzipCheckpoint(raw, gzip.DefaultCompression)
	if err != nil {
		return nil, err
	}
	if !compressedCheckpointRatioAllowed(len(raw), len(compressed)) {
		// Highly repetitive valid history may exceed the decoder's ratio
		// budget. Huffman-only encoding retains every byte while avoiding
		// long-distance repetition expansion; never discard history or relax
		// the reader's budget to make a writer's output accepted.
		compressed, err = gzipCheckpoint(raw, gzip.HuffmanOnly)
		if err != nil {
			return nil, err
		}
	}
	if !compressedCheckpointRatioAllowed(len(raw), len(compressed)) ||
		len(compressed) > maxCheckpointBytes-compressedCheckpointHeaderBytes {
		return nil, ErrCompressedCheckpointBudgetExceeded
	}
	payload := make([]byte, compressedCheckpointHeaderBytes+len(compressed))
	copy(payload[:4], compressedCheckpointMagic[:])
	payload[4] = byte(version)
	binary.BigEndian.PutUint32(payload[5:9], uint32(len(raw)))
	digest := sha256.Sum256(raw)
	copy(payload[9:compressedCheckpointHeaderBytes], digest[:])
	copy(payload[compressedCheckpointHeaderBytes:], compressed)
	return payload, nil
}

// expandCompressedCheckpoint is called only after the entire v3 ciphertext
// authenticates. Its bounds cover one member and its exact decoded bytes; gzip
// headers, concatenated members and trailing garbage cannot extend the input.
func expandCompressedCheckpoint(payload []byte) ([]byte, int, error) {
	invalid := func() ([]byte, int, error) {
		return nil, 0, failure("context_compaction_invalid", "Invalid compressed compaction checkpoint")
	}
	if len(payload) <= compressedCheckpointHeaderBytes || len(payload) > maxCheckpointBytes ||
		!bytes.Equal(payload[:4], compressedCheckpointMagic[:]) ||
		(payload[4] != 1 && payload[4] != 2) {
		return invalid()
	}
	declared := int64(binary.BigEndian.Uint32(payload[5:9]))
	if declared <= 0 || declared > maxCheckpointBytes {
		return invalid()
	}
	compressed := payload[compressedCheckpointHeaderBytes:]
	if !compressedCheckpointRatioAllowed(int(declared), len(compressed)) {
		return invalid()
	}
	source := bytes.NewReader(compressed)
	reader, err := gzip.NewReader(source)
	if err != nil {
		return invalid()
	}
	// bytes.Reader implements io.ByteReader, which ensures this member does
	// not consume bytes belonging to a second member or trailing garbage.
	reader.Multistream(false)
	plain, readErr := io.ReadAll(io.LimitReader(reader, declared+1))
	closeErr := reader.Close()
	if readErr != nil || closeErr != nil || int64(len(plain)) != declared || source.Len() != 0 {
		return invalid()
	}
	digest := sha256.Sum256(plain)
	if !bytes.Equal(digest[:], payload[9:compressedCheckpointHeaderBytes]) {
		return invalid()
	}
	return plain, int(payload[4]), nil
}
