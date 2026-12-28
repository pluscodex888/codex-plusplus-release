package management

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/imageasset"
)

type imageDeliveryPatch struct {
	CDNDownloadEnabled *bool   `json:"cdnDownloadEnabled"`
	PublicBaseURL      *string `json:"publicBaseUrl"`
}

func (h *Handler) GetImageDelivery(c *gin.Context) {
	status, err := imageasset.GetControlStatus()
	if err != nil {
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": err.Error(), "code": "image_delivery_prerequisites_incomplete"})
		return
	}
	c.JSON(http.StatusOK, status)
}

func (h *Handler) PatchImageDelivery(c *gin.Context) {
	decoder := json.NewDecoder(c.Request.Body)
	decoder.DisallowUnknownFields()
	var patch imageDeliveryPatch
	if decoder.Decode(&patch) != nil || (patch.CDNDownloadEnabled == nil && patch.PublicBaseURL == nil) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "cdnDownloadEnabled or publicBaseUrl is required", "code": "invalid_image_delivery_request"})
		return
	}
	status, err := imageasset.UpdateControl(patch.CDNDownloadEnabled, patch.PublicBaseURL, time.Now())
	if err != nil {
		if errors.Is(err, imageasset.ErrDomainChangeBlocked) {
			c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "image_delivery_domain_change_blocked"})
			return
		}
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": err.Error(), "code": "image_delivery_prerequisites_incomplete"})
		return
	}
	c.JSON(http.StatusOK, status)
}

func (h *Handler) GetImageDeliveryStats(c *gin.Context) {
	now := time.Now()
	toMS := parseImageDeliveryTime(c.Query("to_ms"), now.UnixMilli())
	fromMS := parseImageDeliveryTime(c.Query("from_ms"), toMS-24*time.Hour.Milliseconds())
	if fromMS >= toMS || toMS-fromMS > 90*24*time.Hour.Milliseconds() {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid statistics time range", "code": "invalid_image_delivery_time_range"})
		return
	}
	config, err := imageasset.LoadConfigFromEnv()
	if err != nil || config.StorageDir == "" {
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": "image delivery is not configured", "code": "image_delivery_prerequisites_incomplete"})
		return
	}
	stats, err := imageasset.CollectStats(config, time.UnixMilli(fromMS), time.UnixMilli(toMS), now)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to collect image delivery statistics", "code": "image_delivery_stats_failed"})
		return
	}
	c.JSON(http.StatusOK, stats)
}

func parseImageDeliveryTime(raw string, fallback int64) int64 {
	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || value <= 0 {
		return fallback
	}
	return value
}
