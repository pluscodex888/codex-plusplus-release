package terminaledge

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"answergata/internal/bridgecrypto"
	"answergata/internal/config"
	"answergata/internal/terminalgateway"
	terminalcontrolv1 "answergata/proto/terminal/control/v1"
	"github.com/gorilla/websocket"
)

type Handler struct {
	cfg      config.Config
	gateway  terminalgateway.Gateway
	upgrader websocket.Upgrader
}

func New(cfg config.Config, gateway terminalgateway.Gateway) *Handler {
	allowed := make(map[string]struct{}, len(cfg.TerminalControlAllowedOrigins))
	for _, origin := range cfg.TerminalControlAllowedOrigins {
		allowed[strings.ToLower(origin)] = struct{}{}
	}
	return &Handler{
		cfg:     cfg,
		gateway: gateway,
		upgrader: websocket.Upgrader{
			HandshakeTimeout: 10 * time.Second,
			CheckOrigin: func(request *http.Request) bool {
				origin := strings.ToLower(strings.TrimSpace(request.Header.Get("Origin")))
				if origin == "" {
					return true
				}
				_, ok := allowed[origin]
				if !ok {
					slog.Warn("terminal-control websocket origin rejected", "origin", origin)
				}
				return ok
			},
		},
	}
}

func (h *Handler) CreateTicket(w http.ResponseWriter, r *http.Request) {
	if h == nil || h.gateway == nil || !h.cfg.TerminalControlPublicEdge ||
		!strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "application/json") {
		emptyNotFound(w)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	var request struct {
		ControlTicket string `json:"control_ticket"`
	}
	if decoder.Decode(&request) != nil || decoder.Decode(&struct{}{}) != io.EOF ||
		len(request.ControlTicket) < 32 || len(request.ControlTicket) > 512 {
		emptyNotFound(w)
		return
	}
	ctx, cancel := contextWithTimeout(r, 5*time.Second)
	defer cancel()
	result, err := h.gateway.CreateMobileEdgeTicket(ctx, request.ControlTicket)
	if err != nil || result.GetEdgeTicket() == "" {
		emptyNotFound(w)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]string{
		"edge_ticket":   result.GetEdgeTicket(),
		"expires_at_ms": formatInt64(result.GetExpiresAtMs()),
	})
}

func (h *Handler) WebSocket(w http.ResponseWriter, r *http.Request) {
	if h == nil || h.gateway == nil || !h.cfg.TerminalControlPublicEdge ||
		len(r.URL.Query()) != 1 || r.URL.Query().Get("t") == "" {
		emptyNotFound(w)
		return
	}
	edgeTicket := r.URL.Query().Get("t")
	ctx, cancel := contextWithTimeout(r, 5*time.Second)
	principal, err := h.gateway.ConsumeMobileEdgeTicket(ctx, edgeTicket)
	cancel()
	if err != nil || principal.GetDeviceId() == "" {
		emptyNotFound(w)
		return
	}
	conn, err := h.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	conn.SetReadLimit(int64(h.cfg.TerminalControlMaxFrameBytes))
	peerID, err := bridgecrypto.RandomToken(18)
	if err != nil {
		return
	}
	var writeMu sync.Mutex
	err = h.gateway.OpenPeer(r.Context(), peerID, terminalcontrolv1.PeerKind_PEER_KIND_MOBILE_WS, edgeTicket, func(payload []byte) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		_ = conn.SetWriteDeadline(time.Now().Add(15 * time.Second))
		return conn.WriteMessage(websocket.BinaryMessage, payload)
	})
	if err != nil {
		return
	}
	defer h.gateway.ClosePeer(peerID, 1000)
	for {
		messageType, payload, readErr := conn.ReadMessage()
		if readErr != nil {
			return
		}
		if messageType != websocket.BinaryMessage || len(payload) == 0 ||
			len(payload) > h.cfg.TerminalControlMaxFrameBytes ||
			h.gateway.Send(peerID, payload) != nil {
			return
		}
	}
}

func emptyNotFound(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNotFound)
}
