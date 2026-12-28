package handlers

import (
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

// An opted-in executor error carries the original protocol independently of its
// local scheduling classification. errors.As also handles stream bootstrap and
// diagnostic wrappers without using their synthesized Error() text as the body.
func writeGLMUpstreamHTTPError(c *gin.Context, err error) bool {
	var upstream interface {
		UpstreamHTTPResponse() (int, http.Header, []byte, bool)
	}
	if !errors.As(err, &upstream) {
		return false
	}
	status, headers, body, present := upstream.UpstreamHTTPResponse()
	if !present || status < http.StatusOK || status > 599 {
		return false
	}
	// This is a strict allowlist, not the configurable general header passthrough.
	// In particular, credentials, cookies, hop-by-hop fields, payload length and
	// content encoding cannot be smuggled through an original-error marker.
	for key, values := range FilterUpstreamHeaders(headers) {
		name := http.CanonicalHeaderKey(key)
		switch name {
		case "Content-Type", "Retry-After", "Request-Id", "X-Request-Id", "Correlation-Id", "X-Correlation-Id",
			"X-Ratelimit-Limit", "X-Ratelimit-Remaining", "X-Ratelimit-Reset",
			"X-Ratelimit-Limit-Requests", "X-Ratelimit-Remaining-Requests", "X-Ratelimit-Reset-Requests",
			"X-Ratelimit-Limit-Tokens", "X-Ratelimit-Remaining-Tokens", "X-Ratelimit-Reset-Tokens":
			c.Writer.Header().Del(name)
			for _, value := range values {
				if !strings.ContainsAny(value, "\r\n") {
					c.Writer.Header().Add(name, value)
				}
			}
		}
	}
	appendAPIResponse(c, body)
	c.Status(status)
	_, _ = c.Writer.Write(body)
	return true
}
