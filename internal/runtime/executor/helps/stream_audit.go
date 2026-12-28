package helps

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"hash"
	"io"
	"sync"
	"time"
)

// StreamAuditReader preserves the bytes actually read, including unfinished
// SSE lines. It never inserts synthetic errors into the upstream body.
type StreamAuditReader struct {
	Reader            io.Reader
	mu                sync.Mutex
	body              bytes.Buffer
	digest            hash.Hash
	readBytes         int64
	truncated         bool
	EndReason         string
	UpstreamRequestID string
}

func (r *StreamAuditReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.digest == nil {
		r.digest = sha256.New()
	}
	if n > 0 {
		r.readBytes += int64(n)
		_, _ = r.digest.Write(p[:n])
		keep := n
		if left := (64 << 20) - r.body.Len(); keep > left {
			keep = left
			r.truncated = true
		}
		_, _ = r.body.Write(p[:keep])
	}
	if err == io.EOF {
		r.EndReason = "upstream_eof"
	} else if err != nil {
		r.EndReason = "upstream_read_error"
	}
	return n, err
}

func (r *StreamAuditReader) Finish(reason string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.EndReason = reason
}

func (r *StreamAuditReader) Snapshot() (string, json.RawMessage) {
	r.mu.Lock()
	defer r.mu.Unlock()
	digest := ""
	if r.digest != nil {
		digest = hex.EncodeToString(r.digest.Sum(nil))
	}
	data, _ := json.Marshal(map[string]any{
		"stage": "upstream_received", "snapshot_at": time.Now(), "read_bytes": r.readBytes,
		"body_truncated": r.truncated, "body_sha256": digest, "end_reason": r.EndReason,
		"upstream_request_id": r.UpstreamRequestID,
	})
	return r.body.String(), data
}
