package serverassistant

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tidwall/gjson"
)

const CardRequestsPerMinute = 6
const cardRequestWindow = time.Minute
const cardRateLimitCode = "server_assistant_card_rate_limit"

// CardRequestRateError is a local CPA rejection, never an upstream quota error.
type CardRequestRateError struct{ retryAfter time.Duration }

func (e *CardRequestRateError) Error() string {
	raw, _ := json.Marshal(map[string]any{"error": map[string]any{
		"code": cardRateLimitCode, "type": "cpa_admission_error",
		"message": "Server assistant card allows at most 6 requests in a rolling 60-second window",
		"source":  "cpa", "generation_outcome": "not_started", "limit": CardRequestsPerMinute,
		"window_seconds": 60, "retry_after_seconds": e.retrySeconds(),
	}})
	return string(raw)
}
func (e *CardRequestRateError) retrySeconds() int {
	n := int((e.retryAfter + time.Second - 1) / time.Second)
	if n < 1 {
		return 1
	}
	return n
}
func (e *CardRequestRateError) StatusCode() int            { return http.StatusTooManyRequests }
func (e *CardRequestRateError) NoReplay() bool             { return true }
func (e *CardRequestRateError) RetryAfter() *time.Duration { d := e.retryAfter; return &d }
func (e *CardRequestRateError) Headers() http.Header {
	return http.Header{SelectedHeader: []string{"1"}, "Retry-After": []string{strconv.Itoa(e.retrySeconds())}}
}

// Result accounting loses the concrete executor error; recognize only our
// exact structured local admission error, not arbitrary provider text.
func IsCardRequestRateErrorMessage(message string) bool {
	var v struct {
		Error struct {
			Code   string `json:"code"`
			Type   string `json:"type"`
			Source string `json:"source"`
		} `json:"error"`
	}
	return json.Unmarshal([]byte(message), &v) == nil && v.Error.Code == cardRateLimitCode && v.Error.Type == "cpa_admission_error" && v.Error.Source == "cpa"
}

type cardRequestLimiter struct {
	mu        sync.Mutex
	starts    map[string][]time.Time
	lastSweep time.Time
}

var assistantCardRequests = cardRequestLimiter{starts: make(map[string][]time.Time)}

// Admission counts active user requests across users, models and
// sessions. It never queues, sleeps, cancels active work or refunds a send.
func AdmitCardRequest(ctx context.Context, cardID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	assistantCardRequests.mu.Lock()
	defer assistantCardRequests.mu.Unlock()
	return assistantCardRequests.admitLocked(cardID, time.Now())
}

// Inspect the immutable client request, not the provider projection. Trailing
// developer/system context is not a new turn; receipts and compact continuations
// remain free to progress even when the active-user budget is exhausted.
func IsActiveUserRequest(body []byte) bool {
	m := gjson.GetBytes(body, "client_metadata")
	thread, parent := m.Get("thread_id").String(), m.Get("x-codex-parent-thread-id").String()
	if m.Get("x-openai-subagent").String() == "collab_spawn" && strings.TrimSpace(thread) != "" && len(thread) <= 1024 && strings.TrimSpace(parent) != "" && len(parent) <= 1024 && thread != parent && m.Get("session_id").String() == parent {
		return false
	}
	if v := gjson.GetBytes(body, "tool_output"); v.IsObject() {
		return false
	}
	input := gjson.GetBytes(body, "input")
	if input.Type == gjson.String {
		return len(input.String()) > 0
	}
	if !input.IsArray() {
		return false
	}
	items := input.Array()
	for i := len(items) - 1; i >= 0; i-- {
		item := items[i]
		kind, role := item.Get("type").String(), item.Get("role").String()
		if (kind == "" || kind == "message") && (role == "developer" || role == "system") {
			continue
		}
		return (kind == "" || kind == "message") && role == "user" || kind == "input_text" || kind == "input_image" || kind == "input_file"
	}
	return false
}

func AdmitActiveUserRequest(ctx context.Context, cardID string, envelope *Envelope, body []byte) error {
	if envelope != nil {
		body = envelope.raw
	}
	if !IsActiveUserRequest(body) {
		return ctx.Err()
	}
	return AdmitCardRequest(ctx, cardID)
}

func (l *cardRequestLimiter) admit(cardID string, now time.Time) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.admitLocked(cardID, now)
}

func (l *cardRequestLimiter) admitLocked(cardID string, now time.Time) error {
	cutoff := now.Add(-cardRequestWindow)
	if l.starts == nil {
		l.starts = make(map[string][]time.Time)
	}
	if now.Sub(l.lastSweep) >= cardRequestWindow {
		for key, starts := range l.starts {
			if len(starts) == 0 || !starts[len(starts)-1].After(cutoff) {
				delete(l.starts, key)
			}
		}
		l.lastSweep = now
	}
	starts := l.starts[cardID]
	first := 0
	for first < len(starts) && !starts[first].After(cutoff) {
		first++
	}
	starts = starts[first:]
	if len(starts) >= CardRequestsPerMinute {
		l.starts[cardID] = starts
		return &CardRequestRateError{retryAfter: starts[0].Add(cardRequestWindow).Sub(now)}
	}
	l.starts[cardID] = append(starts, now)
	return nil
}
