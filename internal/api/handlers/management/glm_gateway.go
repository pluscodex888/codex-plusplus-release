package management

import (
	"github.com/gin-gonic/gin"
	"net/http"
	"time"
)

func (h *Handler) GetGLMGatewayStatistics(c *gin.Context) {
	window := c.DefaultQuery("window", "1h")
	durations := map[string]time.Duration{"10m": 10 * time.Minute, "1h": time.Hour, "24h": 24 * time.Hour}
	duration, ok := durations[window]
	if !ok {
		c.JSON(http.StatusBadRequest, gin.H{"error": "window must be 10m, 1h or 24h"})
		return
	}
	if h.authManager == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "auth manager unavailable"})
		return
	}
	c.JSON(http.StatusOK, h.authManager.GLMGatewayStatistics(duration))
}
