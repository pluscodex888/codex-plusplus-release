package nodegateway

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"answergata/internal/config"
	"answergata/internal/nodecontrolclient"
	"answergata/internal/store"
	"github.com/gorilla/websocket"
)

type Handler struct {
	cfg      config.Config
	store    store.Store
	answer   *nodecontrolclient.Client
	codec    *codec
	log      *slog.Logger
	upgrader websocket.Upgrader
}

const nodeConnectionLeaseTTL = 90 * time.Second

func New(cfg config.Config, state store.Store, answer *nodecontrolclient.Client, logger *slog.Logger) *Handler {
	return &Handler{cfg: cfg, store: state, answer: answer, codec: newCodec(cfg.NodeGatewayFrameSecret), log: logger, upgrader: websocket.Upgrader{HandshakeTimeout: 10 * time.Second, CheckOrigin: func(r *http.Request) bool { return r.Header.Get("Origin") == "" }}}
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.URL.Path != h.cfg.NodeGatewayPath {
		http.NotFound(w, r)
		return
	}
	switch {
	case r.Method == http.MethodPost:
		h.ticket(w, r)
	case r.Method == http.MethodGet && websocket.IsWebSocketUpgrade(r):
		h.websocket(w, r)
	case r.Method == http.MethodGet:
		http.NotFound(w, r)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

type ticketPayload struct {
	Token    string `json:"token"`
	NodeID   int64  `json:"node_id"`
	NodeType string `json:"node_type"`
}

func (h *Handler) ticket(w http.ResponseWriter, r *http.Request) {
	if contentType := strings.ToLower(strings.TrimSpace(strings.SplitN(r.Header.Get("Content-Type"), ";", 2)[0])); contentType != "application/octet-stream" {
		http.NotFound(w, r)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, int64(h.cfg.NodeGatewayMaxFrameBytes)+1))
	if err != nil || len(body) == 0 || len(body) > h.cfg.NodeGatewayMaxFrameBytes {
		http.NotFound(w, r)
		return
	}
	frame, err := h.codec.decode(body)
	if err != nil || frame.Method != "gateway.nodeTicket" || frame.Encrypt != encryptNone || !h.verifyShortSignature(r.Context(), frame) {
		http.NotFound(w, r)
		return
	}
	var payload ticketPayload
	if !strictJSON(frame.Payload, &payload) || payload.NodeID <= 0 || payload.NodeType == "" || payload.Token == "" || payload.Token != frame.Token {
		http.NotFound(w, r)
		return
	}
	identity, err := h.answer.VerifyTicket(r.Context(), payload.NodeID, strings.ToLower(payload.NodeType), payload.Token)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	ticketToken, err := randomToken(32)
	if err != nil {
		http.Error(w, "", http.StatusInternalServerError)
		return
	}
	expires := time.Now().Add(h.cfg.NodeGatewayTicketTTL)
	sessionExpires := time.Now().Add(h.cfg.NodeGatewaySessionTTL)
	ticket := store.Ticket{SessionID: identity.SessionToken, Scope: "answer-node", NodeID: identity.NodeID, NodeType: identity.NodeType, TokenHash: identity.TokenHash, TokenVersion: identity.TokenVersion, SessionExpiresAt: sessionExpires, ExpiresAt: expires}
	if err = h.store.PutTicket(r.Context(), ticketToken, ticket); err != nil {
		http.Error(w, "", http.StatusServiceUnavailable)
		return
	}
	payloadBytes, _ := json.Marshal(map[string]any{"data": map[string]string{"ticket": ticketToken}})
	encoded, err := h.codec.encode(&responseFrame{ID: frame.ID, Code: 0, Message: "ok", Payload: payloadBytes, Padding: randomPadding(32)})
	if err != nil {
		http.Error(w, "", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(encoded)
}

func (h *Handler) verifyShortSignature(ctx context.Context, req *requestFrame) bool {
	parts := strings.Split(req.Signature, ":")
	if len(parts) != 4 || parts[0] != "v1" {
		return false
	}
	timestamp, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil {
		return false
	}
	requestTime := time.Unix(timestamp, 0)
	now := time.Now()
	if requestTime.Before(now.Add(-2*time.Minute)) || requestTime.After(now.Add(2*time.Minute)) {
		return false
	}
	nonce, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || len(nonce) != 16 {
		return false
	}
	provided, err := hex.DecodeString(parts[3])
	if err != nil || len(provided) != sha256.Size {
		return false
	}
	payloadHash := sha256.Sum256(req.Payload)
	base := fmt.Sprintf("%d\n%s\n%s\n%d\n%x\n%s\n%s", req.ID, req.Method, req.Token, int32(req.Encrypt), payloadHash, parts[1], parts[2])
	mac := hmac.New(sha256.New, h.codec.aesKey)
	_, _ = mac.Write([]byte(base))
	if !hmac.Equal(mac.Sum(nil), provided) {
		return false
	}
	digest := sha256.Sum256([]byte(parts[2]))
	used, err := h.store.UseNonce(ctx, "node-ticket:"+hex.EncodeToString(digest[:]), 4*time.Minute)
	return err == nil && used
}

func (h *Handler) websocket(w http.ResponseWriter, r *http.Request) {
	token := strings.TrimSpace(r.URL.Query().Get("t"))
	if token == "" {
		http.NotFound(w, r)
		return
	}
	ticket, err := h.store.ConsumeTicket(r.Context(), token)
	if err != nil || ticket.Scope != "answer-node" || ticket.NodeID <= 0 || ticket.SessionID == "" {
		http.NotFound(w, r)
		return
	}
	leaseID, err := randomToken(18)
	if err != nil {
		http.Error(w, "", http.StatusInternalServerError)
		return
	}
	leaseKey := "node:" + strconv.FormatInt(ticket.NodeID, 10)
	allowed, err := h.store.AcquireLease(r.Context(), leaseKey, leaseID, h.cfg.NodeGatewayMaxConnections, nodeConnectionLeaseTTL)
	if err != nil || !allowed {
		w.WriteHeader(http.StatusTooManyRequests)
		return
	}
	conn, err := h.upgrader.Upgrade(w, r, nil)
	if err != nil {
		_ = h.store.ReleaseLease(context.Background(), leaseKey, leaseID)
		return
	}
	defer conn.Close()
	defer h.store.ReleaseLease(context.Background(), leaseKey, leaseID)
	conn.SetReadLimit(int64(h.cfg.NodeGatewayMaxFrameBytes))
	done := make(chan struct{})
	defer close(done)
	go h.refreshLease(done, leaseKey, leaseID)
	for {
		messageType, data, err := conn.ReadMessage()
		if err != nil {
			return
		}
		if messageType != websocket.BinaryMessage {
			return
		}
		frame, err := h.codec.decode(data)
		if err != nil {
			_ = h.writeResponse(conn, &responseFrame{ID: 1, Code: 400, Message: "invalid frame", Padding: randomPadding(32)})
			return
		}
		if time.Now().After(ticket.SessionExpiresAt) || subtle.ConstantTimeCompare([]byte(hashToken(frame.Token)), []byte(ticket.TokenHash)) != 1 {
			_ = h.writeResponse(conn, &responseFrame{ID: frame.ID, Code: 401, Message: "unauthorized", Padding: randomPadding(32)})
			return
		}
		limit, path, ok := methodSpec(frame.Method)
		if !ok || len(frame.Payload) > limit {
			_ = h.writeResponse(conn, &responseFrame{ID: frame.ID, Code: 404, Message: "unknown method", Padding: randomPadding(32)})
			continue
		}
		request := nodecontrolclient.RPCRequest{SessionToken: ticket.SessionID, NodeID: ticket.NodeID, NodeType: ticket.NodeType, TokenVersion: ticket.TokenVersion, ETag: frame.ETag, Payload: json.RawMessage(frame.Payload)}
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		result, callErr := h.answer.RPC(ctx, path, request)
		cancel()
		if callErr != nil {
			code := int32(502)
			message := "upstream unavailable"
			if errors.Is(callErr, nodecontrolclient.ErrUnauthorized) {
				code = 401
				message = "unauthorized"
			}
			_ = h.writeResponse(conn, &responseFrame{ID: frame.ID, Code: code, Message: message, Padding: randomPadding(32)})
			if code == 401 {
				return
			}
			continue
		}
		if invalidUpstreamResponse(frame.Method, result) {
			_ = h.writeResponse(conn, &responseFrame{ID: frame.ID, Code: 502, Message: "invalid upstream response", Padding: randomPadding(32)})
			continue
		}
		message := result.Message
		if result.ETag != "" && !strings.Contains(message, "etag=") {
			message = "etag=" + result.ETag
		}
		if err = h.writeResponse(conn, &responseFrame{ID: frame.ID, Code: int32(result.Code), Message: message, Payload: result.Payload, Padding: randomPadding(32)}); err != nil {
			return
		}
		_ = h.store.RefreshLease(r.Context(), leaseKey, leaseID, nodeConnectionLeaseTTL)
	}
}

func (h *Handler) writeResponse(conn *websocket.Conn, response *responseFrame) error {
	encoded, err := h.codec.encode(response)
	if err != nil {
		return err
	}
	return conn.WriteMessage(websocket.BinaryMessage, encoded)
}
func (h *Handler) refreshLease(done <-chan struct{}, key, id string) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-done:
			return
		case <-ticker.C:
			_ = h.store.RefreshLease(context.Background(), key, id, nodeConnectionLeaseTTL)
		}
	}
}

