package controller

import (
	"net/http"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

func GameEntries(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	if c.GetInt("id") <= 0 {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false})
		return
	}
	visibility, err := model.GetGameEntryVisibility(c.Request.Context(), c.GetInt("id"), time.Now())
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "Game entries are temporarily unavailable"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": visibility})
}
