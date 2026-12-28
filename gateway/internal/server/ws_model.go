package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"answergata/internal/relayclient"
	"answergata/internal/store"
	bridgev2 "answergata/proto/bridge/v2"
	"google.golang.org/protobuf/proto"
)

// Keep deployed environment files intact while allowing slow model generation.
// Longer configured deadlines remain valid; legacy 60s deployments get 300s.
func modelStreamFirstByteTimeout(configured time.Duration) time.Duration {
	if configured < 300*time.Second {
		return 300 * time.Second
	}
	return configured
}

func (c *wsClient) handleModelList(frame *bridgev2.EncryptedFrame) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if c.teamContextReady() {
		ctx = relayclient.WithTeamContextCatalog(ctx)
	}
	requestURL := modelListLogURL(c.session.RelayAPIBaseURL, c.session.ClientVersion)
	c.server.log.Info("model list relay request", "request_id", frame.GetRequestId(), "url", requestURL, "method", "GET", "client_version", c.session.ClientVersion)
	status, body, err := c.server.relay.Models(ctx, c.session.RelayAPIBaseURL, c.session.RelayAPIKey, c.session.ClientVersion)
	event := &bridgev2.StreamEvent{EventType: "models", Data: body, UpstreamStatus: int32(status)}
	if err != nil {
		c.server.log.Warn("model list upstream failed", "request_id", frame.GetRequestId(), "url", requestURL, "status", status, "response_bytes", len(body), "error", err)
		event.ErrorCode = "BRIDGE_UPSTREAM_UNAVAILABLE"
		event.Data = nil
	} else {
		c.server.log.Info("model list relay response", "request_id", frame.GetRequestId(), "url", requestURL, "status", status, "response_bytes", len(body), "models", modelListIDs(body))
	}
	_ = c.send(frame.GetRequestId(), bridgev2.Method_MODEL_LIST, event, true)
}

func modelListLogURL(baseURL, clientVersion string) string {
	parsed, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return "[invalid-relay-url]"
	}
	parsed.User = nil
	query := url.Values{}
	if strings.TrimSpace(clientVersion) != "" {
		query.Set("client_version", strings.TrimSpace(clientVersion))
	}
	parsed.Path = strings.TrimRight(parsed.Path, "/") + "/v1/models"
	parsed.RawQuery = query.Encode()
	parsed.Fragment = ""
	return parsed.String()
}

