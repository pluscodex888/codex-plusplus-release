// Package logging provides Gin middleware for HTTP request logging and panic recovery.
// It integrates Gin web framework with logrus for structured logging of HTTP requests,
// responses, and error handling with panic recovery capabilities.
package logging

import (
	"errors"
	"fmt"
	"net/http"
	"runtime/debug"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/requesttrace"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/util"
	log "github.com/sirupsen/logrus"
)

// aiAPIPrefixes defines path prefixes for AI API requests that should have request ID tracking.
var aiAPIPrefixes = []string{
	"/v1/chat/completions",
	"/v1/completions",
	"/v1/images",
	"/v1/videos",
	"/v1/messages",
	"/v1/responses",
	"/v1/server-assistant/responses",
	"/v1/server-assistant/chat/completions",
	"/v1/glm-gateway/chat/completions",
	"/v1/glm-gateway/responses",
	"/openai/v1/videos",
	"/v1beta/models/",
	"/backend-api/codex/",
}

const (
	skipGinLogKey  = "__gin_skip_request_logging__"
	creditsUsedKey = "__antigravity_credits_used__"
)

// GinLogrusLogger returns a Gin middleware handler that logs HTTP requests and responses
// using logrus. It captures request details including method, path, status code, latency,
// client IP, and any error messages. Request IDs cover AI API requests and the
// model-shaped POST paths inspected by error-regression diagnostics.
//
// Output format (AI API): [2025-12-23 20:14:10] [info ] | a1b2c3d4 | 200 |       23.559s | ...
// Output format (others): [2025-12-23 20:14:10] [info ] | -------- | 200 |       23.559s | ...
//
// Returns:
//   - gin.HandlerFunc: A middleware handler for request logging
func GinLogrusLogger() gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		path := c.Request.URL.Path
		raw := util.MaskSensitiveQuery(c.Request.URL.RawQuery)

		// Include captured model-shaped POSTs even when their prefix has no route.
		// Otherwise their error archives cannot be correlated with this access log.
		var requestID string
		if isAIAPIPath(path) || requesttrace.IsModelPost(c.Request.Method, path) {
			requestID = strings.TrimSpace(c.GetHeader("X-Request-ID"))
			if len(requestID) < 8 || len(requestID) > 128 {
				requestID = GenerateRequestID()
			}
			SetGinRequestID(c, requestID)
			ctx := WithRequestID(c.Request.Context(), requestID)
			ctx, stopTrace := requesttrace.Start(ctx, requestID, "cli", c.GetHeader(requesttrace.AttemptHeader), func(b []byte) { log.Info(string(b)) })
			defer func() {
				panicValue := recover()
				stopTrace()
				reason := requesttrace.Reason(ctx, ctx.Err())
				if panicValue != nil {
					reason = "handler_panic"
				}
				requesttrace.Get(ctx).Event("handler_end", map[string]any{"reason": reason, "http_status": c.Writer.Status()})
				if panicValue != nil {
					panic(panicValue)
				}
			}()
			if sessionID := strings.TrimSpace(c.GetHeader("X-Answer-Session-ID")); len(sessionID) >= 8 && len(sessionID) <= 128 {
				ctx = WithAnswerSessionID(ctx, sessionID)
			}
			if email := trustedRegisteredEmail(c); email != "" {
				ctx = WithRegisteredEmail(ctx, email)
			}
			c.Request = c.Request.WithContext(ctx)
		}

		c.Next()

		if shouldSkipGinRequestLogging(c) {
			return
		}

		if raw != "" {
			path = path + "?" + raw
		}

		latency := time.Since(start)
		if latency > time.Minute {
			latency = latency.Truncate(time.Second)
		} else {
			latency = latency.Truncate(time.Millisecond)
		}

		statusCode := c.Writer.Status()
		clientIP := c.ClientIP()
		method := c.Request.Method
		errorMessage := c.Errors.ByType(gin.ErrorTypePrivate).String()

		if requestID == "" {
			requestID = "--------"
		}
		logLine := fmt.Sprintf("%3d | %13v | %15s | %-7s \"%s\"", statusCode, latency, clientIP, method, path)
		if creditsUsed(c) {
			logLine += " [credits]"
		}
		if errorMessage != "" {
			logLine = logLine + " | " + errorMessage
		}

		entry := log.WithField("request_id", requestID)

		switch {
		case statusCode >= http.StatusInternalServerError:
			entry.Error(logLine)
		case statusCode >= http.StatusBadRequest:
			entry.Warn(logLine)
		default:
			entry.Info(logLine)
		}
	}
}

func trustedRegisteredEmail(c *gin.Context) string {
	if c == nil {
		return ""
	}
	// These headers are set by the internal Answer gateway. Do not infer the
	// registration identity from an upstream card/account email.
	for _, name := range []string{"X-Answer-Registered-Email", "X-Answer-User-Email", "X-Answer-Email"} {
		email := strings.TrimSpace(c.GetHeader(name))
		if len(email) >= 3 && len(email) <= 320 && strings.Contains(email, "@") && !strings.ContainsAny(email, "\r\n") {
			return email
		}
	}
	return ""
}

// isAIAPIPath checks if the given path is an AI API endpoint that should have request ID tracking.
func isAIAPIPath(path string) bool {
	for _, prefix := range aiAPIPrefixes {
		if strings.HasPrefix(path, prefix) {
			return true
		}
	}
	return false
}

// GinLogrusRecovery returns a Gin middleware handler that recovers from panics and logs
// them using logrus. When a panic occurs, it captures the panic value, stack trace,
// and request path, then returns a 500 Internal Server Error response to the client.
//
// Returns:
//   - gin.HandlerFunc: A middleware handler for panic recovery
func GinLogrusRecovery() gin.HandlerFunc {
	return gin.CustomRecovery(func(c *gin.Context, recovered interface{}) {
		if err, ok := recovered.(error); ok && errors.Is(err, http.ErrAbortHandler) {
			// Let net/http handle ErrAbortHandler so the connection is aborted without noisy stack logs.
			panic(http.ErrAbortHandler)
		}

		log.WithFields(log.Fields{
			"panic": recovered,
			"stack": string(debug.Stack()),
			"path":  c.Request.URL.Path,
		}).Error("recovered from panic")

		c.AbortWithStatus(http.StatusInternalServerError)
	})
}

// SkipGinRequestLogging marks the provided Gin context so that GinLogrusLogger
// will skip emitting a log line for the associated request.
func SkipGinRequestLogging(c *gin.Context) {
	if c == nil {
		return
	}
	c.Set(skipGinLogKey, true)
}

func shouldSkipGinRequestLogging(c *gin.Context) bool {
	if c == nil {
		return false
	}
	val, exists := c.Get(skipGinLogKey)
	if !exists {
		return false
	}
	flag, ok := val.(bool)
	return ok && flag
}

func creditsUsed(c *gin.Context) bool {
	if c == nil {
		return false
	}
	val, exists := c.Get(creditsUsedKey)
	if !exists {
		return false
	}
	flag, ok := val.(bool)
	return ok && flag
}
