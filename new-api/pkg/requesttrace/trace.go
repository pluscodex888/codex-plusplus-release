// Package requesttrace records transport facts without payloads or credentials.
package requesttrace

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"sync"
	"syscall"
	"time"

	"github.com/QuantumNous/new-api/common"

	"github.com/QuantumNous/new-api/pkg/errorregression"
)

type key struct{}
type Cause string

func (c Cause) Error() string { return string(c) }

const UserCancel Cause = "authenticated_cancel_api"
const ServerWebDeadline Cause = "server_web_total_deadline"
const AttemptHeader = "X-Relay-Attempt-ID"

type Trace struct {
	mu                sync.Mutex
	id, layer, parent string
	start             time.Time
	seq, attempts     uint64
	history           []map[string]any
	sink              func([]byte)
}

func Start(ctx context.Context, id, layer, parent string, sink func([]byte)) (context.Context, func()) {
	t := &Trace{id: id, layer: layer, parent: SafeID(parent), start: time.Now(), sink: sink}
	ctx = context.WithValue(ctx, key{}, t)
	t.Event("request_start", map[string]any{"deadline_at": deadline(ctx)})
	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(done)
		t.Event("context_done", map[string]any{"reason": Reason(ctx, ctx.Err()), "deadline_at": deadline(ctx)})
	})
	var finish sync.Once
	return ctx, func() {
		finish.Do(func() {
			if !stop() {
				<-done
			}
		})
	}
}

func Get(ctx context.Context) *Trace {
	if ctx == nil {
		return nil
	}
	t, _ := ctx.Value(key{}).(*Trace)
	return t
}
func SafeID(s string) string {
	if len(s) < 8 || len(s) > 128 {
		return ""
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.') {
			return ""
		}
	}
	return s
}
func deadline(ctx context.Context) string {
	if d, ok := ctx.Deadline(); ok {
		return d.UTC().Format(time.RFC3339Nano)
	}
	return ""
}
func Reason(ctx context.Context, err error) string {
	if err == nil {
		return "none"
	}
	cause := context.Cause(ctx)
	if errors.Is(cause, UserCancel) {
		return "explicit_client_cancel"
	}
	if errors.Is(cause, ServerWebDeadline) {
		return string(ServerWebDeadline)
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return "context_deadline_unattributed"
	}
	if errors.Is(ctx.Err(), context.Canceled) {
		return "downstream_disconnected_intent_unknown"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "transport_deadline"
	}
	if errors.Is(err, context.Canceled) {
		return "local_cancel_unattributed"
	}
	if errors.Is(err, io.EOF) {
		return "eof_not_business_completion"
	}
	if errors.Is(err, io.ErrUnexpectedEOF) {
		return "unexpected_eof"
	}
	if errors.Is(err, syscall.ECONNRESET) {
		return "connection_reset"
	}
	if errors.Is(err, syscall.ECONNREFUSED) {
		return "connection_refused"
	}
	if errors.Is(err, io.ErrClosedPipe) || errors.Is(err, net.ErrClosed) {
		return "connection_closed"
	}
	var dns *net.DNSError
	if errors.As(err, &dns) {
		return "dns_error"
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return "transport_timeout"
	}
	return "transport_error"
}
func (t *Trace) Event(event string, fields map[string]any) {
	if t == nil {
		return
	}
	// Serialize sequence allocation and sink writes, including asynchronous cancellation.
	t.mu.Lock()
	defer t.mu.Unlock()
	t.seq++
	row := map[string]any{"event": "relay_trace", "stage": event, "request_id": t.id, "layer": t.layer, "parent_attempt_id": t.parent, "sequence": t.seq, "at": time.Now().UTC().Format(time.RFC3339Nano), "elapsed_ms": time.Since(t.start).Milliseconds()}
	for k, v := range fields {
		row[k] = v
	}
	// Complete events are always emitted; the CPA inline index is explicitly bounded.
	if len(t.history) < 128 {
		t.history = append(t.history, row)
	}
	b, err := common.Marshal(row)
	if err == nil && t.sink != nil {
		t.sink(b)
	}
}
func (t *Trace) nextAttempt() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.attempts++
	base := t.id
	if t.parent != "" {
		base = t.parent
	}
	return fmt.Sprintf("%s.%s.%d", base, t.layer, t.attempts)
}
func (t *Trace) Snapshot() map[string]any {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return map[string]any{"request_id": t.id, "layer": t.layer, "parent_attempt_id": t.parent, "attempt_count": t.attempts, "event_count": t.seq, "events": append([]map[string]any(nil), t.history...), "inline_events_omitted": int(t.seq) - len(t.history)}
}

