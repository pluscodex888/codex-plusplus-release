package serverassistant

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// This budget covers read-only retrieval of one already accepted journal.
// It never authorizes another generation POST, account selection or tool run.
const acceptedJournalResumeLimit = 2
const acceptedJournalResumeHandshakeTimeout = 10 * time.Second

type acceptedJournalResume struct {
	ctx      context.Context
	trailers http.Header
	response *http.Response
	mu       sync.Mutex
	closed   bool
	cancel   context.CancelFunc
	stop     context.CancelFunc
	attempts int
	pending  error
	line     []byte
	dataType string
	sseSeen  bool
	terminal bool
}

func bindAcceptedJournalResume(ctx context.Context, response *http.Response, body *replyBody) *replyBody {
	if ctx != nil && body.runID != "" && body.deliveryID == "" {
		resumeCtx, stop := context.WithCancel(ctx)
		body.resume = &acceptedJournalResume{ctx: resumeCtx, trailers: response.Trailer, response: response, stop: stop}
	}
	return body
}

func (b *replyBody) Close() error {
	if b.resume == nil {
		return b.ReadCloser.Close()
	}
	r := b.resume
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil
	}
	r.closed = true
	cancel, reader := r.cancel, b.ReadCloser
	r.mu.Unlock()
	r.stop()
	if cancel != nil {
		cancel()
	}
	return reader.Close()
}

func (r *acceptedJournalResume) read(b *replyBody, p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	for {
		r.mu.Lock()
		reader, closed := b.ReadCloser, r.closed
		r.mu.Unlock()
		if closed {
			return 0, io.ErrClosedPipe
		}
		var n int
		var err error
		if r.pending != nil {
			err, r.pending = r.pending, nil
		} else {
			n, err = reader.Read(p)
		}
		// Account and expose the original bytes before considering recovery.
		// The next Read verifies/skips exactly that prefix, including any tools.
		if n > 0 {
			r.observe(p[:n])
			r.pending = err
			return n, nil
		}
		if err == nil || r.ctx.Err() != nil || !resumableJournalReadError(err) {
			return n, err
		}
		if r.terminal || errors.Is(err, io.EOF) && !r.sseSeen {
			// Preserve the original EOF/commit contract for a complete SSE
			// terminal or opaque legacy body. Commit still runs separately.
			return 0, err
		}
		resumed, resumeErr := r.reconnect(b, err)
		if resumeErr != nil {
			return 0, resumeErr
		}
		if !resumed {
			return 0, err
		}
	}
}

// Retain only a bounded line prefix to recognize real SSE frame types. Never
// buffer a second copy of large model/tool output or treat its text as a type.
func (r *acceptedJournalResume) observe(data []byte) {
	for len(data) != 0 {
		end := bytes.IndexByte(data, '\n')
		part := data
		if end >= 0 {
			part = data[:end]
		}
		if remaining := 512 - len(r.line); remaining > 0 {
			if len(part) > remaining {
				part = part[:remaining]
			}
			r.line = append(r.line, part...)
		}
		if end < 0 {
			return
		}
		line := bytes.TrimSpace(r.line)
		if len(line) == 0 {
			switch r.dataType {
			case "response.completed", "response.failed", "response.incomplete", "error", "server_assistant.error":
				r.terminal = true
			}
			r.dataType = ""
		} else if bytes.HasPrefix(line, []byte("event:")) {
			r.sseSeen = true
		} else if bytes.HasPrefix(line, []byte("data:")) {
			r.sseSeen = true
			decoder := json.NewDecoder(bytes.NewReader(bytes.TrimSpace(line[len("data:"):])))
			if start, err := decoder.Token(); err == nil && start == json.Delim('{') {
				if key, err := decoder.Token(); err == nil && key == "type" {
					var value string
					if decoder.Decode(&value) == nil {
						r.dataType = value
					}
				}
			}
		}
		r.line = r.line[:0]
		data = data[end+1:]
	}
}

func resumableJournalReadError(err error) bool {
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	var network net.Error
	return errors.As(err, &network) && !errors.Is(err, context.Canceled)
}

func (r *acceptedJournalResume) failure(b *replyBody, cause error) error {
	return &ReplyError{Code: "server_assistant_journal_resume_failed", Stage: "stream_resume",
		Outcome: "accepted", TurnID: b.turnID, ReadAttempts: r.attempts + 1, Cause: cause}
}

