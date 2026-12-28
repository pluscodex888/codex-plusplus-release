// Package linuxvmrelay is the Go gateway side of the outbound LinuxVM link.
// It terminates the public WebSocket, keeps no tenant payload interpretation,
// and forwards only the small HTTP envelope required by linuxvm-control.
package linuxvmrelay

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

const (
	DefaultPublicPath     = "/terminal-control/v1/linuxvm/ws"
	DefaultInternalPrefix = "/internal/v1/"
	DefaultMaxBody        = 4 << 20
)

var (
	ErrInvalidConfig = errors.New("invalid LinuxVM relay configuration")
	ErrInvalidFrame  = errors.New("invalid LinuxVM relay frame")
	ErrUnavailable   = errors.New("LinuxVM relay unavailable")
)

type Config struct {
	PublicPath       string
	NodeTokens       map[string]string
	InternalHMAC     []byte
	MaxBody          int
	RequestTimeout   time.Duration
	HeartbeatTimeout time.Duration
}

func (c Config) Validate() error {
	if strings.TrimSpace(c.PublicPath) == "" || !strings.HasPrefix(c.PublicPath, "/") ||
		strings.ContainsAny(c.PublicPath, "?#\r\n") ||
		len(c.InternalHMAC) < 32 || len(c.NodeTokens) == 0 {
		return ErrInvalidConfig
	}
	if c.MaxBody < 1024 || c.MaxBody > 16<<20 || c.RequestTimeout <= 0 || c.HeartbeatTimeout <= 0 {
		return ErrInvalidConfig
	}
	for nodeID, token := range c.NodeTokens {
		if !safeIdentifier(nodeID, 128) || len(token) < 32 || len(token) > 4096 {
			return ErrInvalidConfig
		}
	}
	return nil
}

type Relay struct {
	cfg      Config
	now      func() time.Time
	mu       sync.RWMutex
	sessions map[string]*session
	leases   map[string]string
	nonces   map[string]time.Time
	message  atomic.Uint64
}

type session struct {
	relay      *Relay
	conn       *websocket.Conn
	nodeID     string
	generation int64
	sendMu     sync.Mutex
	stateMu    sync.Mutex
	inSeq      uint64
	outSeq     uint64
	pending    map[string]chan Envelope
	closed     chan struct{}
	closeOnce  sync.Once
}

type Envelope struct {
	ProtocolVersion int             `json:"protocol_version"`
	SchemaVersion   int             `json:"schema_version"`
	MessageID       string          `json:"message_id"`
	CorrelationID   string          `json:"correlation_id,omitempty"`
	NodeID          string          `json:"node_id"`
	LeaseID         string          `json:"lease_id,omitempty"`
	InstanceID      string          `json:"instance_id,omitempty"`
	Generation      int64           `json:"generation"`
	FenceEpoch      int64           `json:"fence_epoch,omitempty"`
	Sequence        uint64          `json:"sequence"`
	Kind            string          `json:"kind"`
	Body            json.RawMessage `json:"body,omitempty"`
}

type httpRequest struct {
	Method  string              `json:"method"`
	Path    string              `json:"path"`
	Headers map[string][]string `json:"headers,omitempty"`
	Body    []byte              `json:"body,omitempty"`
}

// legacyHTTPRequest matches the pre-v1 LinuxVM relay client, which decoded
// the body envelope as a JSON string instead of a byte slice. It is used only
// for the narrowly identified compatibility retry in Dispatch.
type httpResponse struct {
	Status  int                 `json:"status"`
	Headers map[string][]string `json:"headers,omitempty"`
	Body    []byte              `json:"body,omitempty"`
}

func New(cfg Config) (*Relay, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return &Relay{
		cfg:      cfg,
		now:      time.Now,
		sessions: make(map[string]*session),
		leases:   make(map[string]string),
		nonces:   make(map[string]time.Time),
	}, nil
}

