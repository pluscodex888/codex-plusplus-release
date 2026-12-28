package requestbody

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
)

// These are the existing assistant JSON-part admission budgets, not buffer
// sizes. The pool must not introduce a smaller aggregate limit for two parts
// that were independently accepted by that contract.
const MaxPartBytes int64 = 128 << 20

var (
	ErrBody     = errors.New("pool_stage_outbound_body_invalid")
	ErrEnvelope = errors.New("pool_stage_envelope_invalid")
)

// multipart may stop at a closing boundary while its bufio reader retains an
// error returned alongside the final bytes. Retain that error independently.
type wireReader struct {
	io.Reader
	err error
}

func (r *wireReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	if err != nil && err != io.EOF && r.err == nil {
		r.err = err
	}
	return n, err
}

func IsEnvelope(req *http.Request) bool {
	return req != nil && req.URL != nil && (req.URL.Path == "/v1/server-assistant/responses" ||
		req.URL.Path == "/v1/server-assistant/chat/completions")
}

func WireLimit(req *http.Request, partLimit int64) int64 {
	if partLimit <= 0 || partLimit > MaxPartBytes {
		return 0
	}
	if IsEnvelope(req) {
		return 2*partLimit + 1<<20
	}
	return partLimit
}

// Inspect hashes the complete wire while validating only the ordinary payload.
// The raw-history part is streamed through a bounded reader and is never
// copied into another whole-wire buffer. The caller still owns/validates raw
// history; this operation cannot authorize model execution on its own.
func Inspect(req *http.Request, body io.Reader, partLimit int64, validate func(io.Reader) error) (string, error) {
	limit := WireLimit(req, partLimit)
	if req == nil || req.URL == nil || body == nil || validate == nil || limit == 0 {
		return "", ErrBody
	}
	if req.ContentLength > limit {
		return "", ErrBody
	}
	source := &wireReader{Reader: body}
	bounded := &io.LimitedReader{R: source, N: limit + 1}
	hash := sha256.New()
	wire := io.TeeReader(bounded, hash)
	if IsEnvelope(req) {
		media, params, err := mime.ParseMediaType(req.Header.Get("Content-Type"))
		if err != nil || media != "multipart/mixed" || params["boundary"] == "" {
			return "", ErrEnvelope
		}
		reader := multipart.NewReader(wire, params["boundary"])
		for _, name := range []string{"request", "raw_request"} {
			part, err := reader.NextPart()
			if err != nil || part.FormName() != name {
				return "", ErrEnvelope
			}
			value := &io.LimitedReader{R: part, N: partLimit + 1}
			if name == "request" {
				if err := validate(value); err != nil {
					return "", err
				}
			}
			if _, err = io.Copy(io.Discard, value); err != nil || value.N == 0 {
				// Do not Close/drain an oversized part beyond its budget.
				return "", ErrEnvelope
			}
			if err = part.Close(); err != nil {
				return "", ErrEnvelope
			}
		}
		if _, err := reader.NextPart(); err != io.EOF {
			return "", ErrEnvelope
		}
	} else if err := validate(wire); err != nil {
		return "", err
	}
	// multipart may finish before an epilogue, or buffer ahead internally.
	// TeeReader has already hashed its read-ahead; drain only unread wire bytes.
	if _, err := io.Copy(io.Discard, wire); err != nil || source.err != nil || bounded.N == 0 {
		return "", ErrBody
	}
	read := limit + 1 - bounded.N
	if req.ContentLength > 0 && read != req.ContentLength {
		return "", ErrBody
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

// Digest reads in bounded chunks; no []byte proportional to the body is made.
func Digest(body io.Reader, limit int64) (string, error) {
	if body == nil || limit <= 0 || limit > 2*MaxPartBytes+1<<20 {
		return "", ErrBody
	}
	hash := sha256.New()
	n, err := io.Copy(hash, io.LimitReader(body, limit+1))
	if err != nil {
		return "", err
	}
	if n > limit {
		return "", ErrBody
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}