func (r *acceptedJournalResume) reconnect(b *replyBody, original error) (bool, error) {
	// Terminal trailers retain their authority. In particular, a real provider
	// failure must never be hidden by an apparently successful later query.
	if state := r.trailers.Get("X-Codexpp-Raw-State"); state != "" {
		return false, nil
	}
	r.mu.Lock()
	closed := r.closed
	r.mu.Unlock()
	if closed || r.ctx.Err() != nil {
		return false, nil
	}
	// Confirm the original journal and its byte count before opening another
	// reader. Status is metadata only; no request or tool is dispatched here.
	statusCtx, statusCancel := context.WithTimeout(r.ctx, acceptedJournalResumeHandshakeTimeout)
	req, err := http.NewRequestWithContext(statusCtx, http.MethodGet, b.statusURL, nil)
	if err != nil {
		statusCancel()
		return false, r.failure(b, err)
	}
	req.Header.Set("Authorization", "Bearer "+b.token)
	status, err := b.client.Do(req)
	if err != nil {
		statusCancel()
		return false, r.failure(b, err)
	}
	raw, readErr := io.ReadAll(io.LimitReader(status.Body, (64<<10)+1))
	status.Body.Close()
	statusCancel()
	var snapshot struct {
		RunID  string `json:"runId"`
		TurnID string `json:"turnId"`
		State  string `json:"state"`
		Bytes  *int64 `json:"bytes"`
	}
	if readErr != nil || len(raw) > 64<<10 || status.StatusCode != http.StatusOK ||
		json.Unmarshal(raw, &snapshot) != nil || snapshot.RunID != b.runID || snapshot.TurnID != b.turnID ||
		snapshot.Bytes == nil || *snapshot.Bytes < b.bytes ||
		(snapshot.State != "open" && snapshot.State != "completed" && snapshot.State != "failed") {
		if errors.Is(original, io.EOF) {
			// An optional recovery lookup cannot create a new completion
			// gate. The unchanged consumer still requires its real terminal
			// and VerifyReplyCommit proof, and will reject a missing one.
			return false, nil
		}
		return false, r.failure(b, errors.New("accepted journal status or identity is unverified"))
	}
	if snapshot.State != "open" && *snapshot.Bytes == b.bytes {
		return false, nil
	}
	if r.attempts >= acceptedJournalResumeLimit {
		return false, r.failure(b, original)
	}
	r.attempts++
	endpoint, err := url.Parse(b.statusURL)
	if err != nil || !strings.HasSuffix(endpoint.Path, "/status") || endpoint.RawQuery != "" || endpoint.Fragment != "" {
		return false, r.failure(b, errors.New("accepted journal endpoint is invalid"))
	}
	endpoint.Path = strings.TrimSuffix(endpoint.Path, "/status") + "/events"
	endpoint.RawPath = ""

	// Bound header/prefix verification without putting a new short deadline on
	// the rest of the original stream. Caller cancellation still stops reads.
	readCtx, cancel := context.WithCancel(r.ctx)
	timer := time.AfterFunc(acceptedJournalResumeHandshakeTimeout, cancel)
	adopted := false
	defer func() {
		timer.Stop()
		if !adopted {
			cancel()
		}
	}()
	req, err = http.NewRequestWithContext(readCtx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return false, r.failure(b, err)
	}
	req.Header.Set("Authorization", "Bearer "+b.token)
	req.Close = true
	reader, err := b.client.Do(req)
	if err != nil {
		return false, r.failure(b, err)
	}
	if reader.StatusCode != http.StatusOK || !strings.HasPrefix(strings.ToLower(reader.Header.Get("Content-Type")), "text/event-stream") ||
		reader.Header.Get("X-Codexpp-Raw-Run-Id") != b.runID ||
		reader.Header.Get("X-Codexpp-Delivery-Id") != "" ||
		(reader.Header.Get("X-Codexpp-Raw-Turn-Id") != "" && reader.Header.Get("X-Codexpp-Raw-Turn-Id") != b.turnID) {
		reader.Body.Close()
		return false, r.failure(b, fmt.Errorf("accepted journal reader identity or protocol changed (HTTP %d)", reader.StatusCode))
	}
	prefix := sha256.New()
	if _, err = io.CopyN(prefix, reader.Body, b.bytes); err != nil ||
		(b.bytes != 0 && (b.digest == nil || !bytes.Equal(prefix.Sum(nil), b.digest.Sum(nil)))) {
		reader.Body.Close()
		return false, r.failure(b, errors.New("accepted journal delivered prefix differs; no bytes may be replayed"))
	}
	if !timer.Stop() || readCtx.Err() != nil {
		reader.Body.Close()
		return false, r.failure(b, errors.New("accepted journal verification exceeded its deadline"))
	}
	r.mu.Lock()
	if r.closed || r.ctx.Err() != nil {
		r.mu.Unlock()
		reader.Body.Close()
		return false, r.failure(b, context.Canceled)
	}
	old, oldCancel := b.ReadCloser, r.cancel
	b.ReadCloser, r.cancel = reader.Body, cancel
	r.trailers = reader.Trailer
	// Commit verification consumes the public response's trailer map. Keep it
	// bound to the adopted reader, especially for authoritative failure states.
	r.response.Trailer = reader.Trailer
	adopted = true
	r.mu.Unlock()
	if oldCancel != nil {
		oldCancel()
	}
	old.Close()
	return true, nil
}
