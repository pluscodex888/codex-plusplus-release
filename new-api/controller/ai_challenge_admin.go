package controller

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
)

func AIChallengeAdministration(c *gin.Context) {
	operation := "read"
	if strings.HasSuffix(c.FullPath(), "/history") {
		operation = "history"
	}
	var change *service.AIChallengeChange
	if c.Request.Method == http.MethodPost {
		if !aiChallengeSameOrigin(c) {
			c.JSON(403, gin.H{"success": false, "message": "Untrusted request origin"})
			return
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16384)
		raw, err := io.ReadAll(c.Request.Body)
		change = &service.AIChallengeChange{}
		if err != nil || common.DecodeJsonStrict(raw, change) != nil {
			c.JSON(400, gin.H{"success": false, "message": "Invalid configuration request"})
			return
		}
		operation = "write"
	}
	status, body, err := service.AIChallengeAdmin(c.Request.Context(), operation, c.GetInt("id"), change)
	c.Header("Cache-Control", "no-store")
	if err != nil {
		c.JSON(503, gin.H{"success": false, "message": err.Error()})
		return
	}
	c.Data(status, "application/json; charset=utf-8", body)
}

func aiChallengeSameOrigin(c *gin.Context) bool {
	if c.GetHeader("X-Requested-With") != "XMLHttpRequest" || c.GetHeader("Sec-Fetch-Site") == "cross-site" {
		return false
	}
	origin := c.GetHeader("Origin")
	if origin == "" {
		return c.GetHeader("Authorization") != ""
	}
	parsed, err := url.Parse(origin)
	if err != nil || parsed.Host == "" || parsed.User != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Path != "" || parsed.RawQuery != "" || parsed.Fragment != "" {
		return false
	}
	if parsed.Host == c.Request.Host {
		return true
	}
	for _, allowed := range strings.Split(os.Getenv("AI_CHALLENGE_ADMIN_ORIGINS"), ",") {
		if origin == strings.TrimSpace(allowed) {
			return true
		}
	}
	return false
}
