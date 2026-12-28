package api

import (
	"bytes"
	"errors"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/poolrouting"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/summarywire"
	"github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/auth"
)

// Ordinary model traffic never reads bodies or acquires this gate. API-key
// authentication still runs first; a client API key alone cannot fund a job.
func (s *Server) contextSummaryMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		token := c.GetHeader(summarywire.RequestHeader)
		if token == "" {
			c.Next()
			return
		}
		if c.GetHeader(poolrouting.RequestHeader) != "" || c.Request.URL.RawQuery != "" {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": gin.H{"code": "context_summary_capability_conflict"}})
			return
		}
		s.summaryGateOnce.Do(func() { s.summaryGate, s.summaryGateErr = summarywire.OpenFromEnvironment() })
		if s.summaryGateErr != nil || s.summaryGate == nil {
			c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"code": "context_summary_capability_unavailable"}})
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, summarywire.MaxBodyBytes))
		if err != nil {
			c.AbortWithStatusJSON(http.StatusRequestEntityTooLarge, gin.H{"error": gin.H{"code": "context_summary_body_invalid"}})
			return
		}
		ctx, err := auth.VerifyContextSummaryIngress(c.Request.Context(), s.summaryGate, token, c.Request.Method, c.Request.URL.Path, body)
		if err != nil {
			status := http.StatusForbidden
			if errors.Is(err, summarywire.ErrReplay) {
				status = http.StatusConflict
			}
			c.AbortWithStatusJSON(status, gin.H{"error": gin.H{"code": "context_summary_capability_rejected"}})
			return
		}
		c.Request.Body = io.NopCloser(bytes.NewReader(body))
		c.Request = c.Request.WithContext(ctx)
		c.Request.Header.Del(summarywire.RequestHeader)
		c.Next()
	}
}
