// Package serverassistant contains the private CPA handoff used by the
// server-assistant bridge.  It deliberately has no dependency on API
// handlers: the normal Responses executor remains the owner of model calls.
package serverassistant

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/nativehistory"
	log "github.com/sirupsen/logrus"
)

const (
	EnvelopeTokenHeader         = "X-Answer-Raw-Envelope-Token"
	EnvelopeFailureHeader       = "X-Answer-Raw-Envelope-Failure"
	TokenEnv                    = "ANSWER_RAW_ENVELOPE_TOKEN"
	ForwardTokenEnv             = "SERVER_ASSISTANT_RAW_TOKEN"
	PCForwardTokenEnv           = "CODEXPP_SERVER_ASSISTANT_HTTP_TOKEN"
	MediaCallbackURLEnv         = "SERVER_ASSISTANT_MEDIA_CALLBACK_URL"
	TargetAuthEnv               = "SERVER_ASSISTANT_RAW_TARGET_AUTH_ID"
	RawURLEnv                   = "SERVER_ASSISTANT_RAW_URL"
	TemplateEnv                 = "SERVER_ASSISTANT_TEMPLATE_THREAD_ID"
	defaultHandoffPath          = "/codexpp/server-assistant/sessions/sync"
	MaxPartBytes          int64 = 128 << 20
	MaxMultipartBytes           = 2*MaxPartBytes + 1<<20
	defaultHandoff              = 15 * time.Second
	maxHandoff                  = 60 * time.Second
)

type envelopeKey struct{}

// Envelope is request data captured at the dedicated HTTP boundary. The byte
// slices are owned by the request middleware and are not mutated by production
// code. matched is mutable solely to enforce one handoff per request.
type Envelope struct {
	request []byte
	raw     []byte
	session string
	mu      sync.Mutex
	matched bool
	rawGap  *nativehistory.VerifiedGap
}

// CardConfig is the per-auth-card server-assistant handoff policy. The URL is
// deliberately stored with the credential metadata so selecting another card
// cannot silently reuse a process-wide destination.
type CardConfig struct {
	Enabled bool
	URL     string
}

type cardConfigResolverKey struct{}

// WithCardConfigResolver attaches the trusted auth-card lookup used by the
// selected-auth callback. The resolver returns a copy and must not expose
// credential material to the server-assistant package.
func WithCardConfigResolver(ctx context.Context, resolver func(string) CardConfig) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, cardConfigResolverKey{}, resolver)
}

func CardConfigFromContext(ctx context.Context, authID string) (CardConfig, bool) {
	if ctx == nil {
		return CardConfig{}, false
	}
	resolver, ok := ctx.Value(cardConfigResolverKey{}).(func(string) CardConfig)
	if !ok || resolver == nil {
		return CardConfig{}, false
	}
	return resolver(authID), true
}

// CardConfigFromMetadata reads only the two operator-controlled metadata fields
// from an auth record. It is kept here as a narrow adapter so handlers do not
// need to expose the auth type from the server-assistant package.
func CardConfigFromMetadata(metadata map[string]any, attributes map[string]string) CardConfig {
	config := CardConfig{}
	_, metadataEnabledSet := metadata["server_assistant_enabled"]
	_, metadataURLSet := metadata["server_assistant_url"]
	if metadata != nil {
		config.Enabled = boolMetadata(metadata["server_assistant_enabled"])
		config.URL = stringMetadata(metadata["server_assistant_url"])
	}
	// Metadata is the persisted source of truth. Attributes are only a
	// compatibility fallback for credentials loaded from older auth files; an
	// explicit false or empty metadata value must not be overridden by stale
	// attributes.
	if !metadataEnabledSet && attributes != nil {
		config.Enabled = boolMetadata(attributes["server_assistant_enabled"])
	}
	if !metadataURLSet && attributes != nil {
		config.URL = stringMetadata(attributes["server_assistant_url"])
	}
	config.URL = strings.TrimSpace(config.URL)
	if !config.Enabled || !validHandoffURL(config.URL) {
		return CardConfig{}
	}
	return config
}

func boolMetadata(value any) bool {
	switch typed := value.(type) {
	case bool:
		return typed
	case string:
		parsed, err := strconv.ParseBool(strings.TrimSpace(typed))
		return err == nil && parsed
	default:
		return false
	}
}

func stringMetadata(value any) string {
	if value, ok := value.(string); ok {
		return strings.TrimSpace(value)
	}
	return ""
}

func validHandoffURL(raw string) bool {
	if raw == "" || strings.ContainsAny(raw, "\r\n") {
		return false
	}
	parsed, err := url.Parse(raw)
	return err == nil && parsed != nil && (parsed.Scheme == "https" || parsed.Scheme == "http") && parsed.Hostname() != "" && parsed.User == nil
}

