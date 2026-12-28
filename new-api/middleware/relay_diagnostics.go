package middleware

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/pkg/requesttrace"
	"github.com/gin-gonic/gin"
)

type activeRelay struct {
	cancel context.CancelCauseFunc
	trace  *requesttrace.Trace
	ctx    context.Context
}

var activeRelays = struct {
	sync.Mutex
	entries map[string]*activeRelay
}{entries: make(map[string]*activeRelay)}

func relayOwnerKey(c *gin.Context, id string) string {
	return fmt.Sprintf("%d:%d:%s", c.GetInt("id"), c.GetInt("token_id"), id)
}

// RelayDiagnostics runs after authentication. Caller headers cannot assert a
// cancellation cause; only the authenticated cancel endpoint records intent.
func RelayDiagnostics() gin.HandlerFunc {
	return func(c *gin.Context) {
		p := c.Request.URL.Path
		if c.Request.Method != http.MethodPost || !(strings.HasSuffix(p, "/responses") || strings.HasSuffix(p, "/responses/compact") || strings.HasSuffix(p, "/chat/completions") || strings.HasSuffix(p, "/messages") || strings.HasSuffix(p, "/completions")) {
			c.Next()
			return
		}
		id := c.GetString(common.RequestIdKey)
		root, cancel := context.WithCancelCause(c.Request.Context())
		ctx, stop := requesttrace.Start(root, id, "new_api", "", func(b []byte) { logger.LogInfo(context.Background(), string(b)) })
		c.Request = c.Request.WithContext(ctx)
		tr := requesttrace.Get(ctx)
		entry := &activeRelay{cancel: cancel, trace: tr, ctx: ctx}
		keys := []string{relayOwnerKey(c, id)}
		if clientID := requesttrace.SafeID(c.GetHeader("X-Client-Request-ID")); clientID != "" && clientID != id {
			keys = append(keys, relayOwnerKey(c, clientID))
			tr.Event("client_correlation", map[string]any{"client_request_id": clientID})
		}
		activeRelays.Lock()
		registered := []string{}
		duplicateClientID := len(keys) > 1 && activeRelays.entries[keys[1]] != nil
		if !duplicateClientID && c.GetInt("id") > 0 && c.GetInt("token_id") > 0 && len(activeRelays.entries) < 20000 {
			for _, key := range keys {
				if activeRelays.entries[key] == nil {
					activeRelays.entries[key] = entry
					registered = append(registered, key)
				}
			}
		}
		activeRelays.Unlock()
		writer := &relayDiagnosticWriter{ResponseWriter: c.Writer, start: time.Now()}
		c.Writer = writer
		defer func() {
			panicValue := recover()
			activeRelays.Lock()
			for _, key := range registered {
				if activeRelays.entries[key] == entry {
					delete(activeRelays.entries, key)
				}
			}
			activeRelays.Unlock()
			stop() // Never report our normal cleanup cancel as a peer disconnect.
			reason := "handler_returned"
			if ctx.Err() != nil {
				reason = requesttrace.Reason(ctx, ctx.Err())
			}
			if panicValue != nil {
				reason = "handler_panic"
			}
			writer.mu.Lock()
			facts := map[string]any{"reason": reason, "http_status": writer.Status(), "attempted_bytes": writer.attempted, "written_bytes": writer.written, "first_write_ms": writer.first, "last_write_ms": writer.last, "write_failed": writer.failed, "delivery_semantics": "accepted_by_http_writer_not_client_ack"}
			writer.mu.Unlock()
			tr.Event("downstream_end", facts)
			cancel(nil)
			if panicValue != nil {
				panic(panicValue)
			}
		}()
		if duplicateClientID {
			c.AbortWithStatusJSON(http.StatusConflict, gin.H{"error": "client_request_id_in_use"})
			return
		}
		c.Next()
	}
}

// RelayCancel requires the same authenticated user AND API token as the live
// request. It does not read prompts or bypass billing, and never changes quotas.
func RelayCancel(c *gin.Context) {
	id := requesttrace.SafeID(c.Param("request_id"))
	if id == "" || c.GetInt("id") == 0 || c.GetInt("token_id") == 0 {
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": "invalid_cancel_request"})
		return
	}
	activeRelays.Lock()
	defer activeRelays.Unlock()
	entry := activeRelays.entries[relayOwnerKey(c, id)]
	if entry == nil || entry.ctx.Err() != nil {
		c.JSON(http.StatusConflict, gin.H{"error": "request_not_active_on_this_instance"})
		return
	}
	entry.trace.Event("explicit_cancel_received", map[string]any{"evidence": "same_authenticated_user_and_token_cancel_api", "cancel_receipt_request_id": c.GetString(common.RequestIdKey)})
	entry.cancel(requesttrace.UserCancel)
	c.JSON(http.StatusAccepted, gin.H{"accepted": true})
}

type relayDiagnosticWriter struct {
	gin.ResponseWriter
	mu                              sync.Mutex
	start                           time.Time
	attempted, written, first, last int64
	failed                          bool
}

func (w *relayDiagnosticWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	n, err := w.ResponseWriter.Write(p)
	w.attempted += int64(len(p))
	w.written += int64(n)
	if n > 0 {
		now := time.Since(w.start).Milliseconds()
		if w.written == int64(n) {
			w.first = now
		}
		w.last = now
	}
	if err != nil || n != len(p) {
		w.failed = true
	}
	return n, err
}
func (w *relayDiagnosticWriter) WriteString(s string) (int, error) { return w.Write([]byte(s)) }
func (w *relayDiagnosticWriter) Unwrap() http.ResponseWriter       { return w.ResponseWriter }
