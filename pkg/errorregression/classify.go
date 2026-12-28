package errorregression

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"github.com/QuantumNous/new-api/pkg/upstreamerror"
	"github.com/QuantumNous/new-api/types"
	"io"
	"net"
	"strconv"
	"strings"
	"syscall"
)

// Classification affects the regression archive only, never routing, billing,
// ordinary error logs or the error returned to the caller.
type Classification struct {
	Include bool   `json:"include"`
	Reason  string `json:"reason"`
}

func Classify(stage string, status int, code string, err error) Classification {
	var statusError interface{ StatusCode() int }
	if status == 0 && errors.As(err, &statusError) {
		status = statusError.StatusCode()
	}
	c := strings.ToLower(strings.TrimSpace(code))
	if serverAssistantNetworkError(stage, c, err) {
		return Classification{Reason: "network"}
	}
	// Ordinary summary generation preserves the provider's exact code in a
	// typed carrier. Filter only that wrapper, never an independent billing,
	// decoder or history error merely associated with an overloaded request.
	if (stage == "relay" || stage == "upstream_response") && c == "context_summary_v2_failed" {
		var cause interface{ RegressionUpstreamCode() string }
		if errors.As(err, &cause) && cause.RegressionUpstreamCode() == "server_is_overloaded" {
			return Classification{Reason: "rate_limit"}
		}
	}
	// A gateway admission rejection belongs to the configured fallback path,
	// not the code-regression archive. Keep local auth/billing/decoder failures.
	if channelAdmissionStage(stage) && channelAdmissionWrapper(c) {
		var classified interface{ ChannelAdmissionRejected() bool }
		if errors.As(err, &classified) && classified.ChannelAdmissionRejected() || err != nil && upstreamerror.ChannelAdmission(err.Error()) {
			return Classification{Reason: "channel_admission"}
		}
	}
	if stage == "upstream_response" || stage == "upstream_receive" || stage == "downstream_response" || stage == "relay" {
		if explicitUpstreamRateLimit(err) {
			return Classification{Reason: "rate_limit"}
		}
	}

	// Provider capacity rejection may arrive inside HTTP 200 SSE. Exclude the
	// exact code from regression storage, without changing forwarding or fallback.
	if status == 429 || c == "429" || c == "rate_limit_error" || c == "rate_limit_exceeded" || c == "too_many_requests" || c == "server_is_overloaded" {
		return Classification{Reason: "rate_limit"}
	}
	if c == "context_deadline_exceeded" {
		return Classification{Reason: "timeout"}
	}
	if c == "context_canceled" || c == "client_cancelled" {
		return Classification{Reason: "cancelled"}
	}
	if errors.Is(err, context.Canceled) {
		return Classification{Reason: "cancelled"}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return Classification{Reason: "timeout"}
	}
	var transport net.Error
	if errors.As(err, &transport) {
		return Classification{Reason: "network"}
	}
	// A precise local invariant/decoder error must not disappear just because
	// its outward wrapper used 502/504 or mentioned an upstream timeout.
	for _, prefix := range []string{"external_history_", "mapped_raw_response_", "opaque_", "conversion_", "protocol_", "decode_", "parse_", "billing_receipt_", "billing_invariant", "routing_model_", "internal_invariant", "handler_panic"} {
		if strings.HasPrefix(c, prefix) {
			return Classification{Include: true, Reason: "code_or_protocol"}
		}
	}
	// Precise transport templates can arrive flattened through SSE.
	// Require the whole known message and a wire-stage generic wrapper: an
	// embedded quote, business code, or independent billing failure is not excluded.
	if err != nil {
		switch stage {
		case "transport", "upstream_send", "upstream_receive", "upstream_response", "downstream_response":
			switch c {
			case "upstream_error", "upstream_send_error", "body_read_error", "execution_failed", "internal_server_error", "server_error", "stream_error", "http_error", "error":
				if goHTTP2PeerInternalError(strings.TrimSpace(err.Error())) {
					return Classification{Reason: "network"}
				}
				switch strings.TrimSpace(err.Error()) {
				case "native: cronet_network failed (http2 ERR_HTTP2_PROTOCOL_ERROR -337)", "egress: cronet_network failed (http2 ERR_HTTP2_PROTOCOL_ERROR -337)":
					return Classification{Reason: "network"}
				}
			}
		}
	}
	if status == 408 || status == 504 {
		return Classification{Reason: "timeout"}
	}
	var unknown x509.UnknownAuthorityError
	var invalid x509.CertificateInvalidError
	var hostname x509.HostnameError
	if errors.As(err, &unknown) || errors.As(err, &invalid) || errors.As(err, &hostname) || errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.EPIPE) {
		return Classification{Reason: "network"}
	}
	// Unexpected EOF is a network exclusion only when reading the wire, not
	// when parsing a complete, but malformed, JSON/context document.
	// The ingress tee reports this before decoding. Restrict the exclusion to
	// its exact code and typed cause; a same-text decoder error stays visible.
	if stage == "ingress" && c == "body_read_error" && errors.Is(err, io.ErrUnexpectedEOF) {
		return Classification{Reason: "network"}
	}
	if (stage == "upstream_receive" || stage == "upstream_response" || stage == "downstream_write") && (errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)) {
		return Classification{Reason: "network"}
	}
	switch c {
	case "personal-team-blocked:spending-limit":
		// A precise provider credit/subscription rejection is capacity, not a
		// code defect. Keep mismatched statuses and local billing/decoder errors.
		// This decision never alters the original response or fallback policy.
		if status == 402 {
			switch stage {
			case "upstream_receive", "upstream_response", "downstream_response", "relay":
				return Classification{Reason: "account_or_capacity"}
			}
		}
	case "insufficient_user_quota":
		// The billing producer reserves 403 for actual capacity rejection;
		// storage/query failures must retain their distinct 5xx error code.
		// Unknown or mismatched statuses still need investigation.
		if status == 403 {
			return Classification{Reason: "account_or_capacity"}
		}
	case "timeout", "request_timeout", "upstream_timeout", "connection_timeout", "connect_timeout", "read_timeout", "write_timeout", "context_deadline_exceeded", "err_connection_timed_out":
		return Classification{Reason: "timeout"}
	case "transport_error", "network_error", "connection_error", "connection_refused", "connection_reset", "connection_closed", "dns_error", "dns_lookup_failed", "tls_error", "tls_handshake_error", "proxy_error", "proxy_connect_failed", "proxy_connection_failed", "socks_connect_failed", "socks5_connect_failed", "err_proxy_connection_failed", "err_socks_connection_failed", "err_name_not_resolved", "err_connection_reset":
		return Classification{Reason: "network"}
	case "insufficient_quota", "insufficient_balance", "overloaded_error", "server_overloaded":
		return Classification{Reason: "account_or_capacity"}
	}
	if err != nil && (stage == "relay" || stage == "billing" || stage == "upstream_send" || stage == "upstream_receive" || stage == "upstream_response" || stage == "downstream_response" || stage == "downstream_write") {
		message := strings.ToLower(err.Error())
		for _, marker := range []string{"i/o timeout", "context deadline exceeded", "tls handshake timeout", "err_connection_timed_out", "client.timeout exceeded", "connection timed out", "request timed out", "upstream timed out"} {
			if strings.Contains(message, marker) {
				return Classification{Reason: "timeout"}
			}
		}
		for _, marker := range []string{"dial tcp", "dial udp", "socks connect", "socks5 connect", "proxyconnect tcp", "no such host", "connection refused", "connection reset by peer", "broken pipe", "tls: failed to verify certificate", "err_proxy_connection_failed", "err_socks_connection_failed", "err_name_not_resolved"} {
			if strings.Contains(message, marker) {
				return Classification{Reason: "network"}
			}
		}
	}
	// Do not classify arbitrary prompt text or an entire response by keywords:
	// a JSON decoder error may itself quote "timeout" or "socks5".
	return Classification{Include: true, Reason: "needs_code_review"}
}

