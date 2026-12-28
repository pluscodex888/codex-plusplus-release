package middleware

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"hash"
	"time"
	"unicode/utf8"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/logging"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/redisqueue"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/requesttrace"
	"github.com/tidwall/gjson"
)

const maxRelayAuditBody = 64 << 20

// Capture only bytes accepted by the actual downstream writer. A successful
// Write is not proof that New-API or the client consumed the bytes.
type relayEgressCapture struct {
	metadataOnly bool
	body         logging.PrivateAuditBuffer
	digest       hash.Hash
	attempted    int64
	written      int64
	writeFailed  bool
	truncated    bool
	firstWrite   time.Time
	lastWrite    time.Time
}

func (c *relayEgressCapture) write(data []byte, n int, err error) {
	if c == nil {
		return
	}
	if c.digest == nil {
		c.digest = sha256.New()
	}
	c.attempted += int64(len(data))
	if n < 0 {
		n = 0
	}
	if n > len(data) {
		n = len(data)
	}
	c.written += int64(n)
	if err != nil || n != len(data) {
		c.writeFailed = true
	}
	if n == 0 {
		return
	}
	if c.firstWrite.IsZero() {
		c.firstWrite = time.Now()
	}
	c.lastWrite = time.Now()
	_, _ = c.digest.Write(data[:n])
	if c.metadataOnly {
		return
	}
	remaining := maxRelayAuditBody - c.body.Len()
	if n > remaining {
		c.truncated = true
		n = remaining
	}
	_, _ = c.body.Write(data[:n])
}

func (c *relayEgressCapture) publish(ctx context.Context, info *RequestInfo, status int) {
	if c == nil || info == nil {
		return
	}
	state := logging.GetRelayAudit(ctx)
	_, _, index, file, account := state.Snapshot()
	userID, source, answerID, email, session, verified := state.Identity()
	digest := ""
	if c.digest != nil {
		digest = hex.EncodeToString(c.digest.Sum(nil))
	}
	end := "handler_returned"
	peer := "unknown_downstream"
	if source == "new_api" && userID != "" {
		peer = "new_api"
	}
	if ctx.Err() != nil {
		end = "downstream_request_canceled"
	}
	if c.writeFailed {
		end = "downstream_write_error"
	}
	requestBody, responseBody := string(info.Body), ""
	responseEncoding := "utf-8"
	if !utf8.Valid(c.body.Bytes()) {
		responseBody = base64.StdEncoding.EncodeToString(c.body.Bytes())
		responseEncoding = "base64"
	} else {
		responseBody = c.body.String()
	}
	requestDetails := map[string]any{"capture_error": "request_capture_unavailable"}
	if state != nil && state.Ingress != nil {
		requestBody, requestDetails = state.Ingress.Snapshot()
		requestDetails["content_type"] = state.IngressContentType
		requestDetails["content_encoding"] = state.IngressContentEncoding
		requestDetails["stage"] = "client_to_cli_proxy"
		requestDetails["semantics"] = "bytes_read_from_inbound_body_not_provider_request"
	}
	if c.metadataOnly {
		requestBody = ""
		responseBody = ""
	}
	record := map[string]any{
		"record_type": "cli_proxy_egress", "timestamp": info.Timestamp,
		"answer_user_id": answerID,
		"request_id":     info.RequestID, "answer_session_id": session,
		"registered_email": email, "registered_user_id": userID, "user_id_source": source,
		"auth_index": index, "auth_file_snapshot": file, "account_snapshot": account,
		"provider": "cli_proxy_egress", "model": gjson.Get(requestBody, "model").String(),
		"endpoint": info.Method + " " + info.URL, "http_status_code": status,
		"request_body": requestBody, "response_body": responseBody,
		"failed": status >= 400 || c.writeFailed || ctx.Err() != nil,
		"relay_diagnostics": map[string]any{
			"response_body_encoding": responseEncoding,
			"identity_verified":      verified, "request_capture": requestDetails,
			"outcome_semantics":     "http_status_and_writer_only_not_model_terminal",
			"request_trace":         requesttrace.Get(ctx).Snapshot(),
			"cancel_classification": requesttrace.Reason(ctx, ctx.Err()),
			"downstream_peer":       peer,
			"stage":                 "cli_proxy_to_new_api", "finished_at": time.Now(),
			"first_write_at": c.firstWrite, "last_write_at": c.lastWrite,
			"attempted_bytes": c.attempted, "written_bytes": c.written,
			"write_failed": c.writeFailed, "body_truncated": c.truncated, "body_sha256": digest,
			"end_reason": end, "delivery_semantics": "accepted_by_http_writer_not_client_ack",
		},
	}
	redisqueue.EnqueueRelayAudit(record)
}
