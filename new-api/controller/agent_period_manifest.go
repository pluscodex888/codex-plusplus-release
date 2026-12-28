package controller

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func GetAgentPaymentPeriodManifest(c *gin.Context) {
	setAgentManifestSecurityHeaders(c)
	config, enabled, err := service.LoadAgentPeriodManifestConfig()
	if err != nil || !enabled || c.Request.URL.RawQuery != "" ||
		!service.VerifyAgentPeriodManifestRequest(c.Request, c.Request.URL.RequestURI(), config, time.Now().UTC()) {
		c.Status(http.StatusNotFound)
		return
	}
	manifest, err := model.GetAgentPaymentPeriodManifest(c.Param("manifest_id"))
	if err != nil {
		writeAgentPaymentManifestError(c, err)
		return
	}
	response, err := model.AgentPaymentPeriodManifestResponse(manifest)
	if err != nil {
		writeAgentPaymentManifestError(c, err)
		return
	}
	c.JSON(http.StatusOK, response)
}

func GetAgentPaymentPeriodManifestRows(c *gin.Context) {
	setAgentManifestSecurityHeaders(c)
	config, enabled, err := service.LoadAgentPeriodManifestConfig()
	if err != nil || !enabled ||
		!service.VerifyAgentPeriodManifestRequest(c.Request, c.Request.URL.RequestURI(), config, time.Now().UTC()) {
		c.Status(http.StatusNotFound)
		return
	}
	query := c.Request.URL.Query()
	if len(query) < 1 || len(query) > 2 || len(query["cursor"]) != 1 || len(query["page_size"]) > 1 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid_request"})
		return
	}
	rawCursor := query["cursor"][0]
	var cursor int64
	if rawCursor != "" {
		parsed, err := strconv.ParseInt(rawCursor, 10, 64)
		if err != nil || parsed < 0 || strconv.FormatInt(parsed, 10) != rawCursor {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid_request"})
			return
		}
		cursor = parsed
	}
	pageSize := model.AgentPaymentManifestDefaultPageSize
	if pageSize > config.MaxPageSize {
		pageSize = config.MaxPageSize
	}
	expectedQuery := "cursor=" + rawCursor
	if values, present := query["page_size"]; present {
		parsed, err := strconv.Atoi(values[0])
		if err != nil || parsed < 1 || parsed > config.MaxPageSize || strconv.Itoa(parsed) != values[0] {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid_request"})
			return
		}
		pageSize = parsed
		expectedQuery += "&page_size=" + values[0]
	}
	if c.Request.URL.RawQuery != expectedQuery {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid_request"})
		return
	}
	snapshotID := c.Param("manifest_id")
	if snapshotID != strings.TrimSpace(snapshotID) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid_request"})
		return
	}
	response, err := model.ListAgentPaymentPeriodManifestRows(snapshotID, cursor, pageSize)
	if err != nil {
		writeAgentPaymentManifestError(c, err)
		return
	}
	c.JSON(http.StatusOK, response)
}

func setAgentManifestSecurityHeaders(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Header("Pragma", "no-cache")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("X-Frame-Options", "DENY")
	c.Header("Referrer-Policy", "no-referrer")
}

func writeAgentPaymentManifestError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, model.ErrAgentPaymentManifestNotFound), errors.Is(err, gorm.ErrRecordNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": "not_found"})
	case errors.Is(err, model.ErrAgentPaymentManifestPage):
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid_request"})
	case errors.Is(err, model.ErrAgentPaymentPeriodConflict):
		c.JSON(http.StatusConflict, gin.H{"error": "manifest_conflict"})
	default:
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "temporarily_unavailable"})
	}
}
