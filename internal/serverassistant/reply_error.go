package serverassistant

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
)

// ReplyError reports transport diagnostics and provider bytes. The existing
// business gateway decides fallback; NoReplay prevents original-card retries.
type ReplyError struct {
	Code            string
	Stage           string
	Outcome         string
	Cause           error
	CauseReason     string
	RequestBytes    int
	UpstreamStatus  int
	UpstreamBody    []byte
	UpstreamHeaders http.Header
	ProviderEvent   []byte
	TurnID          string
	ReadAttempts    int
}

func (e *ReplyError) Error() string {
	stage := e.Stage
	if stage == "" {
		stage = "reply"
	}
	outcome := e.Outcome
	if outcome == "" {
		outcome = "unknown"
	}
	detail := map[string]any{"family": "server_assistant_failure", "code": e.Code, "stage": stage, "generation_outcome": outcome}
	if e.TurnID != "" {
		detail["turn_id"] = e.TurnID
	}
	if e.ReadAttempts > 0 {
		detail["read_attempts"] = e.ReadAttempts
	}
	if e.RequestBytes > 0 {
		detail["request_bytes"] = e.RequestBytes
	}
	message := e.Code
	if e.Cause != nil {
		var network net.Error
		causeDetail := map[string]any{"message": e.Cause.Error(), "timeout": errors.As(e.Cause, &network) && network.Timeout(), "canceled": errors.Is(e.Cause, context.Canceled)}
		if e.CauseReason != "" {
			causeDetail["reason"] = e.CauseReason
		}
		detail["cause"] = causeDetail
		message += ": " + e.Cause.Error()
	}
	if e.UpstreamStatus != 0 || e.UpstreamBody != nil || len(e.UpstreamHeaders) != 0 {
		detail["upstream_http"] = map[string]any{"status": e.UpstreamStatus, "body": string(e.UpstreamBody), "headers": replyDiagnosticHeaders(e.UpstreamHeaders)}
	}
	providerError := map[string]any{"code": e.Code, "message": message, "type": "server_assistant_error"}
	var httpError struct {
		Error map[string]any `json:"error"`
	}
	if json.Unmarshal(e.UpstreamBody, &httpError) == nil && len(httpError.Error) != 0 {
		providerError = httpError.Error
	}
	if json.Valid(e.ProviderEvent) {
		detail["upstream_event"] = json.RawMessage(e.ProviderEvent)
		var event struct {
			Error    map[string]any `json:"error"`
			Response struct {
				Error map[string]any `json:"error"`
			} `json:"response"`
		}
		if json.Unmarshal(e.ProviderEvent, &event) == nil {
			if len(event.Error) != 0 {
				providerError = event.Error
			} else if len(event.Response.Error) != 0 {
				providerError = event.Response.Error
			}
		}
	}
	// Preserve PC diagnostics as well as the proxy's own stage. The family is
	// stable across future detail codes; fallback policy stays in the gateway.
	if pc, exists := providerError["server_assistant"]; exists {
		detail["pc_error"] = pc
	}
	providerError["server_assistant"] = detail
	raw, _ := json.Marshal(map[string]any{"error": providerError})
	return string(raw)
}
func (e *ReplyError) StatusCode() int {
	if e.Code == "server_assistant_dispatch_canceled" && e.Outcome == "canceled" {
		// nginx/Apache use 499 for a client-closed request. There is no standard
		// net/http constant, but preserving this status prevents a caller abort
		// from being counted as a server 502.
		return 499
	}
	if e.UpstreamStatus >= 400 && e.UpstreamStatus <= 599 {
		return e.UpstreamStatus
	}
	// SSE can reject invalid input after HTTP 200 established the transport.
	// Classify only the structured provider error, retaining the original event
	// and replay fence independently of the downstream status.
	type providerError struct {
		Type            string          `json:"type"`
		Code            string          `json:"code"`
		ServerAssistant json.RawMessage `json:"server_assistant"`
	}
	var event struct {
		Error    *providerError `json:"error"`
		Response struct {
			Error *providerError `json:"error"`
		} `json:"response"`
	}
	if json.Unmarshal(e.ProviderEvent, &event) == nil {
		failure := event.Error
		if failure == nil {
			failure = event.Response.Error
		}
		// The assistant may report its real upstream HTTP rejection over an
		// already accepted SSE transport. Preserve that explicit status without
		// changing the accepted outcome, original event, or no-replay fence.
		if failure != nil {
			var pc struct {
				UpstreamHTTP struct {
					Status int `json:"status"`
				} `json:"upstream_http"`
			}
			if json.Unmarshal(failure.ServerAssistant, &pc) == nil && pc.UpstreamHTTP.Status >= 400 && pc.UpstreamHTTP.Status <= 599 {
				return pc.UpstreamHTTP.Status
			}
		}
		if failure != nil && (failure.Type == "invalid_request_error" || failure.Code == "invalid_request_error") {
			return http.StatusBadRequest
		}
	}
	return http.StatusBadGateway
}
func (e *ReplyError) NoReplay() bool { return true }
func (e *ReplyError) Unwrap() error  { return e.Cause }
func (e *ReplyError) UpstreamSSEEvent() []byte {
	if !json.Valid(e.ProviderEvent) {
		return nil
	}
	var event map[string]json.RawMessage
	if json.Unmarshal(e.ProviderEvent, &event) != nil {
		return nil
	}
	var explained struct {
		Error map[string]json.RawMessage `json:"error"`
	}
	_ = json.Unmarshal([]byte(e.Error()), &explained)
	event["server_assistant"] = explained.Error["server_assistant"]
	if string(event["type"]) == `"server_assistant.error"` {
		event["type"] = json.RawMessage(`"error"`)
		event["source"] = json.RawMessage(`"server_assistant"`)
	}
	if _, exists := event["error"]; exists {
		event["error"], _ = json.Marshal(explained.Error)
	}
	if response, exists := event["response"]; exists {
		var fields map[string]json.RawMessage
		if json.Unmarshal(response, &fields) == nil {
			if _, exists := fields["error"]; exists {
				fields["error"], _ = json.Marshal(explained.Error)
				event["response"], _ = json.Marshal(fields)
			}
		}
	}
	raw, _ := json.Marshal(event)
	return raw
}
func (e *ReplyError) Headers() http.Header { return http.Header{SelectedHeader: []string{"1"}} }

// Retain correlation/retry diagnostics without copying cookies or credentials.
func replyDiagnosticHeaders(headers http.Header) http.Header {
	out := make(http.Header)
	for _, name := range []string{"Content-Type", "Retry-After", "X-Request-Id", "X-Oai-Request-Id", "Openai-Request-Id", "X-Codexpp-Raw-Run-Id", "X-Codexpp-Raw-Turn-Id", "X-Codexpp-Raw-Error", "X-Codexpp-Raw-State"} {
		if values := headers.Values(name); len(values) != 0 {
			out[name] = append([]string(nil), values...)
		}
	}
	return out
}
