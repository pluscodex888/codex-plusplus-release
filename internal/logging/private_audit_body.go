package logging

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"hash"
	"io"
	"sync"
	"unicode/utf8"
)

const MaxPrivateAuditBody = 64 << 20

// PrivateAuditBuffer caps both retained length and allocated capacity. Ordinary
// bytes.Buffer growth can double capacity beyond the body retention limit.
type PrivateAuditBuffer struct{ data []byte }

func (b *PrivateAuditBuffer) Len() int       { return len(b.data) }
func (b *PrivateAuditBuffer) Cap() int       { return cap(b.data) }
func (b *PrivateAuditBuffer) Bytes() []byte  { return b.data }
func (b *PrivateAuditBuffer) String() string { return string(b.data) }
func (b *PrivateAuditBuffer) Write(p []byte) (int, error) {
	keep := len(p)
	if remaining := MaxPrivateAuditBody - len(b.data); keep > remaining {
		keep = remaining
	}
	needed := len(b.data) + keep
	if needed > cap(b.data) {
		capacity := cap(b.data) * 2
		if capacity < needed {
			capacity = needed
		}
		if capacity > MaxPrivateAuditBody {
			capacity = MaxPrivateAuditBody
		}
		grown := make([]byte, len(b.data), capacity)
		copy(grown, b.data)
		b.data = grown
	}
	b.data = append(b.data, p[:keep]...)
	if keep != len(p) {
		return keep, io.ErrShortWrite
	}
	return keep, nil
}

// PrivateAuditBody is only consumed by the private request-audit sink. It is
// deliberately separate from ordinary request/response logging context keys.
type PrivateAuditBody struct {
	mu        sync.Mutex
	body      PrivateAuditBuffer
	digest    hash.Hash
	count     int64
	truncated bool
	end       string
}

func (b *PrivateAuditBody) Observe(p []byte, err error) {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.digest == nil {
		b.digest = sha256.New()
	}
	b.count += int64(len(p))
	_, _ = b.digest.Write(p)
	keep := len(p)
	if left := MaxPrivateAuditBody - b.body.Len(); keep > left {
		keep = left
		b.truncated = true
	}
	_, _ = b.body.Write(p[:keep])
	if err == io.EOF {
		b.end = "eof"
	} else if err != nil {
		b.end = "read_error"
	}
}

func (b *PrivateAuditBody) Snapshot() (string, map[string]any) {
	if b == nil {
		return "", map[string]any{"capture_error": "capture_unavailable"}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	body := ""
	if utf8.Valid(b.body.Bytes()) {
		body = b.body.String()
	} else {
		body = base64.StdEncoding.EncodeToString(b.body.Bytes())
	}
	return body, b.metadataLocked()
}

// Metadata joins a usage record to its separate full ingress archive without
// copying the protected source a third time into that usage record.
func (b *PrivateAuditBody) Metadata() map[string]any {
	if b == nil {
		return map[string]any{"capture_error": "capture_unavailable"}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.metadataLocked()
}

func (b *PrivateAuditBody) metadataLocked() map[string]any {
	digest := ""
	if b.digest != nil {
		digest = hex.EncodeToString(b.digest.Sum(nil))
	}
	encoding := "utf-8"
	if !utf8.Valid(b.body.Bytes()) {
		encoding = "base64"
	}
	end := b.end
	if end == "" {
		end = "not_fully_read"
	}
	detail := map[string]any{"read_bytes": b.count, "body_sha256": digest, "body_truncated": b.truncated, "body_encoding": encoding, "end_reason": end}
	if b.truncated {
		detail["capture_error"] = "body_limit_exceeded"
	}
	return detail
}

// PrivateAuditReadCloser observes consumption without pre-reading, changing
// errors, or extending the original stream's lifetime.
type PrivateAuditReadCloser struct {
	io.ReadCloser
	Capture *PrivateAuditBody
}

func (r *PrivateAuditReadCloser) Read(p []byte) (int, error) {
	n, err := r.ReadCloser.Read(p)
	r.Capture.Observe(p[:n], err)
	return n, err
}
