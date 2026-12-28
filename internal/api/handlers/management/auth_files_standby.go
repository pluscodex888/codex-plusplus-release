package management

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

// PatchAuthFileStandby uses immutable IDs rather than ambiguous file names.
func (h *Handler) PatchAuthFileStandby(c *gin.Context) {
	if h.authManager == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "core auth manager unavailable"})
		return
	}
	var req struct {
		ID        string `json:"id"`
		PrimaryID string `json:"primary_id"`
		Enabled   *bool  `json:"enabled"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || strings.TrimSpace(req.ID) == "" || req.Enabled == nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "id and enabled are required"})
		return
	}
	if err := h.authManager.ConfigureStandby(c.Request.Context(), req.ID, req.PrimaryID, *req.Enabled); err != nil {
		c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}