// Go's HTTP/2 StreamError does not implement net.Error. A generic SSE error
// may therefore flatten this exact peer reset into an ordinary error string.
// Match the complete canonical template, never a quoted prompt or decoder
// explanation. Other HTTP/2 codes keep their existing classification.
func goHTTP2PeerInternalError(message string) bool {
	const prefix = "stream error: stream ID "
	const suffix = "; INTERNAL_ERROR; received from peer"
	if len(message) > 128 || !strings.HasPrefix(message, prefix) || !strings.HasSuffix(message, suffix) {
		return false
	}
	text := strings.TrimSuffix(strings.TrimPrefix(message, prefix), suffix)
	id, err := strconv.ParseUint(text, 10, 31)
	return err == nil && id > 0 && strconv.FormatUint(id, 10) == text
}

type assistantTransportCause struct{ message string }

func (e assistantTransportCause) Error() string { return e.message }

// Only the explicit assistant transport envelope can carry this exclusion.
// Never search messages, arbitrary nested JSON or user history for network words.
func serverAssistantNetworkPayload(raw string) bool {
	if len(raw) == 0 || len(raw) > 256<<10 {
		return false
	}
	type diagnostic struct {
		Family  string `json:"family"`
		Code    string `json:"code"`
		Stage   string `json:"stage"`
		Outcome string `json:"generation_outcome"`
		Cause   struct {
			Code     string `json:"code"`
			Timeout  bool   `json:"timeout"`
			Canceled bool   `json:"canceled"`
		} `json:"cause"`
		PCError json.RawMessage `json:"pc_error"`
	}
	type failure struct {
		Code       string     `json:"code"`
		Source     string     `json:"source"`
		Diagnostic diagnostic `json:"server_assistant"`
	}
	var envelope struct {
		Type     string   `json:"type"`
		Error    *failure `json:"error"`
		Response struct {
			Error *failure `json:"error"`
		} `json:"response"`
	}
	if json.Unmarshal([]byte(raw), &envelope) != nil {
		return false
	}
	switch envelope.Type {
	case "", "error", "server_assistant.error", "response.failed":
	default:
		return false
	}
	entry := envelope.Error
	if entry == nil {
		entry = envelope.Response.Error
	} else if envelope.Response.Error != nil {
		return false
	}
	if entry == nil || entry.Code != "raw_upstream_failed" || entry.Source != "server_assistant" {
		return false
	}
	detail := entry.Diagnostic
	if detail.Family != "server_assistant_failure" || detail.Outcome != "accepted" {
		return false
	}
	if detail.Stage == "generation" {
		if detail.Code != "server_assistant_generation_failed" || len(detail.PCError) == 0 {
			return false
		}
		var pc diagnostic
		if json.Unmarshal(detail.PCError, &pc) != nil {
			return false
		}
		detail = pc
	}
	return detail.Family == "server_assistant_failure" && detail.Stage == "pc_upstream" &&
		(detail.Code == "" || detail.Code == "raw_upstream_failed") &&
		detail.Outcome == "accepted" && len(detail.PCError) == 0 &&
		detail.Cause.Code == "ECONNRESET" && !detail.Cause.Timeout && !detail.Cause.Canceled
}

