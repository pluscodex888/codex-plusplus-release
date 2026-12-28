package server

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"answergata/internal/answerclient"
	"answergata/internal/bridgecrypto"
	"answergata/internal/store"
)

func (s *Server) bootstrap(w http.ResponseWriter, r *http.Request) {
	clientIP := s.clientIP(r)
	allowed, err := s.store.Allow(r.Context(), "bootstrap:"+hashLabel(clientIP), s.cfg.BootstrapRateLimit, s.cfg.BootstrapRateWindow)
	if err != nil {
		s.log.Warn("bootstrap limiter failed", "error", err)
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "temporarily_unavailable"})
		return
	}
	if !allowed {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "rate_limited"})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	var input bootstrapRequest
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if decoder.Decode(&input) != nil || decoder.Decode(&struct{}{}) != io.EOF || !validBootstrap(input) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request"})
		return
	}
	allowed, err = s.store.Allow(r.Context(), "bootstrap-device:"+hashLabel(input.DeviceID), s.cfg.BootstrapRateLimit, s.cfg.BootstrapRateWindow)
	if err != nil || !allowed {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "rate_limited"})
		return
	}
	peerPublic, err := decodePublicKey(input.ClientPublicKey)
	if err != nil || len(peerPublic) != 32 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_public_key"})
		return
	}
	identity, err := s.answer.Exchange(r.Context(), input.AccessToken, input.DeviceID, input.ClientVersion, input.Platform)
	if err != nil {
		s.log.Warn("bootstrap rejected", "error", err)
		status, payload := bootstrapExchangeFailure(err)
		writeJSON(w, status, payload)
		return
	}
	allowed, err = s.store.Allow(r.Context(), "bootstrap-user:"+hashLabel(identity.UserID), s.cfg.BootstrapRateLimit, s.cfg.BootstrapRateWindow)
	if err != nil || !allowed {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "rate_limited"})
		return
	}
	relayBaseURL, err := s.relayBaseURL(identity.RelayAPIBaseURL)
	if err != nil || strings.TrimSpace(identity.RelayAPIKey) == "" {
		s.log.Error("bootstrap relay identity invalid", "user_id", hashLabel(identity.UserID), "error", err)
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "temporarily_unavailable"})
		return
	}
	sessionID, err := bridgecrypto.RandomToken(24)
	if err != nil {
		http.Error(w, "", http.StatusInternalServerError)
		return
	}
	serverNonce, err := bridgecrypto.RandomBytes(32)
	if err != nil {
		http.Error(w, "", http.StatusInternalServerError)
		return
	}
	keys, err := bridgecrypto.DeriveKeys(s.key, peerPublic, bridgecrypto.Salt(sessionID, input.DeviceID, serverNonce))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "key_exchange_failed"})
		return
	}
	expires := time.Now().Add(s.cfg.SessionTTL)
	if err := s.store.PutSession(r.Context(), store.Session{ID: sessionID, UserID: identity.UserID, UserEmail: identity.Email, DeviceID: input.DeviceID, ClientVersion: input.ClientVersion, Platform: input.Platform, ClientIP: clientIP, RelayAPIBaseURL: relayBaseURL, RelayAPIKey: identity.RelayAPIKey, Keys: keys, ExpiresAt: expires}); err != nil {
		http.Error(w, "", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, bootstrapResponse{
		ProtocolVersion: bridgecrypto.ProtocolVersion,
		SessionID:       sessionID,
		ServerPublicKey: base64.RawURLEncoding.EncodeToString(s.key.PublicKey().Bytes()),
		ServerNonce:     base64.RawURLEncoding.EncodeToString(serverNonce),
		ExpiresAtMS:     expires.UnixMilli(),
		TerminalControl: s.bootstrapTerminalControlResult(input, expires),
	})
}

func bootstrapExchangeFailure(err error) (int, map[string]any) {
	if upstreamStatus, ok := answerclient.ExchangeStatus(err); ok {
		kind := "answer_upstream_error"
		if upstreamStatus == http.StatusUnauthorized || upstreamStatus == http.StatusForbidden {
			kind = "auth_rejected"
		}
		return upstreamStatus, map[string]any{
			"error":           kind,
			"code":            upstreamStatus + 1000,
			"upstream_status": upstreamStatus,
		}
	}
	return http.StatusServiceUnavailable, map[string]any{
		"error": "answer_upstream_unavailable",
		"code":  http.StatusServiceUnavailable + 1000,
	}
}

