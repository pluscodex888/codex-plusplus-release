package controller

import (
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

func GetImageDeliveryProfile(c *gin.Context) {
	publicBaseURL := strings.TrimRight(strings.TrimSpace(os.Getenv("IMAGE_DELIVERY_PUBLIC_BASE_URL")), "/")
	domainRevision, _ := strconv.ParseUint(strings.TrimSpace(os.Getenv("IMAGE_DELIVERY_DOMAIN_REVISION")), 10, 64)
	enabled := parseImageDeliveryEnabled(os.Getenv("IMAGE_DELIVERY_ENABLED")) && validImageDeliveryPublicBaseURL(publicBaseURL) && domainRevision > 0
	if !enabled {
		publicBaseURL = ""
		domainRevision = 0
	}

	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{
		"enabled":                  enabled,
		"protocol":                 "asset-id-v1",
		"supported_delivery_modes": []string{"inline_b64", "direct_url", "cdn_asset"},
		"public_base_url":          publicBaseURL,
		"domain_revision":          domainRevision,
		"asset_ttl_seconds":        86400,
		"max_parallel_ranges":      4,
		"profile_expires_at_ms":    time.Now().Add(5 * time.Minute).UnixMilli(),
	})
}

func parseImageDeliveryEnabled(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "1", "true", "yes", "on", "enabled":
		return true
	default:
		return false
	}
}

func validImageDeliveryPublicBaseURL(value string) bool {
	parsed, err := url.Parse(value)
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return false
	}
	return parsed.Path == "" && parsed.Port() == "" && net.ParseIP(parsed.Hostname()) == nil && strings.Contains(parsed.Hostname(), ".")
}
