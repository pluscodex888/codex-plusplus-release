package egress

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"sync"

	"golang.org/x/net/http2"
)

type Transport struct {
	options      Options
	dial         dialFunc
	sessionCache tls.ClientSessionCache
}

// New creates a transport with explicit connection ownership. Each request owns
// its connection until EOF, cancellation or Body.Close; there is no hidden retry.
func New(options Options) (*Transport, error) {
	if options.Profile == "" {
		options.Profile = Chrome133
	}
	if options.Profile != Chrome133 && options.Profile != GoTLS {
		return nil, errors.New("egress: unsupported profile")
	}
	dial, err := proxyDialer(options.ProxyURL)
	if err != nil {
		return nil, err
	}
	if options.RootCAs != nil {
		options.RootCAs = options.RootCAs.Clone()
	}
	return &Transport{options: options, dial: dial}, nil
}

func (t *Transport) RoundTrip(request *http.Request) (response *http.Response, err error) {
	request = ownRequestBody(request)
	defer func() {
		if err != nil {
			closeRequestBody(request)
		}
	}()
	if request == nil || request.URL == nil {
		return nil, errors.New("egress: request URL required")
	}
	if request.URL.Scheme != "https" && request.URL.Scheme != "http" {
		return nil, errors.New("egress: unsupported URL scheme")
	}
	if request.URL.User != nil {
		return nil, errors.New("egress: URL credentials forbidden")
	}
	if err := request.Context().Err(); err != nil {
		return nil, err
	}
	req := request
	event := Event{Phase: "headers", Authority: req.URL.Host, Engine: "go", Profile: t.options.Profile, ProxySource: t.options.ProxySource, RouteID: routeID(t.options.ProxyURL + "\x00" + t.options.Scope)}
	event.UserAgentSource = userAgentSource(req)
	if t.options.Profile == Chrome133 {
		event.Engine = "utls"
	}
	defer func() {
		if err != nil {
			observeFailure(&event, err)
		}
		if response != nil {
			event.Protocol = response.Proto
			event.Status = response.StatusCode
		}
		t.emit(event)
	}()
	conn, alpn, resumed, err := t.connect(req)
	if err != nil {
		return nil, err
	}
	event.Resumed = resumed
	stop := context.AfterFunc(req.Context(), func() { _ = conn.Close() })
	var closeOnce sync.Once
	closeConn := func() { closeOnce.Do(func() { stop(); _ = conn.Close() }) }
	owned := true
	defer func() {
		if owned {
			closeConn()
		}
	}()
	req.Header.Del("Proxy-Authorization")
	if alpn == "h2" {
		stripH2HopHeaders(req.Header)
		h2, errNew := (&http2.Transport{}).NewClientConn(conn)
		if errNew != nil {
			return nil, &stageError{stage: "http2", cause: errNew}
		}
		response, err = h2.RoundTrip(req)
	} else if alpn == "" || alpn == "http/1.1" {
		var used bool
		var mu sync.Mutex
		onceDial := func(context.Context, string, string) (net.Conn, error) {
			mu.Lock()
			defer mu.Unlock()
			if used {
				return nil, errors.New("egress: replay prohibited")
			}
			used = true
			return conn, nil
		}
		h1 := &http.Transport{DialContext: onceDial, DialTLSContext: onceDial, DisableKeepAlives: true, TLSNextProto: make(map[string]func(string, *tls.Conn) http.RoundTripper)}
		response, err = h1.RoundTrip(req)
	} else {
		return nil, &stageError{stage: "alpn", cause: errors.New("unsupported negotiated protocol")}
	}
	if err != nil {
		return nil, err
	}
	owned = false
	response.Body = &ownedBody{ReadCloser: response.Body, release: closeConn}
	return response, nil
}

func (t *Transport) emit(e Event) {
	if t.options.Observer != nil {
		t.options.Observer(e)
	}
}
func (t *Transport) CloseIdleConnections() {} // Dedicated connections are owned by response bodies.

type ownedBody struct {
	io.ReadCloser
	release func()
	once    sync.Once
	err     error
}

func (b *ownedBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err != nil {
		_ = b.Close()
	}
	return n, err
}
func (b *ownedBody) Close() error {
	b.once.Do(func() { b.release(); b.err = b.ReadCloser.Close() })
	return b.err
}