func methodSpec(method string) (int, string, bool) {
	switch method {
	case "server.config":
		return 2 << 10, "/answer/internal/node-control/v1/config", true
	case "server.user":
		return 2 << 10, "/answer/internal/node-control/v1/users", true
	case "server.alivelist":
		return 2 << 10, "/answer/internal/node-control/v1/alive-list", true
	case "server.push":
		return 2 << 20, "/answer/internal/node-control/v1/traffic", true
	case "server.alive":
		return 2 << 20, "/answer/internal/node-control/v1/alive", true
	case "server.nodeinfo":
		return 64 << 10, "/answer/internal/node-control/v1/runtime", true
	case "server.realtime":
		return 256 << 10, "/answer/internal/node-control/v1/realtime", true
	default:
		return 0, "", false
	}
}
func responseLimit(method string) int {
	switch method {
	case "server.config":
		return 256 << 10
	case "server.user":
		return 2 << 20
	case "server.alivelist":
		return 256 << 10
	default:
		return 64 << 10
	}
}

func invalidUpstreamResponse(method string, result nodecontrolclient.RPCResult) bool {
	if len(result.Payload) > responseLimit(method) {
		return true
	}
	// Answer returns code 304 with no payload when the node ETag is current.
	// Only successful config bodies should be decoded and inspected.
	return method == "server.config" && result.Code == 0 && hasForbiddenConfig(result.Payload)
}
func strictJSON(raw []byte, target any) bool {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(target) != nil {
		return false
	}
	return decoder.Decode(&struct{}{}) == io.EOF
}
func hashToken(value string) string {
	digest := sha256.Sum256([]byte(strings.TrimSpace(value)))
	return hex.EncodeToString(digest[:])
}
func randomToken(size int) (string, error) {
	raw := make([]byte, size)
	if _, err := io.ReadFull(rand.Reader, raw); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}
func hasForbiddenConfig(raw []byte) bool {
	var value any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if decoder.Decode(&value) != nil {
		return true
	}
	return forbiddenValue(value)
}
func forbiddenValue(value any) bool {
	switch typed := value.(type) {
	case map[string]any:
		for key, child := range typed {
			normalized := strings.ToLower(strings.ReplaceAll(key, "-", "_"))
			if normalized == "policy_public_key" || normalized == "policy_state_file" {
				return true
			}
			if forbiddenValue(child) {
				return true
			}
		}
	case []any:
		for _, child := range typed {
			if forbiddenValue(child) {
				return true
			}
		}
	}
	return false
}
