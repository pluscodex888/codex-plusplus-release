package egress

import "strings"
import (
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"

	"golang.org/x/net/http2"
)

// Pool is an opt-in HTTP/2 experiment. Capacity includes dialing and draining
// connections. Eviction never interrupts an active response or replays a request.
type Pool struct {
	mu       sync.Mutex
	entries  map[string]*poolEntry
	sessions map[string]tls.ClientSessionCache
	limit    int
	live     int
	idle     time.Duration
}
type poolEntry struct {
	ready    chan struct{}
	conn     *http2.ClientConn
	err      error
	active   int
	draining bool
	closed   bool
	resumed  bool
	timer    *time.Timer
}

func NewPool(limit int, idle time.Duration) *Pool {
	if limit < 1 {
		limit = 32
	}
	if idle <= 0 {
		idle = time.Minute
	}
	return &Pool{entries: make(map[string]*poolEntry), sessions: make(map[string]tls.ClientSessionCache), limit: limit, idle: idle}
}

func poolKey(opts Options, r *http.Request) string {
	return routeID(fmt.Sprintf("%s\x00%s\x00%s\x00%s\x00%s\x00%s\x00%p", r.URL.Scheme, r.URL.Host, r.Host, opts.ProxyURL, opts.Scope, opts.Profile, opts.RootCAs))
}

func (p *Pool) RoundTrip(opts Options, r *http.Request) (resp *http.Response, err error) {
	r = ownRequestBody(r)
	defer func() {
		if err != nil {
			closeRequestBody(r)
		}
	}()
	if r == nil || r.URL == nil {
		return nil, errors.New("egress: request URL required")
	}
	if opts.Profile == "" {
		opts.Profile = Chrome133
	}
	tr, err := New(opts)
	if err != nil {
		return nil, err
	}
	if r.URL.Scheme != "https" || r.URL.User != nil {
		return nil, errors.New("egress: pool requires an HTTPS origin without URL credentials")
	}
	key := poolKey(opts, r)
	e, reused, err := p.acquire(key, tr, r)
	event := Event{Phase: "headers", Authority: r.URL.Host, Engine: "utls", Profile: opts.Profile, ProxySource: opts.ProxySource, RouteID: key, Reused: reused}
	if opts.Profile == GoTLS {
		event.Engine = "go"
	}
	event.UserAgentSource = userAgentSource(r)
	defer func() {
		observeFailure(&event, err)
		if resp != nil {
			event.Status = resp.StatusCode
			event.Protocol = resp.Proto
		}
		tr.emit(event)
	}()
	if err != nil {
		return nil, err
	}
	event.Resumed = e.resumed
	req := r.Clone(r.Context())
	stripH2HopHeaders(req.Header)
	resp, err = e.conn.RoundTrip(req)
	if err != nil {
		p.release(key, e)
		return nil, err
	}
	b := &pooledBody{ReadCloser: resp.Body, done: make(chan struct{}), release: func() { p.release(key, e) }}
	resp.Body = b
	go func() {
		select {
		case <-req.Context().Done():
			_ = b.Close()
		case <-b.done:
		}
	}()
	return resp, nil
}