func serverAssistantNetworkBoundary(stage, code string) bool {
	switch stage {
	case "upstream_receive", "upstream_response", "downstream_response", "relay":
	default:
		return false
	}
	switch code {
	case "raw_upstream_failed", "execution_failed", "upstream_error":
		return true
	}
	return false
}

func serverAssistantNetworkError(stage, code string, err error) bool {
	if err == nil || !serverAssistantNetworkBoundary(stage, code) {
		return false
	}
	var observed assistantTransportCause
	if errors.As(err, &observed) {
		return true
	}
	var upstream interface {
		error
		StatusCode() int
	}
	if errors.As(err, &upstream) && upstream.StatusCode() >= 400 && upstream.StatusCode() <= 599 {
		return serverAssistantNetworkPayload(upstream.Error())
	}
	// The relay's typed error keeps the structured diagnostic outside Error().
	var relayError *types.NewAPIError
	if errors.As(err, &relayError) && relayError.StatusCode >= 400 && relayError.StatusCode <= 599 {
		raw, marshalErr := json.Marshal(struct {
			Error types.OpenAIError `json:"error"`
		}{relayError.ToOpenAIError()})
		return marshalErr == nil && serverAssistantNetworkPayload(string(raw))
	}
	return false
}

func channelAdmissionStage(stage string) bool {
	switch stage {
	case "upstream_response", "upstream_receive", "downstream_response", "relay":
		return true
	}
	return false
}
func channelAdmissionWrapper(code string) bool {
	switch code {
	case "upstream_error", "upstream_send_error", "execution_failed", "server_error", "internal_server_error", "stream_error", "http_error", "error", "response.failed", "upstream_response_failed", "invalid_request_error", "invalid_request":
		return true
	}
	if code == "" {
		return false
	}
	for _, r := range code {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