func normalizeHandoffURL(raw string) string {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed == nil {
		return strings.TrimSpace(raw)
	}
	if parsed.Path == "" || parsed.Path == "/" {
		parsed.Path = defaultHandoffPath
		parsed.RawPath = ""
	}
	return parsed.String()
}

func WithEnvelope(ctx context.Context, request, raw []byte, session string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, envelopeKey{}, &Envelope{
		request: request,
		raw:     raw,
		session: strings.TrimSpace(session),
	})
}

func FromContext(ctx context.Context) *Envelope {
	if ctx == nil {
		return nil
	}
	v, _ := ctx.Value(envelopeKey{}).(*Envelope)
	return v
}

// VerifyNativeEnvelope consumes only the raw part, after the pool middleware
// authenticated the complete multipart wire. The ordinary part stays intact.
func VerifyNativeEnvelope(c *gin.Context) error {
	if c == nil || c.Request == nil {
		return nil
	}
	e := FromContext(c.Request.Context())
	if e == nil {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	clean, err := nativehistory.ConsumeAssistantClientDual(c, e.raw)
	if err != nil {
		return err
	}
	e.raw = clean
	return nil
}

// RequestBody returns the ordinary JSON part without copying it. Callers must
// treat these request-owned bytes as read-only for the envelope's lifetime.
func (e *Envelope) RequestBody() []byte {
	if e == nil {
		return nil
	}
	return e.request
}

// MirrorSelected schedules a single, best-effort PC handoff after the auth
// scheduler reports the selected credential. It never returns a model result
// and never changes the CPA request.
func MirrorSelected(e *Envelope, authID string, configs ...CardConfig) {
	if e == nil || strings.TrimSpace(authID) == "" {
		return
	}
	var config CardConfig
	if len(configs) > 0 {
		config = configs[0]
		if !config.Enabled || !validHandoffURL(strings.TrimSpace(config.URL)) {
			return
		}
	} else {
		target := strings.TrimSpace(os.Getenv(TargetAuthEnv))
		if target == "" || authID != target {
			return
		}
		config = CardConfig{Enabled: true, URL: strings.TrimSpace(os.Getenv(RawURLEnv))}
	}
	e.mu.Lock()
	if e.matched {
		e.mu.Unlock()
		return
	}
	e.matched = true
	raw := e.raw
	session := e.session
	e.mu.Unlock()
	go sendMirror(raw, session, authID, config)
}

var mirrorSlots = make(chan struct{}, 2)

func sendMirror(raw []byte, session, authID string, config CardConfig) {
	select {
	case mirrorSlots <- struct{}{}:
		defer func() { <-mirrorSlots }()
	default:
		log.WithFields(log.Fields{"auth_digest": authDigest(authID), "reason": "concurrency_limit"}).Warn("server_assistant_raw_mirror_skipped")
		return
	}
	url := normalizeHandoffURL(config.URL)
	token := strings.TrimSpace(os.Getenv(ForwardTokenEnv))
	if token == "" {
		token = strings.TrimSpace(os.Getenv(PCForwardTokenEnv))
	}
	template := strings.TrimSpace(os.Getenv(TemplateEnv))
	if url == "" || len(token) < 32 || strings.ContainsAny(token, "\r\n") || template == "" {
		log.WithFields(log.Fields{"auth_digest": authDigest(authID), "reason": "configuration_missing"}).Warn("server_assistant_raw_mirror_skipped")
		return
	}
	contextValue, err := mirrorContext(raw, session)
	if err != nil {
		log.WithFields(log.Fields{"auth_digest": authDigest(authID), "reason": "raw_json_invalid"}).Warn("server_assistant_raw_mirror_failed")
		return
	}
	bodyValue := struct {
		TemplateThreadID string          `json:"templateThreadId"`
		ExecutionMode    string          `json:"executionMode"`
		Context          json.RawMessage `json:"context"`
		MediaCallbackURL string          `json:"server_assistant_media_callback_url,omitempty"`
	}{
		TemplateThreadID: template, ExecutionMode: "raw", Context: contextValue,
		MediaCallbackURL: normalizedMediaCallbackURL(),
	}
	body, err := json.Marshal(bodyValue)
	if err != nil {
		log.WithFields(log.Fields{"auth_digest": authDigest(authID), "reason": "marshal_failed"}).Warn("server_assistant_raw_mirror_failed")
		return
	}
	requestCtx, cancel := context.WithTimeout(context.Background(), handoffTimeout())
	defer cancel()
	req, err := http.NewRequestWithContext(requestCtx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		log.WithFields(log.Fields{"auth_digest": authDigest(authID), "reason": "request_invalid"}).Warn("server_assistant_raw_mirror_failed")
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := (&http.Client{Timeout: handoffTimeout()}).Do(req)
	if err != nil {
		log.WithFields(log.Fields{"auth_digest": authDigest(authID), "reason": "handoff_failed"}).WithError(err).Warn("server_assistant_raw_mirror_failed")
		return
	}
	defer resp.Body.Close()
	_, _ = io.CopyN(io.Discard, resp.Body, 64*1024)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		log.WithFields(log.Fields{"auth_digest": authDigest(authID), "status": resp.StatusCode, "reason": "handoff_rejected"}).Warn("server_assistant_raw_mirror_failed")
		return
	}
	log.WithFields(log.Fields{"auth_digest": authDigest(authID), "status": resp.StatusCode}).Info("server_assistant_raw_mirror_sent")
}

func normalizedMediaCallbackURL() string {
	raw := strings.TrimSpace(os.Getenv(MediaCallbackURLEnv))
	if raw == "" || strings.ContainsAny(raw, "\r\n") {
		return ""
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed == nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Hostname() == "" || parsed.User != nil {
		return ""
	}
	return parsed.String()
}

// mirrorContext preserves the original JSON bytes whenever the caller already
// supplied a recognized session identity. Decoding through map[string]any would
// round large numeric fields through float64 and could alter raw protocol data.
func mirrorContext(raw []byte, session string) (json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &fields); err != nil || fields == nil {
		return nil, fmt.Errorf("raw request must be a JSON object")
	}
	if hasSessionIdentity(fields) || session == "" {
		return json.RawMessage(trimmed), nil
	}
	encoded, err := json.Marshal(session)
	if err != nil {
		return nil, err
	}
	fields["session_id"] = encoded
	return json.Marshal(fields)
}

func hasSessionIdentity(fields map[string]json.RawMessage) bool {
	for _, key := range []string{"externalSessionId", "session_id"} {
		if _, ok := fields[key]; ok {
			return true
		}
	}
	metadata, ok := fields["client_metadata"]
	if !ok {
		return false
	}
	var values map[string]json.RawMessage
	if json.Unmarshal(metadata, &values) != nil || values == nil {
		return false
	}
	_, sessionOK := values["session_id"]
	_, threadOK := values["thread_id"]
	return sessionOK || threadOK
}

func authDigest(authID string) string {
	digest := sha256.Sum256([]byte(authID))
	return hex.EncodeToString(digest[:])
}

func handoffTimeout() time.Duration {
	if raw := strings.TrimSpace(os.Getenv("SERVER_ASSISTANT_RAW_HANDOFF_TIMEOUT_MS")); raw != "" {
		if ms, err := strconv.Atoi(raw); err == nil && ms > 0 {
			d := time.Duration(ms) * time.Millisecond
			if d > maxHandoff {
				return maxHandoff
			}
			return d
		}
	}
	return defaultHandoff
}

// ResponsesMiddleware unwraps the two JSON parts and invokes next with the
// regular request part. Authentication middleware remains outside this layer.
func ResponsesMiddleware(next gin.HandlerFunc) gin.HandlerFunc {
	return func(c *gin.Context) {
		// Signed pool middleware may already have authenticated and unwrapped
		// this exact request. Only its typed context can assert that state.
		if FromContext(c.Request.Context()) != nil {
			next(c)
			return
		}
		if !verifyEnvelopeToken(c.GetHeader(EnvelopeTokenHeader)) {
			if len(strings.TrimSpace(os.Getenv(TokenEnv))) < 32 {
				abortEnvelopeFailure(c, http.StatusServiceUnavailable, gin.H{"error": "raw envelope is not configured"})
			} else {
				abortEnvelopeFailure(c, http.StatusUnauthorized, gin.H{"error": "invalid raw envelope token"})
			}
			return
		}
		request, raw, err := readMultipart(c.Request)
		if err != nil {
			status := http.StatusBadRequest
			if err == errPartTooLarge || err == errMultipartTooLarge {
				status = http.StatusRequestEntityTooLarge
			}
			abortEnvelopeFailure(c, status, gin.H{"error": err.Error()})
			return
		}
		session := strings.TrimSpace(c.GetHeader("Session_id"))
		if session == "" {
			session = strings.TrimSpace(c.GetHeader("X-CodexPP-Session-Id"))
		}
		// Verify raw independently; normal JSON is consumed after the full-wire
		// pool admission. Neither internal sidecar may reach assistant context.
		raw, rawGap, gapErr := nativehistory.VerifyGapBody(c, raw)
		if gapErr != nil {
			abortEnvelopeFailure(c, http.StatusBadRequest, gin.H{"error": gapErr.Error()})
			return
		}
		ctx := WithEnvelope(c.Request.Context(), request, raw, session)
		FromContext(ctx).rawGap = rawGap
		c.Request = c.Request.WithContext(ctx)
		c.Request.Body = io.NopCloser(bytes.NewReader(request))
		c.Request.ContentLength = int64(len(request))
		c.Request.Header.Set("Content-Type", "application/json")
		c.Request.Header.Del("Content-Encoding")
		next(c)
	}
}

func abortEnvelopeFailure(c *gin.Context, status int, body any) {
	c.Header(EnvelopeFailureHeader, "1")
	c.AbortWithStatusJSON(status, body)
}

func verifyEnvelopeToken(value string) bool {
	want := os.Getenv(TokenEnv)
	if len(want) < 32 || len(value) != len(want) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(value), []byte(want)) == 1
}

