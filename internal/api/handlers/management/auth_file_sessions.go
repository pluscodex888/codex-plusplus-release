package management

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	coreauth "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/auth"
	log "github.com/sirupsen/logrus"
)

func (h *Handler) GetSessionBindings(c *gin.Context) {
	if h == nil || h.authManager == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "scheduler unavailable"})
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
	defer cancel()
	started := time.Now()
	snapshot, err := h.authManager.SessionBindings(ctx)
	if err != nil {
		log.WithError(err).WithFields(log.Fields{"event": "session_bindings_unavailable", "elapsed_ms": time.Since(started).Milliseconds()}).Warn("binding snapshot unavailable")
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "binding snapshot unavailable"})
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, snapshot)
}

func (h *Handler) GetAuthFileSessions(c *gin.Context) {
	if h == nil || h.authManager == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "core auth manager unavailable"})
		return
	}
	name := strings.TrimSpace(c.Query("name"))
	if name == "" {
		name = strings.TrimSpace(c.Param("card_id"))
	}
	if name == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "name is required"})
		return
	}
	target := h.authManagerByName(name)
	if target == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "auth file not found"})
		return
	}
	status, _ := h.authManager.CardAdmissionStatus(target.ID)
	if status.Error != "" {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": status.Error})
		return
	}
	now := time.Now().UTC()
	var earliest, latest time.Time
	items := make([]gin.H, 0, len(status.Leases))
	for _, lease := range status.Leases {
		requestState := "idle"
		if lease.InFlight > 0 {
			requestState = "in_flight"
		}
		if lease.Streaming {
			requestState = "streaming"
		}
		if lease.IdleRemainingSeconds == 0 && lease.InFlight == 0 {
			requestState = "waiting_release"
		}
		if earliest.IsZero() || lease.BoundAt.Before(earliest) {
			earliest = lease.BoundAt
		}
		if latest.IsZero() || lease.LastRequestAt.After(latest) {
			latest = lease.LastRequestAt
		}
		items = append(items, gin.H{
			"session_id": lease.SessionID, "user_id": lease.UserID, "user_email": lease.UserEmail,
			"user_level": lease.UserLevel, "channel": lease.Channel, "bound_at": lease.BoundAt,
			"duration_seconds": int64(now.Sub(lease.BoundAt).Seconds()), "last_request_at": lease.LastRequestAt,
			"request_count": lease.RequestCount, "status": requestState,
			"lease_version": lease.Version, "admission_kind": lease.Kind, "in_flight": lease.InFlight,
			"idle_remaining_seconds": lease.IdleRemainingSeconds,
		})
	}
	c.Header("Cache-Control", "no-store")
	log.WithFields(log.Fields{"event": "card_sessions_viewed", "operator": c.GetString("answer_user_id"), "card_id": target.ID, "returned_count": len(items), "at": now}).Info("card sessions queried")
	remaining := status.HourlyLimit - status.HourlyUsed
	if remaining < 0 {
		remaining = 0
	}
	concurrentRemaining := status.ConcurrentLimit - len(status.Leases)
	if concurrentRemaining < 0 {
		concurrentRemaining = 0
	}
	c.JSON(http.StatusOK, gin.H{
		"card_id": target.ID, "name": target.FileName, "channel": coreauth.RoutingChannelForAuth(target),
		"scheduling_level": coreauth.RoutingChannelForAuth(target), "active_count": len(items), "capacity": status.ConcurrentLimit,
		"server_time": now, "lease_version": status.Version, "earliest_bound_at": earliest, "last_request_at": latest,
		"at_capacity": status.ConcurrentLimit > 0 && len(items) >= status.ConcurrentLimit, "over_capacity": status.ConcurrentLimit > 0 && len(items) > status.ConcurrentLimit,
		"policy_version": status.PolicyVersion, "active_sessions": len(items), "max_concurrent_sessions": status.ConcurrentLimit,
		"base_concurrent_sessions": status.BaseConcurrentLimit, "returning_reserved_sessions": status.ReturningReservedSlots,
		"concurrent_remaining": concurrentRemaining, "new_sessions_last_hour": status.HourlyUsed,
		"new_session_hourly_limit": status.HourlyLimit, "new_session_hourly_remaining": remaining,
		"next_new_session_slot_at": status.NextNewSessionSlotAt, "sessions": items,
	})
}

// ClearAuthFileSessions releases all durable and process-local bindings for a
// single card. It deliberately does not disable or delete the card.
func (h *Handler) ClearAuthFileSessions(c *gin.Context) {
	if h == nil || h.authManager == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "core auth manager unavailable"})
		return
	}
	name := strings.TrimSpace(c.Query("name"))
	if name == "" {
		name = strings.TrimSpace(c.Param("card_id"))
	}
	if name == "" {
		var request struct {
			Name string `json:"name"`
		}
		if err := c.ShouldBindJSON(&request); err == nil {
			name = strings.TrimSpace(request.Name)
		}
	}
	if name == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "name is required"})
		return
	}
	target := h.authManagerByName(name)
	if target == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "auth file not found"})
		return
	}
	released, removed, err := h.authManager.ClearCardSessionBindings(target.ID)
	if err != nil {
		if err.Error() == "auth not found" {
			c.JSON(http.StatusNotFound, gin.H{"error": "auth file not found"})
			return
		}
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": err.Error()})
		return
	}
	log.WithFields(log.Fields{
		"event":                     "card_sessions_cleared",
		"operator":                  c.GetString("answer_user_id"),
		"card_id":                   target.ID,
		"released_leases":           released,
		"removed_affinity_bindings": removed,
	}).Info("card session bindings cleared")
	c.JSON(http.StatusOK, gin.H{
		"status":                    "ok",
		"card_id":                   target.ID,
		"name":                      target.FileName,
		"released_leases":           released,
		"removed_affinity_bindings": removed,
	})
}

func (h *Handler) authManagerByName(name string) *coreauth.Auth {
	if h == nil || h.authManager == nil {
		return nil
	}
	if target, ok := h.authManager.GetByID(name); ok {
		return target
	}
	for _, auth := range h.authManager.List() {
		if auth != nil && (auth.FileName == name || auth.Index == name) {
			return auth
		}
	}
	return nil
}
