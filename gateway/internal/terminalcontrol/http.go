package terminalcontrol

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const presenceHTTPPath = "/internal/terminal-control/v1/presence"
const revokeHTTPPath = "/internal/terminal-control/v1/revoke"
const presenceSchemaHeader = "X-Terminal-Control-Presence-Schema"

type legacyPresenceState struct {
	Online            bool   `json:"online"`
	ConnectionEpoch   string `json:"connection_epoch"`
	LastSeenAtMS      string `json:"last_seen_at_ms"`
	ControlChannelUp  bool   `json:"control_channel_online"`
	AuthorizationEnds string `json:"authorization_expires_at_ms"`
}

type HTTPHandler struct {
	server *Server
	cfg    Config
	mu     sync.Mutex
	nonces map[string]time.Time
}

func NewHTTPHandler(server *Server, cfg Config) http.Handler {
	handler := &HTTPHandler{server: server, cfg: cfg, nonces: map[string]time.Time{}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", handler.health)
	mux.HandleFunc("GET /readyz", handler.health)
	mux.HandleFunc("POST "+presenceHTTPPath, handler.presence)
	mux.HandleFunc("POST "+revokeHTTPPath, handler.revoke)
	return mux
}

func (h *HTTPHandler) revoke(w http.ResponseWriter, request *http.Request) {
	body, ok := h.authorize(w, request)
	if !ok {
		emptyHTTPNotFound(w)
		return
	}
	var input struct {
		EventID           string `json:"event_id"`
		OwnerUserID       string `json:"owner_user_id"`
		DeviceID          string `json:"device_id"`
		OwnershipRevision string `json:"ownership_revision"`
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	decodeErr := decoder.Decode(&input)
	trailingErr := decoder.Decode(&struct{}{})
	_, revisionValid := parsePositiveRevision(input.OwnershipRevision)
	if decodeErr != nil || trailingErr != io.EOF ||
		!safeControlIdentifier(input.EventID, 128) ||
		!safeControlIdentifier(input.OwnerUserID, 128) ||
		!safeControlIdentifier(input.DeviceID, 128) ||
		!revisionValid {
		emptyHTTPNotFound(w)
		return
	}
	h.server.RevokeDevice(input.OwnerUserID, input.DeviceID, input.OwnershipRevision)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"accepted":           true,
		"device_id":          input.DeviceID,
		"ownership_revision": input.OwnershipRevision,
	})
}

func (h *HTTPHandler) health(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("ok"))
}

func (h *HTTPHandler) presence(w http.ResponseWriter, request *http.Request) {
	body, ok := h.authorize(w, request)
	if !ok {
		emptyHTTPNotFound(w)
		return
	}
	var input struct {
		OwnerUserID string   `json:"owner_user_id"`
		DeviceIDs   []string `json:"device_ids"`
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&input) != nil || decoder.Decode(&struct{}{}) != io.EOF ||
		input.OwnerUserID == "" || len(input.DeviceIDs) == 0 || len(input.DeviceIDs) > 100 {
		emptyHTTPNotFound(w)
		return
	}
	result := h.server.Presence(input.DeviceIDs)
	responseDevices := any(result)
	switch requestedSchema := request.Header.Get(presenceSchemaHeader); requestedSchema {
	case "":
		legacy := make(map[string]*legacyPresenceState, len(result))
		for deviceID, state := range result {
			legacy[deviceID] = &legacyPresenceState{
				Online:            state.Online,
				ConnectionEpoch:   state.ConnectionEpoch,
				LastSeenAtMS:      state.LastSeenAtMS,
				ControlChannelUp:  state.ControlChannelUp,
				AuthorizationEnds: state.AuthorizationEnds,
			}
		}
		responseDevices = legacy
		w.Header().Set(presenceSchemaHeader, "1")
	case "2":
		w.Header().Set(presenceSchemaHeader, "2")
	default:
		emptyHTTPNotFound(w)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]any{"devices": responseDevices})
}

func (h *HTTPHandler) authorize(w http.ResponseWriter, request *http.Request) ([]byte, bool) {
	if request.Header.Get("X-Terminal-Control-Caller") != "answer" ||
		(h.cfg.InboundHMACKeyID != "" && request.Header.Get("X-Terminal-Control-Key-Id") != h.cfg.InboundHMACKeyID) {
		return nil, false
	}
	timestamp := request.Header.Get("X-Terminal-Control-Timestamp")
	seconds, err := strconv.ParseInt(timestamp, 10, 64)
	if err != nil || durationAbs(time.Since(time.Unix(seconds, 0))) > time.Minute {
		return nil, false
	}
	nonce := request.Header.Get("X-Terminal-Control-Nonce")
	signature := request.Header.Get("X-Terminal-Control-Signature")
	if len(nonce) < 16 || signature == "" {
		return nil, false
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, request.Body, 16*1024))
	if err != nil {
		return nil, false
	}
	sum := sha256.Sum256(body)
	canonical := strings.Join([]string{
		request.Method, request.URL.Path, timestamp, nonce, hex.EncodeToString(sum[:]),
	}, "\n")
	mac := hmac.New(sha256.New, h.cfg.InboundHMACKey)
	_, _ = mac.Write([]byte(canonical))
	provided, err := base64.RawURLEncoding.DecodeString(signature)
	if err != nil || !hmac.Equal(mac.Sum(nil), provided) || !h.useNonce(nonce, time.Now()) {
		return nil, false
	}
	return body, true
}

func (h *HTTPHandler) useNonce(nonce string, now time.Time) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	for value, expiresAt := range h.nonces {
		if !expiresAt.After(now) {
			delete(h.nonces, value)
		}
	}
	if _, exists := h.nonces[nonce]; exists {
		return false
	}
	h.nonces[nonce] = now.Add(2 * time.Minute)
	return true
}

func emptyHTTPNotFound(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNotFound)
}

func durationAbs(value time.Duration) time.Duration {
	if value < 0 {
		return -value
	}
	return value
}

func safeControlIdentifier(value string, maxBytes int) bool {
	if value == "" || len(value) > maxBytes || strings.TrimSpace(value) != value {
		return false
	}
	for _, char := range value {
		if char < 0x21 || char == 0x7f {
			return false
		}
	}
	return true
}
