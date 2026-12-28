package controller

import (
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

const poolPriceCatalogMaxBody = 256 << 10

// PostPoolPriceCatalog is a read-only service integration, deliberately separate
// from ordinary user API keys and administrator sessions. Unconfigured is off.
func PostPoolPriceCatalog(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	secret := os.Getenv("POOL_ROUTING_CATALOG_KEY")
	if strings.TrimSpace(secret) == "" {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "code": "pool_price_catalog_disabled"})
		return
	}
	parts := strings.Fields(c.GetHeader("Authorization"))
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "code": "pool_price_catalog_unauthorized"})
		return
	}
	expected, supplied := sha256.Sum256([]byte(secret)), sha256.Sum256([]byte(parts[1]))
	if subtle.ConstantTimeCompare(expected[:], supplied[:]) != 1 {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "code": "pool_price_catalog_unauthorized"})
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, poolPriceCatalogMaxBody)
	body, err := io.ReadAll(c.Request.Body)
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			c.JSON(http.StatusRequestEntityTooLarge, gin.H{"success": false, "code": "pool_price_catalog_request_too_large"})
		} else {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "code": "pool_price_catalog_invalid_request"})
		}
		return
	}
	var request struct {
		Models []string `json:"models"`
	}
	if err := common.DecodeJsonStrict(body, &request); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "code": "pool_price_catalog_invalid_request"})
		return
	}
	snapshot, err := service.GetPoolPriceCatalog(request.Models, time.Now())
	if err != nil {
		if errors.Is(err, service.ErrPoolPriceCatalogModels) {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "code": "pool_price_catalog_invalid_models"})
		} else {
			c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "code": "pool_price_catalog_unavailable"})
		}
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": snapshot})
}
