package server

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"time"

	"answergata/internal/relayclient"
	bridgev2 "answergata/proto/bridge/v2"
	"google.golang.org/protobuf/proto"
)

const (
	teamReadCapability = "team-read/v1"
	maxTeamReads       = 4
	teamReadTimeout    = 15 * time.Second
	maxTeamReadPayload = 1024
)

// Admission runs on the read loop, before spawning work, so a subsequent
// cancel cannot race ahead of registration. Reads never use model stream slots.
func (c *wsClient) handleTeamRead(frame *bridgev2.EncryptedFrame, payload []byte) error {
	// A second final/error with the same request ID and method would corrupt
	// the first response's chunk stream. Ignore duplicates (even malformed
	// ones) while the original read owns that identity.
	if c.teamReadActive(frame.GetRequestId()) {
		return nil
	}
	if !c.server.cfg.TeamReadEnabled {
		return c.sendTeamReadError(frame, http.StatusServiceUnavailable, "team_bridge_disabled", false)
	}
	if !c.teamReadNegotiated {
		return c.sendTeamReadError(frame, http.StatusConflict, "team_protocol_not_negotiated", false)
	}
	request := &bridgev2.TeamReadRequest{}
	if !frame.GetFinal() || len(frame.GetRequestId()) < 8 || len(frame.GetRequestId()) > 128 ||
		len(payload) > maxTeamReadPayload || proto.Unmarshal(payload, request) != nil || !validTeamReadRequest(request) {
		return c.sendTeamReadError(frame, http.StatusBadRequest, "team_read_invalid", false)
	}
	ctx, cancel := context.WithTimeout(context.Background(), teamReadTimeout)
	if code := c.addTeamRead(frame.GetRequestId(), cancel); code != "" {
		cancel()
		if code == "team_read_request_active" {
			return nil
		}
		status := http.StatusConflict
		if code == "team_read_busy" {
			status = http.StatusTooManyRequests
		}
		return c.sendTeamReadError(frame, status, code, code == "team_read_busy")
	}
	go func() {
		defer cancel()
		defer c.removeTeamRead(frame.GetRequestId())
		ctx = relayclient.WithRequestID(ctx, frame.GetRequestId())
		ctx = relayclient.WithAnswerSessionID(ctx, c.session.ID)
		ctx = relayclient.WithRegisteredEmail(ctx, c.session.UserEmail)
		status, body, err := c.server.relay.TeamRead(ctx, c.session.RelayAPIBaseURL, c.session.RelayAPIKey, request.GetResource(), request.GetTeamId())
		if err == nil && request.GetResource() == "capabilities" && status >= 200 && status < 300 {
			body, err = bindTeamOwnerScope(body, c.session.RelayAPIBaseURL, c.session.UserID)
		}
		if err != nil {
			code, status, retryable := "team_read_upstream_unavailable", http.StatusBadGateway, true
			switch {
			case errors.Is(err, context.Canceled):
				code, status, retryable = "team_read_cancelled", 499, false
			case errors.Is(err, context.DeadlineExceeded):
				code, status = "team_read_timeout", http.StatusGatewayTimeout
			case errors.Is(err, relayclient.ErrTeamReadResponseTooLarge):
				code, retryable = "team_read_response_too_large", false
			case errors.Is(err, errTeamOwnerScope):
				code, retryable = "team_owner_scope_invalid", false
			}
			_ = c.sendTeamReadError(frame, status, code, retryable)
			return
		}
		_ = c.sendChunkedJSONResponse(frame, status, body, nil)
	}()
	return nil
}

func validTeamReadRequest(request *bridgev2.TeamReadRequest) bool {
	if request.GetProtocolVersion() != 1 || len(request.ProtoReflect().GetUnknown()) != 0 {
		return false
	}
	switch request.GetResource() {
	case "capabilities", "instances":
		return request.GetTeamId() == 0
	case "instance":
		return request.GetTeamId() > 0 && request.GetTeamId() <= math.MaxInt64
	default:
		return false
	}
}

func (c *wsClient) teamReadActive(id string) bool {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	return c.teamReadCancels[id] != nil
}

func (c *wsClient) addTeamRead(id string, cancel context.CancelFunc) string {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	select {
	case <-c.done:
		return "team_connection_closed"
	default:
	}
	if c.teamReadCancels[id] != nil {
		return "team_read_request_active"
	}
	if c.cancels[id] != nil || c.teamControlCancels[id] != nil {
		return "team_read_request_conflict"
	}
	if len(c.teamReadCancels) >= maxTeamReads {
		return "team_read_busy"
	}
	if c.teamReadCancels == nil {
		c.teamReadCancels = make(map[string]context.CancelFunc)
	}
	c.teamReadCancels[id] = cancel
	return ""
}

func (c *wsClient) removeTeamRead(id string) {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	delete(c.teamReadCancels, id)
}

func (c *wsClient) cancelTeamReads() {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	for _, cancel := range c.teamReadCancels {
		cancel()
	}
}

// This cancels only a read observation. It is not a Run/dispatch cancellation.
func (c *wsClient) handleTeamReadCancel(frame *bridgev2.EncryptedFrame, payload []byte) error {
	if !c.server.cfg.TeamReadEnabled {
		return c.sendTeamReadError(frame, http.StatusServiceUnavailable, "team_bridge_disabled", false)
	}
	if !c.teamReadNegotiated {
		return c.sendTeamReadError(frame, http.StatusConflict, "team_protocol_not_negotiated", false)
	}
	request := &bridgev2.CancelRequest{}
	if !frame.GetFinal() || len(frame.GetRequestId()) < 8 || len(frame.GetRequestId()) > 128 ||
		len(payload) > maxTeamReadPayload || proto.Unmarshal(payload, request) != nil ||
		len(request.GetTargetRequestId()) < 8 || len(request.GetTargetRequestId()) > 128 || len(request.ProtoReflect().GetUnknown()) != 0 {
		return c.sendTeamReadError(frame, http.StatusBadRequest, "team_read_invalid", false)
	}
	c.stateMu.Lock()
	cancel := c.teamReadCancels[request.GetTargetRequestId()]
	c.stateMu.Unlock()
	if cancel == nil {
		return c.sendTeamReadError(frame, http.StatusNotFound, "team_read_not_active", false)
	}
	cancel()
	return c.sendChunkedJSONResponse(frame, http.StatusAccepted, []byte(`{"cancel_requested":true}`), nil)
}

func (c *wsClient) sendTeamReadError(frame *bridgev2.EncryptedFrame, status int, code string, retryable bool) error {
	// Fixed public diagnostics only; upstream addresses/credentials never escape.
	body, err := json.Marshal(map[string]any{"error": map[string]any{
		"code": code, "message": code, "request_id": frame.GetRequestId(), "retryable": retryable,
	}})
	if err != nil {
		return err
	}
	return c.sendChunkedJSONResponse(frame, status, body, nil)
}