func (p *Pool) acquire(key string, tr *Transport, r *http.Request) (*poolEntry, bool, error) {
	for {
		if err := r.Context().Err(); err != nil {
			return nil, false, err
		}
		p.mu.Lock()
		if e := p.entries[key]; e != nil {
			ready := e.ready
			p.mu.Unlock()
			select {
			case <-ready:
			case <-r.Context().Done():
				return nil, false, r.Context().Err()
			}
			p.mu.Lock()
			if p.entries[key] != e {
				// A failed entry is removed before its ready channel is
				// closed. Preserve that single dial result for callers that
				// were already waiting on this generation; otherwise they can
				// all start a new dial for the same failed request.
				if e.err != nil {
					p.mu.Unlock()
					return nil, false, e.err
				}
				p.mu.Unlock()
				continue
			}
			if e.err != nil {
				p.mu.Unlock()
				return nil, false, e.err
			}
			if !e.draining && !e.closed && e.conn != nil && e.conn.ReserveNewRequest() {
				e.active++
				if e.timer != nil {
					e.timer.Stop()
				}
				p.mu.Unlock()
				return e, true, nil
			}
			if !e.draining && !e.closed && e.conn != nil {
				state := e.conn.State()
				if !state.Closed && !state.Closing {
					// A full peer stream limit is temporary. Keep the healthy
					// connection and fail without dialing or draining other streams.
					p.mu.Unlock()
					return nil, false, &stageError{stage: "pool_stream_capacity"}
				}
			}
			e.draining = true
			if p.entries[key] == e {
				delete(p.entries, key)
			}
			if e.active == 0 {
				p.closeLocked(e)
			}
		}
		if p.live >= p.limit {
			for k, e := range p.entries {
				select {
				case <-e.ready:
					if e.active == 0 {
						delete(p.entries, k)
						p.closeLocked(e)
					}
				default:
				}
				if p.live < p.limit {
					break
				}
			}
		}
		if p.live >= p.limit {
			p.mu.Unlock()
			return nil, false, &stageError{stage: "pool_capacity"}
		}
		e := &poolEntry{ready: make(chan struct{}), active: 1}
		p.entries[key] = e
		p.live++
		cache := p.sessions[key]
		if cache == nil {
			if len(p.sessions) >= p.limit {
				for k := range p.sessions {
					delete(p.sessions, k)
					break
				}
			}
			cache = tls.NewLRUClientSessionCache(4)
			p.sessions[key] = cache
		}
		tr.sessionCache = cache
		p.mu.Unlock()
		c, alpn, resumed, err := tr.connect(r)
		var cc *http2.ClientConn
		if err == nil {
			if alpn != "h2" {
				err = &stageError{stage: "pool_alpn"}
			} else {
				cc, err = (&http2.Transport{}).NewClientConn(c)
				if err == nil && !cc.ReserveNewRequest() {
					err = &stageError{stage: "pool_stream_capacity"}
				}
			}
		}
		p.mu.Lock()
		e.conn = cc
		e.err = err
		e.resumed = resumed
		if err != nil {
			if c != nil {
				_ = c.Close()
			}
			e.active = 0
			if p.entries[key] == e {
				delete(p.entries, key)
			}
			p.closeLocked(e)
		}
		close(e.ready)
		p.mu.Unlock()
		if err != nil {
			return nil, false, err
		}
		return e, false, nil
	}
}

func (p *Pool) release(key string, e *poolEntry) {
	p.mu.Lock()
	defer p.mu.Unlock()
	e.active--
	if e.active != 0 {
		return
	}
	if e.draining || !e.conn.CanTakeNewRequest() {
		if p.entries[key] == e {
			delete(p.entries, key)
		}
		p.closeLocked(e)
		return
	}
	e.timer = time.AfterFunc(p.idle, func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		if e.active == 0 {
			if p.entries[key] == e {
				delete(p.entries, key)
			}
			p.closeLocked(e)
		}
	})
}
func (p *Pool) closeLocked(e *poolEntry) {
	if e.closed {
		return
	}
	e.closed = true
	e.draining = true
	if e.timer != nil {
		e.timer.Stop()
	}
	if e.conn != nil {
		_ = e.conn.Close()
	}
	p.live--
}

// CloseIdleConnections drains active entries without ending their streams.
func (p *Pool) CloseIdleConnections() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for key, e := range p.entries {
		e.draining = true
		delete(p.entries, key)
		select {
		case <-e.ready:
			if e.active == 0 {
				p.closeLocked(e)
			}
		default:
		}
	}
}

func stripH2HopHeaders(h http.Header) {
	for _, value := range h.Values("Connection") {
		for _, name := range strings.Split(value, ",") {
			if name = strings.TrimSpace(name); name != "" {
				h.Del(name)
			}
		}
	}
	for _, name := range []string{"Connection", "Proxy-Connection", "Keep-Alive", "Transfer-Encoding", "Upgrade", "Proxy-Authorization"} {
		h.Del(name)
	}
}

type pooledBody struct {
	io.ReadCloser
	release func()
	once    sync.Once
	done    chan struct{}
	err     error
}

func (b *pooledBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err != nil {
		_ = b.Close()
	}
	return n, err
}
func (b *pooledBody) Close() error {
	b.once.Do(func() { b.err = b.ReadCloser.Close(); b.release(); close(b.done) })
	return b.err
}
