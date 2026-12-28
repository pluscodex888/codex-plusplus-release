package server

import (
	"context"
	"errors"
	"net/http"
	"time"

	"answergata/internal/relayclient"
	bridgev2 "answergata/proto/bridge/v2"
	"google.golang.org/protobuf/proto"
)

const (
	maxTeamControls       = 4
	maxTeamCancelControls = 1
	teamControlTimeout    = 15 * time.Second
	// version tag/value(2), longest action(18), 3 IDs(102), body tag/length(5), cursor(10).
	maxTeamControlProtobufOverhead = 137
	maxTeamControlPayloadBytes     = relayclient.MaxTeamControlBodyBytes + maxTeamControlProtobufOverhead
	maxTeamControlCiphertextBytes  = maxTeamControlPayloadBytes + 16
)

func (c *wsClient) inboundFrameLimit(method bridgev2.Method) int {
	if method == bridgev2.Method_TEAM_CONTROL && c.teamControlWasNegotiated() {
		return maxTeamControlCiphertextBytes
	}
	return c.server.cfg.MaxFrameBytes
}

func (c *wsClient) teamContextReady() bool {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	return c.server.cfg.TeamContextEnabled && c.teamContextNegotiated
}

func (c *wsClient) teamContextWasNegotiated() bool {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	return c.teamContextNegotiated
}

func (c *wsClient) teamProjectMetadataReady() bool {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	return c.server.cfg.TeamContextEnabled && c.teamProjectMetadataNegotiated
}

func (c *wsClient) teamProjectMetadataWasNegotiated() bool {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	return c.teamProjectMetadataNegotiated
}

func (c *wsClient) teamControlWasNegotiated() bool {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	return c.teamContextNegotiated || c.teamProjectMetadataNegotiated
}

func isTeamProjectMetadataAction(action string) bool {
	switch action {
	case "project_capabilities", "project_list", "project_workspace_bind", "project_resident_setting":
		return true
	default:
		return false
	}
}

func (c *wsClient) handleTeamControl(frame *bridgev2.EncryptedFrame, payload []byte) error {
	if c.teamControlActive(frame.GetRequestId()) {
		return nil
	}
	request := &bridgev2.TeamControlRequest{}
	if !frame.GetFinal() || len(frame.GetRequestId()) < 8 || len(frame.GetRequestId()) > 128 || len(payload) > maxTeamControlPayloadBytes ||
		proto.Unmarshal(payload, request) != nil || request.GetProtocolVersion() != 1 || len(request.ProtoReflect().GetUnknown()) != 0 {
		return c.sendTeamReadError(frame, http.StatusBadRequest, "team_control_invalid", false)
	}
	metadataRequest := isTeamProjectMetadataAction(request.GetAction())
	if !c.teamContextWasNegotiated() && !(metadataRequest && c.teamProjectMetadataWasNegotiated()) {
		if !c.server.cfg.TeamContextEnabled {
			return c.sendTeamReadError(frame, http.StatusServiceUnavailable, "team_context_disabled", false)
		}
		return c.sendTeamReadError(frame, http.StatusConflict, "team_protocol_not_negotiated", false)
	}
	control := relayclient.TeamControlRequest{Action: request.GetAction(), ProjectID: request.GetProjectId(), RunID: request.GetRunId(),
		CandidateID: request.GetCandidateId(), TaskID: request.GetTaskId(), Body: request.GetBody(), AfterSequence: request.GetAfterSequence()}
	httpMethod, _, ok := relayclient.TeamControlRoute(control)
	if !ok {
		return c.sendTeamReadError(frame, http.StatusBadRequest, "team_control_invalid", false)
	}
	// Disabling new work must retain observation, stop, and durable fact reporting.
	if !c.server.cfg.TeamContextEnabled && !teamControlRecoveryAction(control.Action) {
		return c.sendTeamReadError(frame, http.StatusServiceUnavailable, "team_context_disabled", false)
	}
	ctx, cancel := context.WithTimeout(context.Background(), teamControlTimeout)
	if code := c.addTeamControl(frame.GetRequestId(), control.Action, cancel); code != "" {
		cancel()
		if code == "team_control_request_active" {
			return nil
		}
		status := http.StatusConflict
		if code == "team_control_busy" {
			status = http.StatusTooManyRequests
		}
		return c.sendTeamReadError(frame, status, code, code == "team_control_busy")
	}
	go func() {
		defer cancel()
		defer c.removeTeamControl(frame.GetRequestId())
		ctx = relayclient.WithRequestID(ctx, frame.GetRequestId())
		status, body, err := c.server.relay.TeamControl(ctx, c.session.RelayAPIBaseURL, c.session.RelayAPIKey, control)
		if err != nil {
			code, status, retryable := "team_control_upstream_unavailable", http.StatusBadGateway, httpMethod == http.MethodGet
			switch {
			case errors.Is(err, context.Canceled):
				code, status, retryable = "team_control_cancelled", 499, false
			case errors.Is(err, context.DeadlineExceeded):
				code, status = "team_control_timeout", http.StatusGatewayTimeout
			case errors.Is(err, relayclient.ErrTeamControlResponseTooLarge):
				code, retryable = "team_control_response_too_large", false
			}
			_ = c.sendTeamReadError(frame, status, code, retryable)
			return
		}
		_ = c.sendChunkedJSONResponse(frame, status, body, nil)
	}()
	return nil
}