var bootstrapIDPattern = regexp.MustCompile(`^[A-Za-z0-9._:+-]+$`)
var bootstrapAgentInstanceIDPattern = regexp.MustCompile(
	`^[0-9a-f]{8}-[0-9a-f]{4}-[1-8][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`,
)

func validBootstrap(input bootstrapRequest) bool {
	baseValid := len(strings.TrimSpace(input.AccessToken)) >= 8 && len(input.AccessToken) <= 16<<10 &&
		len(input.DeviceID) >= 8 && len(input.DeviceID) <= 128 && bootstrapIDPattern.MatchString(input.DeviceID) &&
		len(input.ClientVersion) >= 1 && len(input.ClientVersion) <= 64 && bootstrapIDPattern.MatchString(input.ClientVersion) &&
		validBridgePlatform(input.Platform)
	if !baseValid || input.TerminalControl == nil {
		return baseValid
	}
	return input.TerminalControl.WireVersion > 0 &&
		bootstrapAgentInstanceIDPattern.MatchString(input.TerminalControl.AgentInstanceID)
}

func (s *Server) bootstrapTerminalControlResult(
	input bootstrapRequest,
	expires time.Time,
) *bootstrapTerminalControlResponse {
	// This tail negotiates only the opaque method-60 transport. Device
	// ownership and control authorization remain terminal-control business:
	// the desktop ATTACH must still present a one-shot Answer control ticket,
	// which terminal-control consumes and validates before it creates a bind.
	request := input.TerminalControl
	if request == nil {
		return nil
	}
	if request.WireVersion != 1 {
		return rejectedBootstrapTerminalControl("WIRE_VERSION_UNSUPPORTED")
	}
	if !s.cfg.TerminalControlEnabled {
		return rejectedBootstrapTerminalControl("FEATURE_DISABLED")
	}
	if !validBridgePlatform(input.Platform) {
		return rejectedBootstrapTerminalControl("CONTROL_FORBIDDEN")
	}
	if s.terminalGateway == nil {
		return rejectedBootstrapTerminalControl("SERVICE_UNAVAILABLE")
	}
	expiresAt := strconv.FormatInt(expires.UnixMilli(), 10)
	return &bootstrapTerminalControlResponse{
		Authorized:               true,
		AcceptedWireVersion:      1,
		ReasonCode:               nil,
		AuthorizationExpiresAtMS: &expiresAt,
	}
}

// validBridgePlatform is deliberately a small, lowercase allowlist. Linux
// uses the same bridge exchange and opaque method-60 route as desktop clients;
// it does not receive a second protocol or any provider credentials.
func validBridgePlatform(platform string) bool {
	return platform == "windows" || platform == "macos" || platform == "linux"
}

// Keep the old helper name for package-local callers while the contract uses
// the broader bridge platform terminology.
func validDesktopPlatform(platform string) bool { return validBridgePlatform(platform) }

func rejectedBootstrapTerminalControl(reason string) *bootstrapTerminalControlResponse {
	return &bootstrapTerminalControlResponse{
		Authorized:               false,
		AcceptedWireVersion:      0,
		ReasonCode:               &reason,
		AuthorizationExpiresAtMS: nil,
	}
}

func (s *Server) clientIP(r *http.Request) string {
	if s.cfg.TrustProxyHeaders {
		candidates := make([]string, 0, 12)
		for _, name := range []string{"CF-Connecting-IP", "True-Client-IP", "X-Forwarded-For", "X-Real-IP"} {
			for _, value := range strings.Split(r.Header.Get(name), ",") {
				if value = strings.TrimSpace(value); value != "" {
					candidates = append(candidates, value)
				}
			}
		}
		fallback := ""
		for _, candidate := range candidates {
			ip := net.ParseIP(candidate)
			if ip == nil {
				continue
			}
			normalized := ip.String()
			if fallback == "" {
				fallback = normalized
			}
			if isPublicClientIP(ip) {
				return normalized
			}
		}
		if fallback != "" {
			return fallback
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil {
		return host
	}
	return r.RemoteAddr
}

func isPublicClientIP(ip net.IP) bool {
	return ip != nil && !ip.IsPrivate() && !ip.IsLoopback() && !ip.IsLinkLocalUnicast() && !ip.IsLinkLocalMulticast() &&
		!ip.IsUnspecified() && !ip.IsMulticast()
}
