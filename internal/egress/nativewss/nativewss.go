// Package nativewss defines the Go side of the native Chromium WSS boundary.
// Tagged builds can use the purego adapter after an explicit artifact and SHA
// check; default builds retain the fail-closed stub and never load native code.
package nativewss

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"
)

var (
	// ErrUnavailable means no verified native Chromium WebSocket implementation
	// is present. Callers must not turn this into a Go TLS fallback silently.
	ErrUnavailable = errors.New("nativewss: unavailable")
	// ErrABIMismatch means the loaded helper does not implement the requested
	// ABI major/minor contract.
	ErrABIMismatch      = errors.New("nativewss: ABI mismatch")
	ErrInvalidHandshake = errors.New("nativewss: invalid handshake")
	ErrInvalidMessage   = errors.New("nativewss: invalid message")
	ErrInvalidClose     = errors.New("nativewss: invalid close")
)

const (
	ABIMajor uint32 = 2
	ABIMinor uint32 = 0
)

// ABIVersion is reported by a helper before any connection is opened.
type ABIVersion struct {
	Major uint32
	Minor uint32
}

// Validate accepts a helper with the same ABI major and at least the requested
// minor contract. A future incompatible major is always rejected.
func (v ABIVersion) Validate(required ABIVersion) error {
	if v.Major != required.Major || v.Minor < required.Minor {
		return fmt.Errorf("%w: got %d.%d, require %d.%d", ErrABIMismatch, v.Major, v.Minor, required.Major, required.Minor)
	}
	return nil
}

// Header is copied by Handshake.Owned. Its values are HTTP handshake fields;
// this package does not synthesize authentication or business headers.
type Header struct {
	Name  string
	Value string
}

// OriginPolicy makes the absence of a browser page origin an explicit
// handshake decision. Chromium always serializes an Origin field for its
// WebSocket opening request, so a native adapter must never silently choose a
// value when Origin is empty.
type OriginPolicy uint8

const (
	// OriginPolicyExplicit requires Handshake.Origin to contain an absolute
	// http(s) origin.
	OriginPolicyExplicit OriginPolicy = iota
	// OriginPolicyDeriveHTTPSFromURL permits an empty Origin. The native
	// adapter derives https://<wss-authority> only after this policy is chosen.
	OriginPolicyDeriveHTTPSFromURL
)

// Handshake contains only transport-level WSS setup. Headers are borrowed by
// Dial until it returns; implementations must copy anything retained after it
// returns. URL must be wss:// and ProxyURL, when present, is an explicit
// transport route.
type Handshake struct {
	URL          string
	ProxyURL     string
	Origin       string
	OriginPolicy OriginPolicy
	Subprotocols []string
	Profile      string
	UserAgent    string
	Headers      []Header
	Deadline     time.Time
}

// Owned returns a private copy suitable for an implementation that needs to
// retain handshake data. It does not retain caller-owned header backing arrays.
func (h Handshake) Owned() Handshake {
	h.Headers = append([]Header(nil), h.Headers...)
	h.Subprotocols = append([]string(nil), h.Subprotocols...)
	return h
}

func (h Handshake) validate() error {
	u, err := url.Parse(h.URL)
	if err != nil || u.Scheme != "wss" || u.Host == "" || u.User != nil {
		return fmt.Errorf("%w: URL must be an absolute wss URL without userinfo", ErrInvalidHandshake)
	}
	if hasURLControl(h.URL) || hasURLControl(h.ProxyURL) || hasURLControl(h.Origin) {
		return fmt.Errorf("%w: URL, proxy or origin contains control bytes", ErrInvalidHandshake)
	}
	if h.ProxyURL != "" {
		proxy, err := url.Parse(h.ProxyURL)
		if err != nil || proxy.Hostname() == "" || proxy.Path != "" || proxy.RawQuery != "" ||
			proxy.ForceQuery || proxy.Fragment != "" || strings.ContainsAny(h.ProxyURL, " \\") ||
			(proxy.Scheme != "http" && proxy.Scheme != "https" && proxy.Scheme != "socks5" && proxy.Scheme != "socks5h") {
			return fmt.Errorf("%w: proxy URL must specify one absolute http, https, socks5 or socks5h route", ErrInvalidHandshake)
		}
		if proxy.User != nil {
			password, hasPassword := proxy.User.Password()
			username := proxy.User.Username()
			if (proxy.Scheme != "socks5" && proxy.Scheme != "socks5h") || !hasPassword ||
				len(username) == 0 || len(username) > 255 || len(password) == 0 || len(password) > 255 ||
				hasURLControl(username) || hasURLControl(password) {
				return fmt.Errorf("%w: authenticated proxy requires bounded SOCKS5 username and password", ErrInvalidHandshake)
			}
		}
	}
	switch h.OriginPolicy {
	case OriginPolicyExplicit:
		if h.Origin == "" {
			return fmt.Errorf("%w: explicit origin policy requires an absolute http(s) origin", ErrInvalidHandshake)
		}
	case OriginPolicyDeriveHTTPSFromURL:
		if h.Origin != "" {
			return fmt.Errorf("%w: derived origin policy requires an empty origin", ErrInvalidHandshake)
		}
	default:
		return fmt.Errorf("%w: unsupported origin policy %d", ErrInvalidHandshake, h.OriginPolicy)
	}
	if h.Origin != "" {
		origin, err := url.Parse(h.Origin)
		if err != nil || origin.Host == "" || origin.User != nil ||
			(origin.Scheme != "http" && origin.Scheme != "https") ||
			origin.Path != "" || origin.RawQuery != "" || origin.Fragment != "" {
			return fmt.Errorf("%w: origin must be an absolute http(s) origin without path, query or fragment", ErrInvalidHandshake)
		}
	}
	for _, protocol := range h.Subprotocols {
		if !isHTTPToken(protocol) {
			return fmt.Errorf("%w: invalid subprotocol", ErrInvalidHandshake)
		}
	}
	for _, header := range h.Headers {
		if !isHTTPToken(header.Name) || hasHeaderControl(header.Value) {
			return fmt.Errorf("%w: invalid header", ErrInvalidHandshake)
		}
		// Chromium adds the WebSocket opening fields itself. Allowing callers to
		// inject them would create duplicate or contradictory handshake state.
		name := strings.ToLower(header.Name)
		switch {
		case name == "upgrade", name == "connection", name == "host", name == "origin":
			return fmt.Errorf("%w: reserved handshake header %q", ErrInvalidHandshake, header.Name)
		case strings.HasPrefix(name, "sec-websocket-"):
			return fmt.Errorf("%w: reserved handshake header %q", ErrInvalidHandshake, header.Name)
		}
	}
	return nil
}