func teamControlRecoveryAction(action string) bool {
	switch action {
	case "run_get", "run_events", "run_cancel", "operation_result", "run_reconcile", "role_result", "handoff_ack":
		return true
	default:
		return false
	}
}

func (c *wsClient) teamControlActive(id string) bool {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	return c.teamControlCancels[id] != nil
}
func (c *wsClient) addTeamControl(id, action string, cancel context.CancelFunc) string {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	select {
	case <-c.done:
		return "team_connection_closed"
	default:
	}
	if c.teamControlCancels[id] != nil {
		return "team_control_request_active"
	}
	if c.cancels[id] != nil || c.teamReadCancels[id] != nil {
		return "team_control_request_conflict"
	}
	urgent := 0
	for _, activeAction := range c.teamControlActions {
		if activeAction == "run_cancel" {
			urgent++
		}
	}
	if action == "run_cancel" {
		if urgent >= maxTeamCancelControls {
			return "team_control_busy"
		}
	} else if len(c.teamControlCancels)-urgent >= maxTeamControls {
		return "team_control_busy"
	}
	if c.teamControlCancels == nil {
		c.teamControlCancels = make(map[string]context.CancelFunc)
	}
	if c.teamControlActions == nil {
		c.teamControlActions = make(map[string]string)
	}
	c.teamControlCancels[id] = cancel
	c.teamControlActions[id] = action
	return ""
}
func (c *wsClient) removeTeamControl(id string) {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	delete(c.teamControlCancels, id)
	delete(c.teamControlActions, id)
}
func (c *wsClient) cancelTeamControls() {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	for _, cancel := range c.teamControlCancels {
		cancel()
	}
}

// Transport cancellation affects this HTTP observation only. Run cancellation
// is the explicit run_cancel action forwarded to New API's durable endpoint.
func (c *wsClient) handleTeamControlCancel(frame *bridgev2.EncryptedFrame, payload []byte) error {
	if !c.teamControlWasNegotiated() {
		if !c.server.cfg.TeamContextEnabled {
			return c.sendTeamReadError(frame, http.StatusServiceUnavailable, "team_context_disabled", false)
		}
		return c.sendTeamReadError(frame, http.StatusConflict, "team_protocol_not_negotiated", false)
	}
	request := &bridgev2.CancelRequest{}
	if !frame.GetFinal() || len(frame.GetRequestId()) < 8 || len(frame.GetRequestId()) > 128 || len(payload) > maxTeamReadPayload ||
		proto.Unmarshal(payload, request) != nil || len(request.GetTargetRequestId()) < 8 || len(request.GetTargetRequestId()) > 128 || len(request.ProtoReflect().GetUnknown()) != 0 {
		return c.sendTeamReadError(frame, http.StatusBadRequest, "team_control_invalid", false)
	}
	c.stateMu.Lock()
	conflict := c.teamControlCancels[frame.GetRequestId()] != nil || c.teamReadCancels[frame.GetRequestId()] != nil || c.cancels[frame.GetRequestId()] != nil
	cancel := c.teamControlCancels[request.GetTargetRequestId()]
	c.stateMu.Unlock()
	if conflict {
		return c.sendTeamReadError(frame, http.StatusConflict, "team_control_request_conflict", false)
	}
	if cancel == nil {
		return c.sendTeamReadError(frame, http.StatusNotFound, "team_control_not_active", false)
	}
	cancel()
	return c.sendChunkedJSONResponse(frame, http.StatusAccepted, []byte(`{"cancel_requested":true}`), nil)
}
