package controller

import (
	"net/http"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
)

const relayPingProtocol = "aiopentool-relay-ping.v1"

func RelayPing(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Header("X-Relay-Ping", "pong")
	c.Header("X-Relay-Ping-Protocol", relayPingProtocol)

	if c.Request.Method == http.MethodHead {
		c.Status(http.StatusOK)
		return
	}

	resp := gin.H{
		"object":        "relay.ping",
		"status":        "ok",
		"message":       "pong",
		"protocol":      relayPingProtocol,
		"server_time":   time.Now().UTC().Format(time.RFC3339Nano),
		"timestamp":     common.GetTimestamp(),
		"upstream":      "not_checked",
		"authenticated": c.GetInt("id") > 0 || c.GetInt("token_id") > 0,
	}

	if tokenID := c.GetInt("token_id"); tokenID > 0 {
		resp["token_id"] = tokenID
		resp["user_id"] = c.GetInt("id")
		resp["token_available"], resp["token_unavailable_reason"] = relayPingTokenAvailability(c, common.GetTimestamp())
	}

	c.JSON(http.StatusOK, resp)
}

func relayPingTokenAvailability(c *gin.Context, now int64) (bool, string) {
	status, ok := c.Get("token_status")
	if ok && status != common.TokenStatusEnabled {
		return false, "token_status_unavailable"
	}
	expiredTime, ok := c.Get("token_expired_time")
	if ok {
		if v, ok := expiredTime.(int64); ok && v != -1 && v <= now {
			return false, "token_expired"
		}
	}
	unlimitedQuota := c.GetBool("token_unlimited_quota")
	if unlimitedQuota {
		return true, ""
	}
	quota, ok := c.Get("token_quota")
	if !ok {
		return true, ""
	}
	if v, ok := quota.(int); ok && v <= 0 {
		return false, "quota_exhausted"
	}
	return true, ""
}
