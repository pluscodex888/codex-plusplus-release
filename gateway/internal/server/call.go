package server

import (
	"io"
	"net/http"
	"time"

	"answergata/internal/bridgecrypto"
	"answergata/internal/store"
	bridgev2 "answergata/proto/bridge/v2"
	"google.golang.org/protobuf/proto"
)

func (s *Server) call(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 256<<10)
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, "", http.StatusBadRequest)
		return
	}
	frame := &bridgev2.EncryptedFrame{}
	if proto.Unmarshal(raw, frame) != nil {
		http.Error(w, "", http.StatusBadRequest)
		return
	}
	session, err := s.store.GetSession(r.Context(), frame.GetSessionId())
	if err != nil {
		http.Error(w, "", http.StatusUnauthorized)
		return
	}
	if _, err = s.openFrame(session, frame, "http-c2s", true); err != nil {
		http.Error(w, "", http.StatusUnauthorized)
		return
	}
	if frame.GetMethod() != bridgev2.Method_WS_TICKET {
		http.Error(w, "", http.StatusNotFound)
		return
	}
	token, err := bridgecrypto.RandomToken(32)
	if err != nil {
		http.Error(w, "", http.StatusInternalServerError)
		return
	}
	expires := time.Now().Add(s.cfg.TicketTTL)
	if err = s.store.PutTicket(r.Context(), token, store.Ticket{SessionID: session.ID, DeviceID: session.DeviceID, Scope: "desktop", ExpiresAt: expires}); err != nil {
		http.Error(w, "", http.StatusInternalServerError)
		return
	}
	websocketPath := s.websocketTicketPath()
	response, err := sealFrame(session, "", frame.GetRequestId(), bridgev2.Method_WS_TICKET, 1, frame.GetSequence(), &bridgev2.WSTicket{Ticket: token, ExpiresAtMs: expires.UnixMilli(), WebsocketPath: websocketPath}, "http-s2c", true)
	if err != nil {
		http.Error(w, "", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/x-protobuf")
	encoded, _ := proto.Marshal(response)
	_, _ = w.Write(encoded)
}

// Keep the WebSocket endpoint relative to the authenticated bootstrap origin.
// Clients can select any approved bridge origin (for example a primary and a
// fallback CDN entry); returning an absolute public URL here would silently
// move the persistent connection to a different origin after bootstrap.
func (s *Server) websocketTicketPath() string {
	return "/bridge/v2/ws"
}
