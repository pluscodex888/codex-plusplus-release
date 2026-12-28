package service

import (
	"fmt"
	"net/http"

	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

// CanFailoverGLMChannel only retries unavailable providers before any output.
// Model identity/history and the downstream request stay unchanged.
func CanFailoverGLMChannel(c *gin.Context, err *types.NewAPIError) bool {
	if c == nil || err == nil || c.GetInt("glm_channel_attempt_limit") <= len(c.GetStringSlice("use_channel")) {
		return false
	}
	if _, specific := c.Get("specific_channel_id"); specific {
		return false
	}
	if ShouldSkipRetryAfterChannelAffinityFailure(c) {
		return false
	}
	if types.IsSkipRetryError(err) || types.IsNonRetryablePolicyCode(fmt.Sprint(err.ToOpenAIError().Code)) || IsCyberPolicyAPIError(err) {
		return false
	}
	if c.GetBool("glm_upstream_response_forwarded") || c.Writer != nil && c.Writer.Written() || c.Request != nil && c.Request.Context().Err() != nil {
		return false
	}
	switch err.StatusCode {
	case http.StatusTooManyRequests, http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	}
	return false
}
