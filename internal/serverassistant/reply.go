package serverassistant

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/modelidentity"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/nativehistory"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/privateaudit"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/requesttrace"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/responsescompat"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/waitcompat"
	"github.com/tidwall/sjson"
)

func IsNoReplay(err error) bool {
	for err != nil {
		if e, ok := err.(interface{ NoReplay() bool }); ok && e.NoReplay() {
			return true
		}
		u, ok := err.(interface{ Unwrap() error })
		if !ok {
			return false
		}
		err = u.Unwrap()
	}
	return false
}

// IsAdmissionRetryable identifies a server-assistant failure that is known to
// have happened before a turn was accepted. Only a classified not_started
// rejection authorizes a bounded card or model retry for a server-side 5xx.
// The handoff can fail while awaiting turn/start, so HTTP status alone does
// not prove that no turn was created. Accepted,
// dispatch-uncertain, stream, limit and client/configuration failures remain
// non-replayable.
func IsAdmissionRetryable(err error) bool {
	var reply *ReplyError
	if !errors.As(err, &reply) || reply == nil || reply.Stage != "admission" {
		return false
	}
	if reply.Outcome != "not_started" {
		return false
	}
	return reply.UpstreamStatus >= http.StatusInternalServerError && reply.UpstreamStatus <= 599
}

const EnvelopeMetadataKey = "__server_assistant_envelope"
const SelectedHeader = "X-Answer-Server-Assistant"

var turnIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,256}$`)

// The operator-configured PC service is not a model-provider egress. Do not
// inherit the card's SOCKS transport or process-wide default transport.
var assistantReplyClient = &http.Client{
	Transport: &http.Transport{Proxy: nil, DialContext: (&net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		ForceAttemptHTTP2: true, MaxIdleConns: 16, IdleConnTimeout: 90 * time.Second, TLSHandshakeTimeout: 10 * time.Second},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// OpenReply owns the selected card's PC turn. nil,nil is only for disabled cards.
// Errors carry facts for the existing business fallback policy. An enabled
// card's original model egress must never run, regardless of the failure.
func OpenReply(ctx context.Context, envelope *Envelope, config CardConfig, model string, identity ...*modelidentity.Negotiation) (*http.Response, error) {
	options := ReplyOptions{}
	if len(identity) != 0 {
		options.ModelIdentity = identity[0]
	}
	return OpenReplyWithOptions(ctx, envelope, config, model, options)
}

// ReplyOptions carries separately authenticated presentation features. Neither
// option grants a turn, overrides the original envelope or accepts a response.
type ReplyOptions struct {
	ModelIdentity *modelidentity.Negotiation
	WaitRequest   *waitcompat.Negotiation
}

func OpenReplyWithOptions(ctx context.Context, envelope *Envelope, config CardConfig, model string, options ReplyOptions) (*http.Response, error) {
	if !config.Enabled {
		return nil, nil
	}
	if envelope == nil {
		return nil, &ReplyError{Code: "server_assistant_context_missing", Stage: "input", Outcome: "not_started", Cause: errors.New("original context envelope is missing")}
	}
	if nativehistory.HasClientDualField(envelope.raw) {
		return nil, &ReplyError{Code: "server_assistant_native_binding_unverified", Stage: "input", Outcome: "not_started", Cause: nativehistory.ErrClientDual}
	}
	if !validHandoffURL(config.URL) {
		return nil, &ReplyError{Code: "server_assistant_destination_invalid", Stage: "configuration", Outcome: "not_started", Cause: errors.New("server assistant destination is invalid")}
	}
	token := strings.TrimSpace(os.Getenv(ForwardTokenEnv))
	if token == "" {
		token = strings.TrimSpace(os.Getenv(PCForwardTokenEnv))
	}
	template := strings.TrimSpace(os.Getenv(TemplateEnv))
	if len(token) < 32 || strings.ContainsAny(token, "\r\n") || template == "" {
		return nil, &ReplyError{Code: "server_assistant_not_configured", Stage: "configuration", Outcome: "not_started", Cause: errors.New("service token or template thread is not configured")}
	}
	// The assistant consumes the raw part, independently from the normal request
	// projection. Archive then derive a compatible view without mutating the
	// authenticated envelope or its one-dispatch fence.
	readable := envelope.raw
	var err error
	if envelope.rawGap != nil && nativehistory.NeedsGapProjection("server-assistant", "openai-response", "openai-response", model, readable) {
		readable, err = envelope.rawGap.ProjectAndArchive(ctx, readable, model, "server-assistant", "server_assistant_native_history_gap")
		if err != nil {
			return nil, err
		}
	}
	if nativehistory.NeedsGapProjection("server-assistant", "openai-response", "openai-response", model, readable) && nativehistory.HasRecognizedNativeHistory(readable) {
		return nil, envelope.rawGap.LocalRejection(nativehistory.ErrUnavailable)
	}
	readable, err = nativehistory.DegradeClientCompaction(ctx, readable, model, "server-assistant", "server_assistant_history")
	if err != nil {
		return nil, err
	}
	// Register the raw/common and native alternatives before changing tool IDs
	// or model hints. The signed ingress remains immutable; only this assistant
	// hop may consume these deterministic derived inputs.
	nativehistory.DeriveAssistantNativeInput(ctx, readable, "reply", func(raw []byte) []byte {
		var projectErr error
		if options.ModelIdentity != nil {
			raw, projectErr = modelidentity.Project(raw, options.ModelIdentity, model)
			if projectErr != nil {
				return nil
			}
		}
		raw, projectErr = responsescompat.ProjectHistoryForGPT(raw, model)
		if projectErr != nil {
			return nil
		}
		raw, projectErr = responsescompat.ProjectOfficialGPTCustomItemIDs(raw)
		if projectErr != nil {
			return nil
		}
		raw, projectErr = sjson.SetBytes(raw, "model", model)
		if projectErr != nil {
			return nil
		}
		if options.WaitRequest != nil {
			raw, _ = projectAssistantWaitRequest(raw, options.WaitRequest)
		}
		return raw
	})
	if options.ModelIdentity != nil {
		readable, err = modelidentity.Project(readable, options.ModelIdentity, model)
		if err != nil {
			return nil, err
		}
	}
	readable, err = responsescompat.ProjectHistoryForGPT(readable, model)
	if err != nil {
		return nil, &ReplyError{Code: "server_assistant_context_invalid", Stage: "input", Outcome: "not_started", Cause: err}
	}
	// Repair converted function IDs on this derived handoff. Native custom-call
	// ctc_* IDs and the immutable raw envelope remain intact.
	readable, err = responsescompat.ProjectOfficialGPTCustomItemIDs(readable)
	if err != nil {
		return nil, &ReplyError{Code: "server_assistant_context_invalid", Stage: "input", Outcome: "not_started", Cause: err}
	}
	// The immutable raw envelope belongs to the ingress model. A physical
	// route (including delegated image generation) owns this delivery's model.
	// Both handoff fields must agree: older raw consumers can otherwise send
	// context.model despite receiving the correct targetModel alongside it.
	readable, err = sjson.SetBytes(readable, "model", model)
	if err != nil {
		return nil, &ReplyError{Code: "server_assistant_context_invalid", Stage: "input", Outcome: "not_started", Cause: err}
	}
	waitAttempt := waitcompat.BeginAssistantFinalAttempt(readable, options.WaitRequest, model)
	if options.WaitRequest != nil {
		var receipt waitcompat.RequestReceipt
		readable, receipt = projectAssistantWaitRequest(readable, options.WaitRequest)
		waitcompat.Observe(ctx, receipt, "assistant_raw")
	}
	raw, err := mirrorContext(readable, envelope.session)
	if err != nil {
		return nil, &ReplyError{Code: "server_assistant_context_invalid", Stage: "input", Outcome: "not_started", Cause: err}
	}
	nativeAttempt := nativehistory.PrepareAssistantNative(ctx, readable, model, "reply")
	makeBody := func(native *nativehistory.AssistantNativeAttempt) ([]byte, error) {
		var candidates *[]nativehistory.AssistantNativeCandidate
		if values := native.NativeCandidates(); values != nil {
			candidates = &values
		}
		return json.Marshal(struct {
			Template         string                                    `json:"templateThreadId"`
			Mode             string                                    `json:"executionMode"`
			Model            string                                    `json:"targetModel,omitempty"`
			Context          json.RawMessage                           `json:"context"`
			MediaCallbackURL string                                    `json:"server_assistant_media_callback_url,omitempty"`
			WaitRequest      *waitcompat.AssistantRequestControl       `json:"server_assistant_wait_integer_request,omitempty"`
			NativeInput      string                                    `json:"server_assistant_native_input,omitempty"`
			NativeCandidates *[]nativehistory.AssistantNativeCandidate `json:"server_assistant_native_candidates,omitempty"`
		}{template, "raw", model, raw, normalizedMediaCallbackURL(), waitcompat.AssistantRequestControlFor(waitAttempt, options.WaitRequest, raw, model), native.NativeInput(), candidates})
	}
	body, err := makeBody(nativeAttempt)
	if err != nil {
		return nil, &ReplyError{Code: "server_assistant_request_invalid", Stage: "input", Outcome: "not_started", Cause: err}
	}
	nativeControl := nativeAttempt.Control(body, token)
	if nativeControl == "" {
		nativeAttempt = nil
		body, err = makeBody(nil)
		if err != nil {
			return nil, &ReplyError{Code: "server_assistant_request_invalid", Stage: "input", Outcome: "not_started", Cause: err}
		}
	}
	envelope.mu.Lock()
	if envelope.matched {
		envelope.mu.Unlock()
		return nil, &ReplyError{Code: "server_assistant_already_dispatched"}
	}
	envelope.matched = true
	envelope.mu.Unlock()
	client := privateaudit.WrapClient(assistantReplyClient, "cli_proxy_to_server_assistant")
	var connected atomic.Bool
	postCtx := httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) { connected.Store(true) }})
	endpoint := normalizeHandoffURL(config.URL)
	req, err := http.NewRequestWithContext(postCtx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, &ReplyError{Code: "server_assistant_request_invalid", Stage: "request", Outcome: "not_started", Cause: err}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	attemptNonce, nonceErr := newAdmissionAttemptNonce()
	if nonceErr != nil {
		return nil, &ReplyError{Code: "server_assistant_request_invalid", Stage: "request", Outcome: "not_started", Cause: nonceErr}
	}
	req.Header.Set(admissionAttemptHeader, attemptNonce)
	if nativeControl != "" {
		req.Header.Set(nativehistory.AssistantNativeControlHeader, nativeControl)
	}
	req = waitcompat.WithAssistantFinalObserver(waitAttempt, options.WaitRequest, req, body)
	response, err := requesttrace.Do(client, req, false)
	if err != nil {
		// A caller cancellation is already an authoritative stop signal. Do not
		// report it as a gateway failure (502), and never retry the handoff: the
		// POST may have reached the assistant before the caller disconnected.
		if errors.Is(err, context.Canceled) && ctx.Err() != nil {
			return nil, &ReplyError{Code: "server_assistant_dispatch_canceled", Stage: "dispatch", Outcome: "canceled", Cause: err, CauseReason: requesttrace.Reason(ctx, ctx.Err()), RequestBytes: len(body)}
		}
		if !connected.Load() && ctx.Err() == nil {
			return nil, &ReplyError{Code: "server_assistant_connect_failed", Stage: "connect", Outcome: "not_started", Cause: err, RequestBytes: len(body)}
		}
		response = recoverAcceptedAdmission(ctx, client, endpoint, token, attemptNonce, body)
		if response == nil {
			return nil, &ReplyError{Code: "server_assistant_dispatch_unknown", Stage: "dispatch", Cause: err, RequestBytes: len(body)}
		}
	}
	receiptBytes, readErr := io.ReadAll(response.Body)
	response.Body.Close()
	if readErr != nil {
		return nil, &ReplyError{Code: "server_assistant_receipt_incomplete", Stage: "receipt", Cause: readErr, UpstreamStatus: response.StatusCode, UpstreamBody: receiptBytes, UpstreamHeaders: replyDiagnosticHeaders(response.Header)}
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		knownNotStarted := ctx.Err() == nil && verifiedInitializationRejection(receiptBytes, body, attemptNonce, token, response.StatusCode)
		var rejected struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		_ = json.Unmarshal(receiptBytes, &rejected)
		// These rejections happen at admission, before sync can create/send a turn.
		switch rejected.Error.Code {
		case "server_assistant_http_not_configured", "unauthorized", "local_service_only", "post_required", "json_required", "server_assistant_temp_root_required", "server_assistant_ingress_busy", "external_conversation_too_large", "route_not_exposed":
			knownNotStarted = true
		}
		if knownNotStarted {
			// Only this known pre-dispatch boundary may release the original
			// envelope for the existing configured fallback policy.
			envelope.mu.Lock()
			envelope.matched = false
			envelope.mu.Unlock()
			return nil, &ReplyError{Code: "server_assistant_admission_rejected", Stage: "admission", Outcome: "not_started", UpstreamStatus: response.StatusCode, UpstreamBody: receiptBytes, UpstreamHeaders: replyDiagnosticHeaders(response.Header)}
		}
		return nil, &ReplyError{Code: "server_assistant_admission_unknown", Stage: "admission", Outcome: "unknown", UpstreamStatus: response.StatusCode, UpstreamBody: receiptBytes, UpstreamHeaders: replyDiagnosticHeaders(response.Header)}
	}
	var receipt struct {
		TurnID              string `json:"turnId"`
		Status              string `json:"status"`
		NativeControlSHA256 string `json:"nativeControlSHA256"`
	}
	if json.Unmarshal(receiptBytes, &receipt) != nil || !turnIDPattern.MatchString(receipt.TurnID) || (receipt.Status != "accepted" && receipt.Status != "completed_before_response") {
		return nil, &ReplyError{Code: "server_assistant_receipt_invalid", Stage: "receipt", UpstreamStatus: response.StatusCode, UpstreamBody: receiptBytes, UpstreamHeaders: replyDiagnosticHeaders(response.Header)}
	}
	// An old assistant ignores the optional control. Keep its exact successful
	// common path, without adding a status-query prerequisite for a new proof.
	if nativeControl == "" || receipt.NativeControlSHA256 != nativehistory.Digest([]byte(nativeControl)) {
		nativeAttempt = nil
	}
	events, _ := url.Parse(endpoint)
	events.Path = "/codexpp/server-assistant/turns/" + receipt.TurnID + "/events"
	events.RawPath, events.RawQuery, events.Fragment = "", "", ""
	stream, err := openAcceptedReply(ctx, client, events.String(), token, receipt.TurnID)
	if err != nil {
		return nil, err
	}
	stream.Header.Set("X-Codexpp-Raw-Turn-Id", receipt.TurnID)
	events.Path = "/codexpp/server-assistant/turns/" + receipt.TurnID + "/status"
	stream.Body = bindAcceptedJournalResume(ctx, stream, &replyBody{ReadCloser: stream.Body, client: client, statusURL: events.String(), token: token,
		turnID: receipt.TurnID, runID: stream.Header.Get("X-Codexpp-Raw-Run-Id"), deliveryID: stream.Header.Get("X-Codexpp-Delivery-Id"), nativeAttempt: nativeAttempt})
	return stream, nil
}