func hasURLControl(value string) bool {
	for i := 0; i < len(value); i++ {
		if value[i] < 0x20 || value[i] == 0x7f {
			return true
		}
	}
	return false
}

func hasHeaderControl(value string) bool {
	for i := 0; i < len(value); i++ {
		if (value[i] < 0x20 && value[i] != '\t') || value[i] == 0x7f {
			return true
		}
	}
	return false
}

func isHTTPToken(value string) bool {
	if value == "" {
		return false
	}
	for i := 0; i < len(value); i++ {
		c := value[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') ||
			(c >= '0' && c <= '9') || strings.ContainsRune("!#$%&'*+-.^_`|~", rune(c)) {
			continue
		}
		return false
	}
	return true
}

// MessageType identifies a logical WebSocket message. Chromium handles wire
// continuation frames and control traffic internally.
type MessageType uint8

const (
	MessageText   MessageType = 1
	MessageBinary MessageType = 2
)

// Message owns Payload after it is returned from ReadMessage. SendMessage
// copies or finishes consuming the supplied bytes before returning.
type Message struct {
	Type    MessageType
	Payload []byte
}

func (m Message) validate() error {
	if m.Type != MessageText && m.Type != MessageBinary {
		return fmt.Errorf("%w: unknown message type %d", ErrInvalidMessage, m.Type)
	}
	return nil
}

// ValidateClose restricts close codes to the pinned Chromium Channel's
// supported subset and validates UTF-8 and reason size. Adapters must call it
// before StartClosingHandshake instead of silently replacing invalid input.
func ValidateClose(code uint16, reason []byte) error {
	validCode := code == 1000 || code == 1001 || (code >= 1002 && code <= 1003) ||
		(code >= 1007 && code <= 1013) || (code >= 3000 && code <= 4999)
	if !validCode || len(reason) > 123 || !utf8.Valid(reason) {
		return fmt.Errorf("%w: code=%d reason-bytes=%d", ErrInvalidClose, code, len(reason))
	}
	return nil
}

type State uint8

const (
	StateNew State = iota
	StateConnecting
	StateOpen
	StateClosing
	StateClosed
	StateFailed
)

// Error exposes a stable status class while keeping native details optional.
type Error struct {
	Status     int32
	NativeCode int64
	Message    string
}

// StatusTimeout is the native ABI's operation timeout status.
const StatusTimeout int32 = -6

func (e Error) Error() string {
	return fmt.Sprintf("nativewss: status=%d (%s)", e.Status, e.Message)
}

func (e Error) Timeout() bool { return e.Status == StatusTimeout }

func (e Error) Temporary() bool { return e.Timeout() }

// Conn owns one upgraded WSS stream. One reader and one writer may operate
// concurrently; each direction is serialized independently. Close and Cancel
// may race pending operations and must wake affected waiters. State and
// LastError return snapshots. Destroy is the final, exactly-once release after
// cancellation and after callers have stopped and joined all active methods.
// A graceful Close does not release the native handle.
type Conn interface {
	Cancel() error
	Close(code uint16, reason []byte) error
	Destroy()
	State() State
	SendMessage(Message) error
	ReadMessage() (Message, error)
	LastError() Error
}

// Dialer is the only Go boundary a future cgo/native adapter needs to satisfy.
// A native implementation may return a connecting handle internally and wait
// for its opening handshake before Dial returns. Context cancellation must
// invoke the native cancel path while that wait is pending; it must not rely on
// a Go TLS fallback or leave a Chromium request running in the background.
// The adapter must validate ABI before returning a live connection.
type Dialer interface {
	ABIVersion() ABIVersion
	Dial(context.Context, Handshake) (Conn, error)
}

// StubDialer makes the absence of a verified helper explicit in tests and
// wiring code. It never opens a socket or invokes a fallback transport.
type StubDialer struct {
	Version ABIVersion
}

func NewStubDialer() StubDialer {
	return StubDialer{Version: ABIVersion{Major: ABIMajor, Minor: ABIMinor}}
}

func (d StubDialer) ABIVersion() ABIVersion { return d.Version }

func (d StubDialer) Dial(ctx context.Context, handshake Handshake) (Conn, error) {
	if ctx == nil {
		return nil, fmt.Errorf("%w: nil context", ErrInvalidHandshake)
	}
	if err := handshake.validate(); err != nil {
		return nil, err
	}
	if err := d.Version.Validate(ABIVersion{Major: ABIMajor, Minor: ABIMinor}); err != nil {
		return nil, err
	}
	return nil, ErrUnavailable
}
