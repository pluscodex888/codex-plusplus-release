package serverassistant

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

var failureArchiveMutex sync.Mutex
var failureSecret = regexp.MustCompile(`(?i)(bearer\s+|(?:authorization|password|api[_-]?key|access_token|refresh_token)["']?\s*[:=]\s*["']?)[^\s"',;}]+`)
var failureOpaque = regexp.MustCompile(`(?:data:[^\s,]+;base64,\S+|[A-Za-z0-9_+/=-]{160,})`)

// ArchiveFailure appends a bounded, credential-free diagnostic to the Beijing
// calendar day's file. It is independent of request-body logging, never deletes
// old days, and is outside the ordinary top-level rotating-log cleaner.
// Full upstream envelopes remain in the response; this archive stores their hash.
func ArchiveFailure(root, requestID, cardID string, envelope *Envelope, failure error, now time.Time) error {
	if failure == nil {
		return nil
	}
	var reply *ReplyError
	if !errors.As(failure, &reply) {
		return nil
	}
	clean := func(s string) string {
		s = failureSecret.ReplaceAllString(s, "${1}[REDACTED]")
		s = failureOpaque.ReplaceAllString(s, "[OPAQUE]")
		r := []rune(s)
		if len(r) > 2048 {
			s = string(r[:2048]) + "[truncated]"
		}
		return s
	}
	digest := func(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }
	var parsed struct {
		Error map[string]json.RawMessage `json:"error"`
	}
	raw := reply.Error()
	_ = json.Unmarshal([]byte(raw), &parsed)
	var code, message string
	_ = json.Unmarshal(parsed.Error["code"], &code)
	_ = json.Unmarshal(parsed.Error["message"], &message)
	category := "compatibility"
	switch {
	case reply.Stage == "connect" || reply.Stage == "stream_connect" || reply.Stage == "stream_read" || strings.Contains(code, "timeout") || strings.Contains(code, "upstream_failed"):
		category = "transport"
	case code == "raw_turn_failed":
		category = "session_state"
	case code == "external_history_conflict":
		category = "context_compatibility"
	case reply.Stage == "generation":
		category = "upstream"
	}
	entry := map[string]any{"schema": 1, "timestamp": now.UTC().Format(time.RFC3339Nano), "family": "server_assistant_failure", "category": category,
		"request_id": clean(requestID), "card_sha256": digest(cardID), "code": clean(code), "proxy_code": clean(reply.Code),
		"stage": clean(reply.Stage), "generation_outcome": clean(reply.Outcome), "http_status": reply.StatusCode(),
		"message": clean(message), "error_sha256": digest(raw)}
	if envelope != nil {
		entry["session_sha256"] = digest(envelope.session)
	}
	if reply.Cause != nil {
		entry["cause"] = clean(reply.Cause.Error())
	}
	if len(reply.UpstreamBody) > 0 {
		entry["upstream_body_sha256"] = digest(string(reply.UpstreamBody))
	}
	if len(reply.ProviderEvent) > 0 {
		entry["upstream_event_sha256"] = digest(string(reply.ProviderEvent))
	}
	entry["headers"] = replyDiagnosticHeaders(reply.UpstreamHeaders)
	data, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	failureArchiveMutex.Lock()
	defer failureArchiveMutex.Unlock()
	if err = os.MkdirAll(root, 0700); err != nil {
		return err
	}
	day := now.In(time.FixedZone("Asia/Shanghai", 8*60*60)).Format("2006-01-02")
	file, err := os.OpenFile(filepath.Join(root, day+".jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, writeErr := file.Write(append(data, '\n'))
	syncErr := file.Sync()
	closeErr := file.Close()
	return errors.Join(writeErr, syncErr, closeErr)
}