func (r *Relay) WebSocket(w http.ResponseWriter, req *http.Request) {
	if r == nil || req.Method != http.MethodGet || !websocket.IsWebSocketUpgrade(req) {
		notFound(w)
		return
	}
	nodeID := strings.TrimSpace(req.Header.Get("X-LinuxVM-Node-ID"))
	token := req.Header.Get("X-LinuxVM-Node-Token")
	if !r.validNodeToken(nodeID, token) {
		notFound(w)
		return
	}
	upgrader := websocket.Upgrader{
		HandshakeTimeout: 10 * time.Second,
		CheckOrigin:      func(*http.Request) bool { return true },
	}
	conn, err := upgrader.Upgrade(w, req, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	conn.SetReadLimit(int64(r.cfg.MaxBody))
	_ = conn.SetReadDeadline(r.now().Add(10 * time.Second))
	first, err := readEnvelope(conn, r.cfg.MaxBody)
	if err != nil || first.Kind != "hello" || first.NodeID != nodeID || first.Generation < 1 || first.Sequence != 1 {
		return
	}
	item := &session{relay: r, conn: conn, nodeID: nodeID, generation: first.Generation, pending: make(map[string]chan Envelope), closed: make(chan struct{})}
	if !r.install(item) {
		return
	}
	defer r.remove(item)
	var helloBody struct {
		LeaseIDs []string `json:"lease_ids"`
	}
	if len(first.Body) > 0 && json.Unmarshal(first.Body, &helloBody) == nil {
		r.mu.Lock()
		for _, leaseID := range helloBody.LeaseIDs {
			if safeIdentifier(strings.TrimSpace(leaseID), 128) {
				r.leases[strings.TrimSpace(leaseID)] = nodeID
			}
		}
		r.mu.Unlock()
	}
	if err := item.send("hello.accepted", first.MessageID, map[string]any{"accepted": true}); err != nil {
		return
	}
	item.inSeq = first.Sequence
	conn.SetPongHandler(func(string) error { return conn.SetReadDeadline(r.now().Add(r.cfg.HeartbeatTimeout)) })
	_ = conn.SetReadDeadline(r.now().Add(r.cfg.HeartbeatTimeout))
	for {
		kind, raw, readErr := conn.ReadMessage()
		if readErr != nil || kind != websocket.BinaryMessage {
			return
		}
		envelope, decodeErr := decodeEnvelope(raw, r.cfg.MaxBody)
		if decodeErr != nil || envelope.NodeID != nodeID || envelope.Generation != item.generation || envelope.Sequence <= item.inSeq {
			return
		}
		item.inSeq = envelope.Sequence
		_ = conn.SetReadDeadline(r.now().Add(r.cfg.HeartbeatTimeout))
		switch envelope.Kind {
		case "heartbeat":
			if item.send("heartbeat.ack", envelope.MessageID, map[string]any{"online": true}) != nil {
				return
			}
		case "http.response", "fence.now.result":
			item.deliver(envelope)
		case "close":
			return
		default:
			if item.send("error", envelope.MessageID, map[string]string{"code": "UNKNOWN_KIND"}) != nil {
				return
			}
		}
	}
}

// Dispatch is the private Answer-to-LinuxVM short request bridge. It never
// accepts an absolute URL and forwards only /internal/v1/* paths.
func (r *Relay) Dispatch(w http.ResponseWriter, req *http.Request) {
	if r == nil || !strings.HasPrefix(req.URL.Path, DefaultInternalPrefix) {
		notFound(w)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, req.Body, int64(r.cfg.MaxBody)+1))
	if err != nil || len(body) > r.cfg.MaxBody || !r.verifyInternal(req, body) {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	input := httpRequest{Method: req.Method, Path: req.URL.Path, Headers: cloneHeaders(req.Header), Body: body}
	if !validHTTPRequest(input, r.cfg.MaxBody) {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	leaseID := leaseIDFromPath(input.Path)
	item := r.sessionFor(req.Header.Get("X-LinuxVM-Node-ID"), leaseID)
	if item == nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	messageID := r.nextMessageID()
	pendingIDs := []string{messageID}
	result := make(chan Envelope, 1)
	item.stateMu.Lock()
	item.pending[messageID] = result
	item.stateMu.Unlock()
	defer func() {
		item.stateMu.Lock()
		for _, pendingID := range pendingIDs {
			delete(item.pending, pendingID)
		}
		item.stateMu.Unlock()
	}()
	if err := item.sendWithID("http.request", messageID, "", input); err != nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	timer := time.NewTimer(r.cfg.RequestTimeout)
	defer timer.Stop()
	for {
		select {
		case <-req.Context().Done():
			w.WriteHeader(http.StatusGatewayTimeout)
			return
		case <-item.closed:
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		case envelope := <-result:
			var output httpResponse
			if envelope.Kind != "http.response" || !strictJSON(envelope.Body, &output) || !validHTTPResponse(output, r.cfg.MaxBody) {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			if output.Status < 100 || output.Status > 599 {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			code, message := upstreamRejectionDetail(output.Status, output.Body)
			if output.Status >= http.StatusBadRequest {
				bodyDigest := sha256.Sum256(body)
				firstByte := "none"
				for _, value := range body {
					if value > ' ' {
						firstByte = strconv.Itoa(int(value))
						break
					}
				}
				slog.Default().Warn("linuxvm relay upstream rejected", "status", output.Status, "code", code, "message", message, "request_body_bytes", len(body), "request_body_sha256", hex.EncodeToString(bodyDigest[:]), "request_body_json_valid", json.Valid(body), "request_body_first_nonspace_byte", firstByte)
			}
			for name, values := range output.Headers {
				for _, value := range values {
					w.Header().Add(name, value)
				}
			}
			w.WriteHeader(output.Status)
			_, _ = w.Write(output.Body)
			return
		case <-timer.C:
			w.WriteHeader(http.StatusGatewayTimeout)
			return
		}
	}
}

// upstreamRejectionDetail extracts only the bounded, structured error fields
// needed to diagnose a rejected control request. Request bodies, signatures,
// and arbitrary upstream bytes are deliberately never logged.
func upstreamRejectionDetail(status int, body []byte) (string, string) {
	var detail struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	_ = json.Unmarshal(body, &detail)
	code := strings.TrimSpace(detail.Error.Code)
	if code == "" {
		code = "HTTP_" + strconv.Itoa(status)
	}
	message := strings.Join(strings.Fields(detail.Error.Message), " ")
	if len(message) > 256 {
		message = message[:256]
	}
	return code, message
}

func (r *Relay) install(item *session) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if current := r.sessions[item.nodeID]; current != nil {
		if current.generation >= item.generation {
			return false
		}
		current.close()
	}
	r.sessions[item.nodeID] = item
	return true
}

func (r *Relay) remove(item *session) {
	item.close()
	r.mu.Lock()
	if r.sessions[item.nodeID] == item {
		delete(r.sessions, item.nodeID)
		for leaseID, nodeID := range r.leases {
			if nodeID == item.nodeID {
				delete(r.leases, leaseID)
			}
		}
	}
	r.mu.Unlock()
}

func (r *Relay) sessionFor(nodeID, leaseID string) *session {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if nodeID = strings.TrimSpace(nodeID); nodeID != "" {
		return r.sessions[nodeID]
	}
	if leaseID != "" {
		return r.sessions[r.leases[leaseID]]
	}
	if len(r.sessions) == 1 {
		for _, item := range r.sessions {
			return item
		}
	}
	return nil
}

func (s *session) send(kind, correlationID string, body any) error {
	return s.sendWithID(kind, "", correlationID, body)
}

func (s *session) sendWithID(kind, messageID, correlationID string, body any) error {
	rawBody, err := json.Marshal(body)
	if err != nil {
		return err
	}
	s.sendMu.Lock()
	defer s.sendMu.Unlock()
	s.outSeq++
	if messageID == "" {
		messageID = fmt.Sprintf("gw-%d", s.outSeq)
	}
	envelope := Envelope{ProtocolVersion: 1, SchemaVersion: 1, MessageID: messageID, CorrelationID: correlationID, NodeID: s.nodeID, Generation: s.generation, Sequence: s.outSeq, Kind: kind, Body: rawBody}
	raw, err := json.Marshal(envelope)
	if err != nil {
		return err
	}
	_ = s.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	err = s.conn.WriteMessage(websocket.BinaryMessage, raw)
	_ = s.conn.SetWriteDeadline(time.Time{})
	return err
}

func (s *session) deliver(envelope Envelope) {
	s.stateMu.Lock()
	result := s.pending[envelope.CorrelationID]
	s.stateMu.Unlock()
	if result == nil {
		return
	}
	select {
	case result <- envelope:
	default:
	}
}

func (s *session) close() {
	s.closeOnce.Do(func() {
		close(s.closed)
		_ = s.conn.Close()
		s.stateMu.Lock()
		clear(s.pending)
		s.stateMu.Unlock()
	})
}

func (r *Relay) verifyInternal(req *http.Request, body []byte) bool {
	timestamp := strings.TrimSpace(req.Header.Get("X-LinuxVM-Relay-Timestamp"))
	seconds, err := strconv.ParseInt(timestamp, 10, 64)
	if err != nil || durationAbs(r.now().Sub(time.Unix(seconds, 0))) > 2*time.Minute {
		return false
	}
	nonce := strings.TrimSpace(req.Header.Get("X-LinuxVM-Relay-Nonce"))
	signature := strings.TrimSpace(req.Header.Get("X-LinuxVM-Relay-Signature"))
	if nonce == "" || signature == "" {
		return false
	}
	digest := sha256.Sum256(body)
	canonical := strings.Join([]string{req.Method, req.URL.Path, timestamp, nonce, hex.EncodeToString(digest[:])}, "\n")
	mac := hmac.New(sha256.New, r.cfg.InternalHMAC)
	_, _ = mac.Write([]byte(canonical))
	provided, err := hex.DecodeString(signature)
	if err != nil || !hmac.Equal(mac.Sum(nil), provided) {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	for value, expiry := range r.nonces {
		if !expiry.After(now) {
			delete(r.nonces, value)
		}
	}
	if _, exists := r.nonces[nonce]; exists {
		return false
	}
	r.nonces[nonce] = now.Add(2 * time.Minute)
	return true
}

func (r *Relay) validNodeToken(nodeID, token string) bool {
	want, ok := r.cfg.NodeTokens[strings.TrimSpace(nodeID)]
	return ok && hmac.Equal([]byte(want), []byte(token))
}

func decodeEnvelope(raw []byte, max int) (Envelope, error) {
	if len(raw) == 0 || len(raw) > max {
		return Envelope{}, ErrInvalidFrame
	}
	var envelope Envelope
	if !strictJSON(raw, &envelope) || envelope.ProtocolVersion != 1 || envelope.SchemaVersion != 1 ||
		!safeIdentifier(envelope.MessageID, 128) || !safeIdentifier(envelope.NodeID, 128) || envelope.Generation < 1 ||
		envelope.Sequence < 1 || !safeIdentifier(envelope.Kind, 64) || (len(envelope.Body) > 0 && !json.Valid(envelope.Body)) {
		return Envelope{}, ErrInvalidFrame
	}
	return envelope, nil
}

func readEnvelope(conn *websocket.Conn, max int) (Envelope, error) {
	kind, raw, err := conn.ReadMessage()
	if err != nil || kind != websocket.BinaryMessage {
		return Envelope{}, ErrInvalidFrame
	}
	return decodeEnvelope(raw, max)
}

func strictJSON(raw []byte, target any) bool {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(target) != nil {
		return false
	}
	var extra any
	return decoder.Decode(&extra) == io.EOF
}

func validHTTPRequest(input httpRequest, max int) bool {
	method := strings.ToUpper(strings.TrimSpace(input.Method))
	if method != input.Method || (method != http.MethodGet && method != http.MethodPost && method != http.MethodPut && method != http.MethodDelete) ||
		!strings.HasPrefix(input.Path, DefaultInternalPrefix) || strings.ContainsAny(input.Path, "?#\r\n") || len(input.Body) > max {
		return false
	}
	for name, values := range input.Headers {
		if name == "Host" || strings.HasPrefix(strings.ToLower(name), "x-forwarded-") || name == "Forwarded" || name == "X-Real-IP" || len(values) > 16 {
			return false
		}
		for _, value := range values {
			if strings.ContainsAny(value, "\r\n") {
				return false
			}
		}
	}
	return true
}

func validHTTPResponse(output httpResponse, max int) bool {
	if output.Status < 100 || output.Status > 599 || len(output.Body) > max {
		return false
	}
	for name, values := range output.Headers {
		if strings.TrimSpace(name) == "" || hopByHopHeader(name) || len(values) > 16 {
			return false
		}
		for _, value := range values {
			if strings.ContainsAny(value, "\r\n") {
				return false
			}
		}
	}
	return true
}

func cloneHeaders(source http.Header) map[string][]string {
	result := make(map[string][]string, len(source))
	for name, values := range source {
		canonical := http.CanonicalHeaderKey(name)
		lower := strings.ToLower(canonical)
		if canonical == "Host" || hopByHopHeader(canonical) ||
			strings.HasPrefix(lower, "x-linuxvm-relay-") || strings.HasPrefix(lower, "x-forwarded-") ||
			canonical == "Forwarded" || canonical == "X-Real-IP" {
			continue
		}
		result[canonical] = append([]string(nil), values...)
	}
	return result
}

func hopByHopHeader(name string) bool {
	switch http.CanonicalHeaderKey(name) {
	case "Connection", "Content-Length", "Keep-Alive", "Proxy-Authenticate", "Proxy-Authorization", "Te", "Trailer", "Transfer-Encoding", "Upgrade":
		return true
	default:
		return false
	}
}

func leaseIDFromPath(path string) string {
	const prefix = "/internal/v1/leases/"
	if !strings.HasPrefix(path, prefix) {
		return ""
	}
	value := strings.TrimPrefix(path, prefix)
	if index := strings.IndexByte(value, '/'); index >= 0 {
		value = value[:index]
	}
	if index := strings.IndexByte(value, ':'); index >= 0 {
		value = value[:index]
	}
	return value
}

func (r *Relay) nextMessageID() string {
	return fmt.Sprintf("answer-%d", r.message.Add(1))
}

func safeIdentifier(value string, max int) bool {
	if strings.TrimSpace(value) == "" || len(value) > max || strings.TrimSpace(value) != value {
		return false
	}
	for _, char := range value {
		if char < 0x21 || char == 0x7f {
			return false
		}
	}
	return true
}

func durationAbs(value time.Duration) time.Duration {
	if value < 0 {
		return -value
	}
	return value
}

func notFound(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNotFound)
}
