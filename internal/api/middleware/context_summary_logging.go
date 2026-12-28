package middleware

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/logging"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/summarywire"
)

// This check grants no capability. The route still authenticates and verifies
// the assertion. Even rejected assertions must not put possible summary source
// text or credentials into the ordinary full-body request log.
func logContextSummaryMetadataOnly(c *gin.Context, logger logging.RequestLogger) bool {
	isSummary := c.Request.Method == http.MethodPost && c.Request.URL.Path == "/v1/responses" && c.GetHeader(summarywire.RequestHeader) != ""
	isEnvelope := c.Request.URL.Path == "/v1/server-assistant/responses" || c.Request.URL.Path == "/v1/server-assistant/chat/completions"
	// Native compact contains recoverable source and private checkpoints even
	// without a portable-history sidecar. Protect both registered HTTP aliases.
	isCompact := c.Request.Method == http.MethodPost && (c.Request.URL.Path == "/v1/responses/compact" || c.Request.URL.Path == "/backend-api/codex/responses/compact")
	if !isSummary && !isEnvelope && !isCompact {
		return false
	}
	started := time.Now()
	requestID := logging.GetGinRequestID(c)
	c.Next()
	_ = logger.LogRequest(c.Request.URL.Path, c.Request.Method, map[string][]string{"X-Internal-Request": {"metadata-only"}}, nil, c.Writer.Status(), nil, nil, nil, nil, nil, nil, nil, requestID, started, time.Now())
	return true
}