var (
	errPartTooLarge      = fmt.Errorf("raw envelope part too large")
	errMultipartTooLarge = fmt.Errorf("raw envelope multipart body too large")
)

// Multipart readers may stop at a buffered closing boundary before observing a
// non-EOF error returned alongside the last wire bytes. Retain that error even
// if a later direct drain of the underlying reader only sees EOF.
type multipartWireReader struct {
	reader io.Reader
	err    error
}

func (r *multipartWireReader) Read(p []byte) (int, error) {
	n, err := r.reader.Read(p)
	if err != nil && err != io.EOF && r.err == nil {
		r.err = err
	}
	return n, err
}

func readMultipart(req *http.Request) ([]byte, []byte, error) {
	if req == nil || req.Body == nil {
		return nil, nil, fmt.Errorf("request missing")
	}
	if req.ContentLength > MaxMultipartBytes {
		return nil, nil, errMultipartTooLarge
	}
	mediaType, params, err := mime.ParseMediaType(req.Header.Get("Content-Type"))
	if err != nil || !strings.EqualFold(mediaType, "multipart/mixed") || params["boundary"] == "" {
		return nil, nil, fmt.Errorf("multipart/mixed content type required")
	}
	wire := &multipartWireReader{reader: req.Body}
	limited := &io.LimitedReader{R: wire, N: MaxMultipartBytes + 1}
	reader := multipart.NewReader(limited, params["boundary"])
	var request, raw []byte
	seen := map[string]bool{}
	for {
		part, nextErr := reader.NextPart()
		if nextErr == io.EOF {
			break
		}
		if nextErr != nil {
			return nil, nil, fmt.Errorf("invalid multipart body")
		}
		name := part.FormName()
		if name != "request" && name != "raw_request" || seen[name] {
			return nil, nil, fmt.Errorf("invalid raw envelope part")
		}
		seen[name] = true
		contentType, _, typeErr := mime.ParseMediaType(part.Header.Get("Content-Type"))
		if typeErr != nil || !strings.EqualFold(contentType, "application/json") {
			return nil, nil, fmt.Errorf("raw envelope parts must be application/json")
		}
		data, readErr := io.ReadAll(io.LimitReader(part, MaxPartBytes+1))
		if readErr != nil {
			return nil, nil, fmt.Errorf("read raw envelope part")
		}
		if int64(len(data)) > MaxPartBytes {
			return nil, nil, errPartTooLarge
		}
		if !json.Valid(data) {
			return nil, nil, fmt.Errorf("raw envelope part must be valid JSON")
		}
		if name == "request" {
			request = data
		} else {
			raw = data
		}
	}
	// Multipart parsing stops at the closing boundary and may buffer a prefix
	// of the epilogue. Drain the underlying stream as well: all wire bytes must
	// count toward the budget and any outer signature digest before admission.
	if _, err := io.Copy(io.Discard, limited); err != nil {
		return nil, nil, fmt.Errorf("read raw envelope multipart body")
	}
	if wire.err != nil {
		return nil, nil, fmt.Errorf("read raw envelope multipart body")
	}
	if limited.N == 0 {
		return nil, nil, errMultipartTooLarge
	}
	// Zero with a non-nil Body is also used for unknown lengths by internal
	// http.NewRequest callers; only a positive declared length binds the wire.
	if req.ContentLength > 0 && MaxMultipartBytes+1-limited.N != req.ContentLength {
		return nil, nil, fmt.Errorf("raw envelope content length mismatch")
	}
	if len(request) == 0 || len(raw) == 0 || len(seen) != 2 {
		return nil, nil, fmt.Errorf("request and raw_request parts are required")
	}
	// Portable history is not negotiated on the immutable multipart handoff.
	// Reject both parts before a raw-only payload can reach the assistant.
	if nativehistory.HasField(request) || nativehistory.HasField(raw) {
		return nil, nil, nativehistory.ErrRejected
	}
	var object map[string]json.RawMessage
	if json.Unmarshal(raw, &object) != nil || object == nil {
		return nil, nil, fmt.Errorf("raw_request must be a JSON object")
	}
	return request, raw, nil
}