func modelListIDs(body []byte) []string {
	var payload struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if json.Unmarshal(body, &payload) != nil {
		return nil
	}
	ids := make([]string, 0, len(payload.Data))
	for _, item := range payload.Data {
		if id := strings.TrimSpace(item.ID); id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}

func (c *wsClient) handleModelCancel(frame *bridgev2.EncryptedFrame, payload []byte) error {
	request := &bridgev2.CancelRequest{}
	if err := proto.Unmarshal(payload, request); err != nil {
		return err
	}
	c.stateMu.Lock()
	cancel := c.cancels[request.GetTargetRequestId()]
	c.stateMu.Unlock()
	if cancel != nil {
		cancel()
	}
	return c.send(frame.GetRequestId(), bridgev2.Method_SYSTEM_ACK, &bridgev2.StreamEvent{EventType: "cancelled"}, true)
}

func (c *wsClient) addCancel(id string, cancel context.CancelFunc) bool {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	// An explicitly negotiated team read owns its request identity until its
	// response completes. With team discovery off this map remains empty.
	if c.teamReadCancels[id] != nil || c.teamControlCancels[id] != nil {
		return false
	}
	if len(c.cancels) >= c.server.cfg.MaxConcurrentStreams {
		return false
	}
	c.cancels[id] = cancel
	return true
}

func (c *wsClient) removeCancel(id string) {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	delete(c.cancels, id)
}

func (c *wsClient) handleModelStream(frame *bridgev2.EncryptedFrame, payload []byte) {
	request := &bridgev2.ModelRequest{}
	if proto.Unmarshal(payload, request) != nil || len(request.GetIdempotencyKey()) < 8 || len(request.GetIdempotencyKey()) > 128 {
		_ = c.sendStreamError(frame, "BRIDGE_PAYLOAD_INVALID")
		return
	}
	requestBody, errorCode := c.resolveModelRequestBody(request)
	if errorCode != "" {
		_ = c.sendStreamError(frame, errorCode)
		return
	}
	var requestMeta struct {
		Model string `json:"model"`
	}
	_ = json.Unmarshal(requestBody, &requestMeta)
	c.server.log.Info("model stream relay request", "request_id", frame.GetRequestId(), "model", strings.TrimSpace(requestMeta.Model), "method", frame.GetMethod().String(), "url", modelStreamLogURL(c.session.RelayAPIBaseURL, frame.GetMethod()))
	streamID := request.GetIdempotencyKey()
	if request.GetResumeFromEvent() > 0 {
		c.replayStream(frame, streamID, request.GetResumeFromEvent())
		return
	}
	if trafficStore, ok := c.server.store.(store.TrafficStore); ok {
		// Metrics are best-effort and must not add latency or failure modes to
		// the model request itself.
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			err := trafficStore.RecordTrafficRequest(ctx, c.session.UserID, c.session.UserEmail, time.Now().UTC())
			if err != nil && c.server.log != nil {
				c.server.log.Warn("record model traffic failed", "error", err)
			}
		}()
	}
	ctx, cancel := context.WithTimeout(context.Background(), c.server.cfg.StreamTotalTimeout)
	ctx = relayclient.WithCodexSessionID(ctx, request.GetCodexSessionId())
	if frame.GetMethod() == bridgev2.Method_MODEL_RESPONSES && teamModelSingleAttempt(requestBody, c.teamContextWasNegotiated()) {
		ctx = relayclient.WithTeamSingleAttempt(ctx)
	}
	if !c.addCancel(frame.GetRequestId(), cancel) {
		cancel()
		_ = c.sendStreamError(frame, "BRIDGE_RATE_LIMITED")
		return
	}
	defer c.removeCancel(frame.GetRequestId())
	defer cancel()
	method := "responses"
	if frame.GetMethod() == bridgev2.Method_MODEL_CHAT_COMPLETIONS {
		method = "chat/completions"
	} else if frame.GetMethod() == bridgev2.Method_MODEL_RESPONSES_COMPACT {
		method = "responses/compact"
	}
	if frame.GetMethod() == bridgev2.Method_MODEL_RESPONSES_COMPACT {
		status, body, err := c.server.relay.JSON(ctx, c.session.RelayAPIBaseURL, c.session.RelayAPIKey, method, requestBody)
		if err != nil {
			c.server.log.Warn("model compact upstream failed", "request_id", frame.GetRequestId(), "status", status, "error", err)
			_ = c.send(frame.GetRequestId(), frame.GetMethod(), &bridgev2.StreamEvent{EventType: "error", UpstreamStatus: int32(status), ErrorCode: "BRIDGE_UPSTREAM_UNAVAILABLE"}, true)
			return
		}
		_ = c.sendChunkedJSONResponse(frame, status, body, nil)
		return
	}
	started, err := c.server.store.BeginStream(contextWithoutCancel(), c.session.ID, streamID, c.server.cfg.StreamTotalTimeout+c.server.cfg.StreamEventTTL)
	if err != nil {
		c.server.log.Warn("stream idempotency store failed", "request_id", frame.GetRequestId(), "error", err)
		_ = c.sendStreamError(frame, "BRIDGE_INTERNAL_ERROR")
		return
	}
	if !started {
		_ = c.sendStreamError(frame, "BRIDGE_RESUME_UNAVAILABLE")
		return
	}
	index := uint64(1)
	// Once the upstream has acknowledged the stream, silence is not a failure
	// signal. Long-running tools (notably image generation) can legitimately
	// emit no SSE data for many minutes. Completion, transport failure, the
	// explicit MODEL_CANCEL event, or StreamTotalTimeout are authoritative.
	ctx = relayclient.WithRequestID(ctx, frame.GetRequestId())
	ctx = relayclient.WithAnswerSessionID(ctx, c.session.ID)
	ctx = relayclient.WithRegisteredEmail(ctx, c.session.UserEmail)
	teamModelStepID := ""
	ctx = relayclient.WithTeamModelStepObserver(ctx, func(id string) { teamModelStepID = id })
	status, err := c.server.relay.Stream(ctx, c.session.RelayAPIBaseURL, c.session.RelayAPIKey, method, requestBody, modelStreamFirstByteTimeout(c.server.cfg.StreamFirstByteTimeout), 0, func(data []byte) error {
		for _, chunk := range splitStreamEventData(data, c.server.cfg.MaxFrameBytes) {
			event := &bridgev2.StreamEvent{ConversationId: request.GetConversationId(), ContextRevision: request.GetExpectedContextRevision(), EventIndex: index, EventType: "sse", Data: append([]byte(nil), chunk...), UpstreamStatus: 200}
			if index == 1 {
				event.TeamModelStepId = teamModelStepID
			}
			index++
			if err := c.cacheAndSend(frame, streamID, event, false); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		c.server.log.Warn("model stream upstream failed", "request_id", frame.GetRequestId(), "status", status, "error", err)
		errorEvent := modelStreamErrorEvent(status, err)
		errorEvent.EventIndex = index
		if index == 1 {
			errorEvent.TeamModelStepId = teamModelStepID
		}
		_ = c.cacheAndSend(frame, streamID, errorEvent, true)
		return
	}
	_ = c.cacheAndSend(frame, streamID, &bridgev2.StreamEvent{EventIndex: index, EventType: "done", UpstreamStatus: int32(status)}, true)
}

func modelStreamLogURL(baseURL string, method bridgev2.Method) string {
	parsed, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return "[invalid-relay-url]"
	}
	parsed.User = nil
	path := "/v1/responses"
	if method == bridgev2.Method_MODEL_CHAT_COMPLETIONS {
		path = "/v1/chat/completions"
	} else if method == bridgev2.Method_MODEL_RESPONSES_COMPACT {
		path = "/v1/responses/compact"
	}
	parsed.Path = strings.TrimRight(parsed.Path, "/") + path
	parsed.RawQuery = ""
	parsed.Fragment = ""
	return parsed.String()
}

func (c *wsClient) resolveModelRequestBody(request *bridgev2.ModelRequest) ([]byte, string) {
	requestBody := request.GetRequestBody()
	if len(requestBody) > 0 {
		if len(requestBody) > c.server.cfg.MaxFrameBytes || !json.Valid(requestBody) {
			return nil, "BRIDGE_PAYLOAD_INVALID"
		}
		if request.GetConversationId() != "" {
			state, err := c.server.store.GetContext(contextWithoutCancel(), c.session.ID, request.GetConversationId())
			if err != nil || state.Revision != request.GetExpectedContextRevision() {
				return nil, "BRIDGE_CONTEXT_REVISION_MISMATCH"
			}
		}
		return requestBody, ""
	}
	if request.GetConversationId() == "" || request.GetExpectedContextRevision() == 0 {
		return nil, "BRIDGE_PAYLOAD_INVALID"
	}
	state, err := c.server.store.GetContext(contextWithoutCancel(), c.session.ID, request.GetConversationId())
	if err != nil || state.Revision != request.GetExpectedContextRevision() {
		return nil, "BRIDGE_CONTEXT_REVISION_MISMATCH"
	}
	requestBody, err = c.decryptContext(state)
	if err != nil {
		return nil, "BRIDGE_INTERNAL_ERROR"
	}
	if len(requestBody) == 0 || (c.server.cfg.MaxContextBytes > 0 && len(requestBody) > c.server.cfg.MaxContextBytes) || !json.Valid(requestBody) {
		return nil, "BRIDGE_PAYLOAD_INVALID"
	}
	return requestBody, ""
}

func (c *wsClient) cacheAndSend(frame *bridgev2.EncryptedFrame, streamID string, event *bridgev2.StreamEvent, final bool) error {
	payload, err := proto.Marshal(event)
	if err != nil {
		return err
	}
	record := store.StreamRecord{EventIndex: event.GetEventIndex(), Payload: payload, Final: final}
	retention := c.server.cfg.StreamEventTTL
	if !final && retention < c.server.cfg.StreamTotalTimeout {
		// Active streams must remain resumable for their full authoritative
		// lifetime. Completion below shortens retention back to StreamEventTTL.
		retention = c.server.cfg.StreamTotalTimeout
	}
	if err = c.server.store.AppendStreamEvent(contextWithoutCancel(), c.session.ID, streamID, record, c.server.cfg.StreamEventMaxCount, c.server.cfg.StreamEventMaxBytes, retention); err != nil {
		return err
	}
	if final {
		if err = c.server.store.CompleteStream(contextWithoutCancel(), c.session.ID, streamID, c.server.cfg.StreamEventTTL); err != nil {
			return err
		}
	}
	return c.send(frame.GetRequestId(), frame.GetMethod(), event, final)
}

func (c *wsClient) replayStream(frame *bridgev2.EncryptedFrame, streamID string, from uint64) {
	// A resume request follows the still-running authoritative stream. Do not
	// turn a long tool silence into failure after the short completed-event TTL.
	deadline := time.Now().Add(c.server.cfg.StreamTotalTimeout)
	next := from
	for time.Now().Before(deadline) {
		records, err := c.server.store.GetStreamEvents(contextWithoutCancel(), c.session.ID, streamID, next)
		if errors.Is(err, store.ErrNotFound) {
			_ = c.sendStreamError(frame, "BRIDGE_RESUME_UNAVAILABLE")
			return
		}
		if err != nil {
			_ = c.sendStreamError(frame, "BRIDGE_INTERNAL_ERROR")
			return
		}
		for _, record := range records {
			event := &bridgev2.StreamEvent{}
			if proto.Unmarshal(record.Payload, event) != nil {
				_ = c.sendStreamError(frame, "BRIDGE_RESUME_UNAVAILABLE")
				return
			}
			if err = c.send(frame.GetRequestId(), frame.GetMethod(), event, record.Final); err != nil {
				return
			}
			next = record.EventIndex + 1
			if record.Final {
				return
			}
		}
		exists, err := c.server.store.StreamExists(contextWithoutCancel(), c.session.ID, streamID)
		if err != nil || !exists {
			_ = c.sendStreamError(frame, "BRIDGE_RESUME_UNAVAILABLE")
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	_ = c.sendStreamError(frame, "BRIDGE_RESUME_UNAVAILABLE")
}

func (c *wsClient) sendStreamError(frame *bridgev2.EncryptedFrame, code string) error {
	return c.send(frame.GetRequestId(), frame.GetMethod(), &bridgev2.StreamEvent{EventType: "error", ErrorCode: code}, true)
}

func modelStreamErrorEvent(status int, err error) *bridgev2.StreamEvent {
	event := &bridgev2.StreamEvent{
		EventType:      "error",
		UpstreamStatus: int32(status),
		ErrorCode:      "BRIDGE_UPSTREAM_UNAVAILABLE",
	}
	if errors.Is(err, relayclient.ErrFirstByteTimeout) || errors.Is(err, relayclient.ErrIdleTimeout) || errors.Is(err, context.DeadlineExceeded) {
		event.ErrorCode = "BRIDGE_UPSTREAM_TIMEOUT"
		return event
	}

	var upstreamError *relayclient.UpstreamStatusError
	if !errors.As(err, &upstreamError) {
		return event
	}
	data, ok := upstreamErrorSSE(upstreamError.Body, upstreamError.RequestID)
	if !ok {
		return event
	}
	event.EventType = "sse"
	event.Data = data
	event.ErrorCode = ""
	return event
}

func upstreamErrorSSE(body []byte, requestID string) ([]byte, bool) {
	var envelope map[string]json.RawMessage
	if len(body) == 0 || json.Unmarshal(body, &envelope) != nil || len(envelope["error"]) == 0 || string(envelope["error"]) == "null" {
		return nil, false
	}
	// Preserve the original envelope and nested error, including unknown
	// provider fields. Flat fields are compatibility projections for Responses
	// consumers; they never replace the original provider error object.
	var detail map[string]json.RawMessage
	if json.Unmarshal(envelope["error"], &detail) == nil {
		for _, key := range []string{"code", "message", "param", "request_id"} {
			if _, exists := envelope[key]; !exists && len(detail[key]) > 0 {
				envelope[key] = detail[key]
			}
		}
	} else {
		var message string
		if json.Unmarshal(envelope["error"], &message) == nil {
			envelope["message"] = envelope["error"]
		}
	}
	if len(envelope["request_id"]) == 0 && requestID != "" {
		envelope["request_id"], _ = json.Marshal(requestID)
	}
	envelope["type"] = json.RawMessage(`"error"`)
	if len(envelope["sequence_number"]) == 0 {
		envelope["sequence_number"] = json.RawMessage("0")
	}
	payload, err := json.Marshal(envelope)
	if err != nil {
		return nil, false
	}
	return []byte(fmt.Sprintf("event: error\ndata: %s\n\n", payload)), true
}

const streamFrameOverheadReserve = 4 << 10

func splitStreamEventData(data []byte, maxFrameBytes int) [][]byte {
	if len(data) == 0 {
		return nil
	}
	limit := maxFrameBytes - streamFrameOverheadReserve
	if limit <= 0 {
		limit = maxFrameBytes
	}
	if limit <= 0 {
		limit = 1
	}
	chunks := make([][]byte, 0, (len(data)+limit-1)/limit)
	for len(data) > 0 {
		size := len(data)
		if size > limit {
			size = limit
		}
		chunks = append(chunks, data[:size])
		data = data[size:]
	}
	return chunks
}
