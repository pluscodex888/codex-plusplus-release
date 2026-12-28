package middleware

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/errorregression"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/levelwire"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/logging"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/redisqueue"
)

type privateAuditWriter struct {
	gin.ResponseWriter
	capture *relayEgressCapture
}

func (w *privateAuditWriter) Write(p []byte) (int, error) {
	n, err := w.ResponseWriter.Write(p)
	w.capture.write(p, n, err)
	return n, err
}
func (w *privateAuditWriter) WriteString(p string) (int, error) {
	n, err := w.ResponseWriter.WriteString(p)
	w.capture.write([]byte(p), n, err)
	return n, err
}

// Attach the private observer before any metadata-only logging early return.
// In particular, multipart is consumed only by its normal handler.
func beginPrivateAudit(c *gin.Context) func() {
	if !redisqueue.Enabled() {
		return func() {}
	}
	path := c.Request.URL.Path
	if !isPrivateAuditRoute(path) {
		return func() {}
	}
	if c.Request.Method != http.MethodPost {
		return func() {}
	}
	info, _ := captureRequestInfo(c, false)
	state := &logging.RelayAuditState{Ingress: &logging.PrivateAuditBody{}, IngressContentType: c.GetHeader("Content-Type"), IngressContentEncoding: c.GetHeader("Content-Encoding")}
	c.Request = c.Request.WithContext(logging.WithRelayAudit(c.Request.Context(), state))
	if c.Request.Body != nil {
		c.Request.Body = &logging.PrivateAuditReadCloser{ReadCloser: c.Request.Body, Capture: state.Ingress}
	}
	capture := &relayEgressCapture{}
	c.Writer = &privateAuditWriter{ResponseWriter: c.Writer, capture: capture}
	return func() { capture.publish(c.Request.Context(), info, c.Writer.Status()) }
}

func isPrivateAuditRoute(path string) bool {
	switch path {
	case "/v1/responses", "/v1/chat/completions", "/v1/completions", "/v1/server-assistant/responses", "/v1/server-assistant/chat/completions", "/v1/responses/compact", "/backend-api/codex/responses", "/backend-api/codex/responses/compact", "/v1/messages":
		return true
	}
	return strings.HasPrefix(path, "/v1/glm-gateway/") || (strings.HasPrefix(path, "/v1beta/models/") && (strings.HasSuffix(path, ":generateContent") || strings.HasSuffix(path, ":streamGenerateContent")))
}

// Authenticate already verifies these signed fields; unsigned request headers
// cannot assign another user's private archive. X-New-API-User-ID is not signed.
func BindVerifiedPrivateAuditIdentity(c *gin.Context) {
	if c == nil || !c.GetBool(levelwire.VerifiedContextKey) {
		return
	}
	id := strings.TrimSpace(c.GetHeader("X-Answer-User-ID"))
	if id == "" || len(id) > 64 || strings.Trim(id, "0123456789") != "" {
		return
	}
	answerID := strings.TrimSpace(c.GetHeader("X-Answer-External-User-ID"))
	if len(answerID) > 64 || strings.ContainsAny(answerID, "\r\n") {
		answerID = ""
	}
	email := strings.TrimSpace(c.GetHeader("X-Answer-Registered-Email"))
	if len(email) > 320 || strings.ContainsAny(email, "\r\n") {
		email = ""
	}
	c.Request = c.Request.WithContext(errorregression.WithRegisteredIdentity(
		c.Request.Context(), id, "new_api", answerID, email))
	session := ""
	for _, key := range []string{"Session_id", "Session-Id", "X-Session-ID"} {
		if value := strings.TrimSpace(c.GetHeader(key)); value != "" && len(value) <= 256 && !strings.ContainsAny(value, "\r\n") {
			session = value
			break
		}
	}
	logging.GetRelayAudit(c.Request.Context()).SetIdentity(id, answerID, email, session)
}
