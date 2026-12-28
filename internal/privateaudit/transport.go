// Package privateaudit observes actual HTTP bodies for the existing private
// request-audit queue. It never sends bodies or credential headers to logs.
package privateaudit

import (
	"context"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/logging"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/redisqueue"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/requesttrace"
	"github.com/tidwall/gjson"
)

// WrapClient preserves the client's redirect, cancellation, retry and timeout
// policy. Only streams actually consumed by its transport are observed.
func WrapClient(client *http.Client, stage string) *http.Client {
	if client == nil {
		return nil
	}
	clone := *client
	base := clone.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	clone.Transport = &transport{base: base, stage: stage}
	return &clone
}

type transport struct {
	base  http.RoundTripper
	stage string
}

func (t *transport) RoundTrip(request *http.Request) (*http.Response, error) {
	state := logging.GetRelayAudit(request.Context())
	if state == nil || !redisqueue.Enabled() {
		return t.base.RoundTrip(request)
	}
	started := time.Now()
	attempt := state.NextAttempt()
	identity := freezeIdentity(state)
	requestCapture, responseCapture := &logging.PrivateAuditBody{}, &logging.PrivateAuditBody{}
	copyRequest := request.Clone(request.Context())
	if request.Body != nil {
		copyRequest.Body = &logging.PrivateAuditReadCloser{ReadCloser: request.Body, Capture: requestCapture}
	} else {
		requestCapture.Observe(nil, io.EOF)
	}
	response, err := t.base.RoundTrip(copyRequest)
	if err != nil {
		publish(request.Context(), request, response, identity, attempt, t.stage, started, requestCapture, responseCapture, "transport_error")
		return response, err
	}
	if response == nil || response.Body == nil {
		publish(request.Context(), request, response, identity, attempt, t.stage, started, requestCapture, responseCapture, "no_response_body")
		return response, err
	}
	response.Body = &auditResponse{ReadCloser: response.Body, capture: responseCapture, finish: func(end string) {
		publish(request.Context(), request, response, identity, attempt, t.stage, started, requestCapture, responseCapture, end)
	}}
	return response, err
}

type auditResponse struct {
	io.ReadCloser
	capture *logging.PrivateAuditBody
	once    sync.Once
	finish  func(string)
}

func (b *auditResponse) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	b.capture.Observe(p[:n], err)
	if err != nil {
		end := "upstream_read_error"
		if err == io.EOF {
			end = "upstream_eof"
		}
		b.once.Do(func() { b.finish(end) })
	}
	return n, err
}
func (b *auditResponse) Close() error {
	err := b.ReadCloser.Close()
	b.once.Do(func() { b.finish("body_closed_before_eof") })
	return err
}

type attemptIdentity struct {
	userID, source, answerID, email, session string
	index, file, account                     string
	verified                                 bool
}

func freezeIdentity(state *logging.RelayAuditState) attemptIdentity {
	userID, source, answerID, email, session, verified := state.Identity()
	_, _, index, file, account := state.Snapshot()
	return attemptIdentity{userID, source, answerID, email, session, index, file, account, verified}
}
func publish(ctx context.Context, req *http.Request, resp *http.Response, identity attemptIdentity, attempt uint64, stage string, at time.Time, requestCapture, responseCapture *logging.PrivateAuditBody, end string) {
	requestBody, requestDetail := requestCapture.Snapshot()
	responseBody, responseDetail := responseCapture.Snapshot()
	requestDetail["content_type"], requestDetail["content_encoding"] = req.Header.Get("Content-Type"), req.Header.Get("Content-Encoding")
	status := 0
	if resp != nil {
		status = resp.StatusCode
		responseDetail["content_type"] = resp.Header.Get("Content-Type")
		responseDetail["content_encoding"] = resp.Header.Get("Content-Encoding")
	}
	model := gjson.Get(requestBody, "model").String()
	if model == "" {
		model = gjson.Get(requestBody, "targetModel").String()
	}
	redisqueue.EnqueueRelayAudit(map[string]any{
		"record_type": "cli_proxy_egress", "audit_only": true, "timestamp": at,
		"request_id": logging.GetRequestID(ctx), "answer_session_id": identity.session,
		"registered_user_id": identity.userID, "user_id_source": identity.source, "answer_user_id": identity.answerID, "registered_email": identity.email,
		"auth_index": identity.index, "auth_file_snapshot": identity.file, "account_snapshot": identity.account,
		"provider": "cli_proxy_egress", "model": model,
		"endpoint": req.Method + " " + req.URL.EscapedPath(), "http_status_code": status,
		"request_body": requestBody, "response_body": responseBody,
		"failed": status >= 400 || end == "transport_error" || end == "upstream_read_error",
		"relay_diagnostics": map[string]any{
			"stage": stage, "attempt": attempt, "identity_verified": identity.verified,
			"request_trace": requesttrace.Get(ctx).Snapshot(), "request_capture": requestDetail, "response_capture": responseDetail,
			"end_reason": end, "finished_at": time.Now(),
			"request_semantics":  "bytes_read_by_transport_not_remote_ack",
			"response_semantics": "actual_upstream_bytes_read_not_model_terminal_or_client_delivery",
		},
	})
}
