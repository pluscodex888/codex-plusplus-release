package serverassistant

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	log "github.com/sirupsen/logrus"
)

// Only the accepted turn's read-only journal may reconnect, before exposing a
// response body to a consumer. The generation POST and envelope fence are never
// touched. Application refusals and already exposed streams are not retried.
const acceptedReplyReconnectDelay = 3 * time.Second

func openAcceptedReply(ctx context.Context, client *http.Client, endpoint, token, turnID string) (*http.Response, error) {
	var failure *ReplyError
	for attempt := 1; attempt <= 3; attempt++ {
		if attempt > 1 {
			timer := time.NewTimer(acceptedReplyReconnectDelay)
			select {
			case <-ctx.Done():
				timer.Stop()
				failure.Cause = ctx.Err()
				return nil, failure
			case <-timer.C:
			}
		}
		if ctx.Err() != nil {
			if failure == nil {
				failure = &ReplyError{Code: "server_assistant_reply_unavailable", Stage: "stream_connect", Outcome: "accepted", TurnID: turnID}
			}
			failure.Cause = ctx.Err()
			return nil, failure
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return nil, &ReplyError{Code: "server_assistant_reply_unavailable", Stage: "stream_connect", Outcome: "accepted", Cause: err, TurnID: turnID}
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Close = attempt > 1
		stream, err := client.Do(req)
		retryable := false
		if err != nil {
			failure = &ReplyError{Code: "server_assistant_reply_unavailable", Stage: "stream_connect", Outcome: "accepted", Cause: err, TurnID: turnID, ReadAttempts: attempt}
			var network *net.OpError
			retryable = errors.As(err, &network) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
		} else {
			if stream.StatusCode == http.StatusOK && strings.HasPrefix(strings.ToLower(stream.Header.Get("Content-Type")), "text/event-stream") {
				return stream, nil
			}
			body, readErr := io.ReadAll(stream.Body)
			stream.Body.Close()
			failure = &ReplyError{Code: "server_assistant_reply_rejected", Stage: "stream_connect", Outcome: "accepted", Cause: readErr, UpstreamStatus: stream.StatusCode, UpstreamBody: body, UpstreamHeaders: replyDiagnosticHeaders(stream.Header), TurnID: turnID, ReadAttempts: attempt}
			contentType := strings.ToLower(stream.Header.Get("Content-Type"))
			// A journal gateway can expose a transient 5xx as either an HTML
			// gateway page or an SSE error envelope. The accepted turn is already
			// durable, so reconnecting the read-only journal is safe; the
			// generation POST and tool execution are never replayed here.
			transientBody := strings.HasPrefix(contentType, "text/html") || strings.HasPrefix(contentType, "text/event-stream")
			retryable = stream.StatusCode >= 500 && stream.StatusCode <= 599 && transientBody
		}
		log.WithFields(log.Fields{"turn_id": turnID, "read_attempt": attempt, "http_status": failure.UpstreamStatus, "error_code": failure.Code, "body_sha256": fmt.Sprintf("%x", sha256.Sum256(failure.UpstreamBody)), "will_retry": retryable && attempt < 3 && ctx.Err() == nil}).Warn("server_assistant_journal_connect_failed")
		if ctx.Err() != nil {
			failure.Cause = ctx.Err()
			return nil, failure
		}
		if !retryable {
			return nil, failure
		}
	}
	return nil, failure
}
