package server

import (
	"context"
	"crypto/ecdh"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"answergata/internal/answerclient"
	"answergata/internal/config"
	"answergata/internal/linuxvmrelay"
	"answergata/internal/nodecontrolclient"
	"answergata/internal/nodegateway"
	"answergata/internal/relayclient"
	"answergata/internal/store"
	"answergata/internal/terminaledge"
	"answergata/internal/terminalgateway"
	"github.com/gorilla/websocket"
)

type Server struct {
	cfg             config.Config
	store           store.Store
	answer          *answerclient.Client
	relay           *relayclient.Client
	key             *ecdh.PrivateKey
	log             *slog.Logger
	upgrader        websocket.Upgrader
	terminalGateway terminalgateway.Gateway
	linuxVMRelay    *linuxvmrelay.Relay
}

func New(cfg config.Config, state store.Store, answer *answerclient.Client, relay *relayclient.Client, key *ecdh.PrivateKey, logger *slog.Logger) *Server {
	return NewWithTerminalGateway(cfg, state, answer, relay, key, logger, nil)
}

func NewWithTerminalGateway(cfg config.Config, state store.Store, answer *answerclient.Client, relay *relayclient.Client, key *ecdh.PrivateKey, logger *slog.Logger, gateway terminalgateway.Gateway) *Server {
	return &Server{cfg: cfg, store: state, answer: answer, relay: relay, key: key, log: logger, terminalGateway: gateway, upgrader: websocket.Upgrader{
		HandshakeTimeout: 10 * time.Second,
		CheckOrigin:      func(r *http.Request) bool { return r.Header.Get("Origin") == "" },
	}}
}

func (s *Server) WithLinuxVMRelay(relay *linuxvmrelay.Relay) *Server {
	s.linuxVMRelay = relay
	return s
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.health)
	mux.HandleFunc("GET /readyz", s.ready)
	mux.HandleFunc("POST /bridge/v2/session/bootstrap", s.bootstrap)
	mux.HandleFunc("POST /bridge/v2/call", s.call)
	mux.HandleFunc("GET /bridge/v2/ws", s.websocket)
	if s.cfg.TerminalControlPublicEdge && s.terminalGateway != nil {
		edge := terminaledge.New(s.cfg, s.terminalGateway)
		mux.HandleFunc("POST /terminal-control/v1/mobile/ws-ticket", edge.CreateTicket)
		mux.HandleFunc("GET /terminal-control/v1/mobile/ws", edge.WebSocket)
	}
	if s.cfg.LinuxVMRelayEnabled && s.linuxVMRelay != nil {
		mux.HandleFunc("GET "+s.cfg.LinuxVMRelayPath, s.linuxVMRelay.WebSocket)
		mux.Handle(linuxvmrelay.DefaultInternalPrefix, http.HandlerFunc(s.linuxVMRelay.Dispatch))
	}
	if s.cfg.NodeGatewayEnabled {
		nodeHandler := nodegateway.New(s.cfg, s.store, nodecontrolclient.New(s.cfg.NodeControlInternalBaseURL, s.cfg.NodeControlSecret), s.log)
		mux.Handle(s.cfg.NodeGatewayPath, nodeHandler)
	}
	return s.accessLog(securityHeaders(mux))
}

type bootstrapRequest struct {
	AccessToken     string                           `json:"access_token"`
	DeviceID        string                           `json:"device_id"`
	ClientVersion   string                           `json:"client_version"`
	Platform        string                           `json:"platform"`
	ClientPublicKey string                           `json:"client_public_key"`
	TerminalControl *bootstrapTerminalControlRequest `json:"terminal_control,omitempty"`
}

type bootstrapTerminalControlRequest struct {
	WireVersion     uint32 `json:"wire_version"`
	AgentInstanceID string `json:"agent_instance_id"`
}

type bootstrapResponse struct {
	ProtocolVersion uint32                            `json:"protocol_version"`
	SessionID       string                            `json:"session_id"`
	ServerPublicKey string                            `json:"server_public_key"`
	ServerNonce     string                            `json:"server_nonce"`
	ExpiresAtMS     int64                             `json:"expires_at_ms"`
	TerminalControl *bootstrapTerminalControlResponse `json:"terminal_control,omitempty"`
}

type bootstrapTerminalControlResponse struct {
	Authorized               bool    `json:"authorized"`
	AcceptedWireVersion      uint32  `json:"accepted_wire_version"`
	ReasonCode               *string `json:"reason_code"`
	AuthorizationExpiresAtMS *string `json:"authorization_expires_at_ms"`
}

func (s *Server) health(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "protocol": 2})
}

func (s *Server) ready(w http.ResponseWriter, r *http.Request) {
	if !s.cfg.ServerPrivateKeyConfigured && s.cfg.RedisAddress != "" {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := s.store.Ping(ctx); err != nil {
		s.log.Warn("readiness failed", "error", err)
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "protocol": 2})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func decodePublicKey(value string) ([]byte, error) { return base64.RawURLEncoding.DecodeString(value) }

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

func hashLabel(value string) string {
	digest := sha256.Sum256([]byte(strings.TrimSpace(value)))
	return hex.EncodeToString(digest[:12])
}
