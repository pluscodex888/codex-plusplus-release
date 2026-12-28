package management

import (
	"github.com/gin-gonic/gin"
	coreauth "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/auth"
)

func (h *Handler) PatchTimedPool(c *gin.Context) {
	var request struct {
		ID            string `json:"id"`
		Enabled       *bool  `json:"enabled"`
		ShareOrdinary *bool  `json:"share_ordinary"`
	}
	if c.ShouldBindJSON(&request) != nil || request.ID == "" || (request.Enabled == nil && request.ShareOrdinary == nil) {
		c.JSON(400, gin.H{"error": "id and enabled or share_ordinary required"})
		return
	}
	if h.authManager == nil {
		c.JSON(503, gin.H{"error": "auth manager unavailable"})
		return
	}
	if err := h.authManager.ConfigureTimedPoolSharing(c.Request.Context(), request.ID, request.Enabled, request.ShareOrdinary); err != nil {
		c.JSON(409, gin.H{"error": err.Error()})
		return
	}
	current, _ := h.authManager.GetByID(request.ID)
	c.JSON(200, gin.H{"status": "ok", "timed_pool": coreauth.TimedPoolMember(current), "timed_pool_share_ordinary": coreauth.TimedPoolShareOrdinary(current)})
}