func Do(client *http.Client, req *http.Request, forward bool) (*http.Response, error) {
	t := Get(req.Context())
	if t == nil {
		return errorregression.Do(client, req)
	}
	cloned := *client
	base := client.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	cloned.Transport = &transport{base: base, t: t, forward: forward, host: req.URL.Host}
	return errorregression.Do(&cloned, req)
}
func WrapClient(client *http.Client, t *Trace) *http.Client {
	if client == nil || t == nil {
		return client
	}
	c := *client
	base := c.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	c.Transport = &transport{base: base, t: t}
	return &c
}

type transport struct {
	base    http.RoundTripper
	t       *Trace
	forward bool
	host    string
}

func (r *transport) RoundTrip(req *http.Request) (*http.Response, error) {
	id := r.t.nextAttempt()
	start := time.Now()
	var mu sync.Mutex
	phase := "transport_phase_unavailable"
	setPhase := func(v string) { mu.Lock(); phase = v; mu.Unlock() }
	trace := &httptrace.ClientTrace{
		DNSStart:             func(httptrace.DNSStartInfo) { setPhase("dns") },
		ConnectStart:         func(string, string) { setPhase("connect") },
		TLSHandshakeStart:    func() { setPhase("tls") },
		GotConn:              func(httptrace.GotConnInfo) { setPhase("write_request") },
		WroteRequest:         func(httptrace.WroteRequestInfo) { setPhase("wait_response_headers") },
		GotFirstResponseByte: func() { setPhase("read_response_headers") },
	}
	copyReq := req.Clone(httptrace.WithClientTrace(req.Context(), trace))
	// Never forward caller-supplied diagnostics to a provider or redirect target.
	copyReq.Header.Del(AttemptHeader)
	if r.forward && copyReq.URL.Host == r.host {
		copyReq.Header.Set(AttemptHeader, id)
	}
	r.t.Event("upstream_start", map[string]any{"attempt_id": id, "deadline_at": deadline(req.Context())})
	observeBeforeAttempt(copyReq, id)
	resp, err := r.base.RoundTrip(copyReq)
	if err != nil {
		mu.Lock()
		p := phase
		mu.Unlock()
		r.t.Event("upstream_end", map[string]any{"attempt_id": id, "phase": p, "reason": Reason(req.Context(), err), "transport_error_kind": Reason(context.Background(), err), "http_status_observed": false, "duration_ms": time.Since(start).Milliseconds()})
		return resp, err
	}
	r.t.Event("upstream_headers", map[string]any{"attempt_id": id, "http_status": resp.StatusCode, "http_status_observed": true, "duration_ms": time.Since(start).Milliseconds()})
	if resp.Body != nil {
		resp.Body = &body{ReadCloser: resp.Body, t: r.t, ctx: req.Context(), id: id, start: start}
	}
	return resp, nil
}

type body struct {
	io.ReadCloser
	t     *Trace
	ctx   context.Context
	id    string
	start time.Time
	mu    sync.Mutex
	bytes int64
	first bool
	once  sync.Once
}

func (b *body) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	b.mu.Lock()
	b.bytes += int64(n)
	first := n > 0 && !b.first
	if first {
		b.first = true
	}
	b.mu.Unlock()
	if first {
		b.t.Event("upstream_first_body_byte", map[string]any{"attempt_id": b.id, "duration_ms": time.Since(b.start).Milliseconds()})
	}
	if err != nil {
		b.finish(Reason(b.ctx, err), Reason(context.Background(), err))
	}
	return n, err
}
func (b *body) Close() error {
	err := b.ReadCloser.Close()
	reason := "body_closed_before_eof"
	if err != nil {
		reason = Reason(b.ctx, err)
	} else if b.ctx.Err() != nil {
		reason = Reason(b.ctx, b.ctx.Err())
	}
	b.finish(reason, Reason(context.Background(), err))
	return err
}
func (b *body) finish(reason, transportError string) {
	b.once.Do(func() {
		b.mu.Lock()
		n := b.bytes
		b.mu.Unlock()
		b.t.Event("upstream_end", map[string]any{"attempt_id": b.id, "phase": "read_body", "reason": reason, "transport_error_kind": transportError, "read_bytes": n, "duration_ms": time.Since(b.start).Milliseconds()})
	})
}
