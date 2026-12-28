package middleware

import (
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
)

// TeamBridgeReadGate keeps discovery opt-in and stops disabled requests before
// token lookup. It applies only to the dedicated read bridge routes.
func TeamBridgeReadGate() gin.HandlerFunc {
	return func(c *gin.Context) {
		if common.GetEnvOrDefaultBool("TEAM_BRIDGE_READ_ENABLED", false) {
			c.Next()
			return
		}
		requestID := c.GetString(common.RequestIdKey)
		if requestID == "" {
			requestID = common.NewRequestId()
			c.Set(common.RequestIdKey, requestID)
			c.Header(common.RequestIdKey, requestID)
		}
		c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{
			"error": gin.H{
				"code":       "team_bridge_disabled",
				"message":    "team read bridge is disabled",
				"request_id": requestID,
				"retryable":  false,
			},
		})
	}
}
