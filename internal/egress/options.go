// Package egress owns final-hop HTTP transports, independent of provider business logic.
package egress

import (
	"context"
	"crypto/x509"
	"errors"
	"io"
	"net/http"
	"sync"
)

const (
	Chrome133 = "chrome-133-utls-1.8.2"
	GoTLS     = "go-standard"
	Cronet150 = "cronet-" + CronetChromiumVersion
)

// ErrNativeWSSUnavailable is returned when an explicit native-only WSS route
// is requested but the current native binding cannot transfer WebSocket frames.
var ErrNativeWSSUnavailable = errors.New("wss_native_unavailable")

// Options is an immutable snapshot. Authentication headers remain per request.
type Options struct {
	Profile       string
	ProxyURL      string
	ProxySource   string
	Scope         string
	NativeLibrary string
	Observer      func(Event)
	RootCAs       *x509.CertPool
}

// Event deliberately excludes URLs, headers, bodies and raw errors/credentials.
type Event struct {
	Authority   string
	Phase       string
	Engine      string
	Profile     string
	ProxySource string
	RouteID     string
	Protocol    string
	Reused      bool
	Resumed     bool
	Status      int
	ErrorClass  string
	// FailureClass and FailureDetail describe where a failed attempt stopped:
	// the coarse category (dns, tcp, reset, tls, proxy, timeout, offline, quic,
	// http2, canceled, other) and the exact Chromium net error behind it.
	// FailureMessage carries the transport's own description for diagnosis.
	FailureClass    string
	FailureDetail   string
	FailureMessage  string
	UserAgentSource string
}

type headerSourceKey struct{}

// WithUserAgentSource records provenance, never the header value.
func WithUserAgentSource(ctx context.Context, source string) context.Context {
	return context.WithValue(ctx, headerSourceKey{}, source)
}

// RedirectPolicy preserves upstream redirects as responses. The transport never
// follows them internally or forwards credentials to a newly supplied authority.
func RedirectPolicy(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }

func closeRequestBody(r *http.Request) {
	if r != nil && r.Body != nil {
		_ = r.Body.Close()
	}
}

func userAgentSource(r *http.Request) string {
	if r != nil {
		if source, ok := r.Context().Value(headerSourceKey{}).(string); ok && source != "" {
			return source
		}
	}
	return "unknown"
}

// ownRequestBody gives transport and cancellation paths one shared close owner.
// Request.Clone preserves the caller's headers and context without reading bytes.
func ownRequestBody(r *http.Request) *http.Request {
	if r == nil {
		return nil
	}
	r = r.Clone(r.Context())
	if r.Body != nil && r.Body != http.NoBody {
		r.Body = &ownedUploadBody{ReadCloser: r.Body}
	}
	return r
}

type ownedUploadBody struct {
	io.ReadCloser
	once sync.Once
	err  error
}

func (b *ownedUploadBody) Close() error {
	b.once.Do(func() { b.err = b.ReadCloser.Close() })
	return b.err
}
