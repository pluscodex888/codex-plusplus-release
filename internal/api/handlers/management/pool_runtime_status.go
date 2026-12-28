package management

import (
	"errors"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/poolrouting"
)

type poolRuntimeReader interface {
	PoolHealth() *poolrouting.Health
	PoolStatistics() *poolrouting.Statistics
}

func (h *Handler) poolRuntimeReader() poolRuntimeReader {
	h.mu.Lock()
	manager := h.authManager
	h.mu.Unlock()
	if manager == nil {
		return nil
	}
	reader, _ := any(manager).(poolRuntimeReader)
	return reader
}

// GetPoolRuntimeHealth exposes operational counters only. Its management route
// must retain the existing management authentication middleware.
func (h *Handler) GetPoolRuntimeHealth(c *gin.Context) {
	h.getPoolRuntimeHealth(c, h.poolRuntimeReader())
}

func (h *Handler) getPoolRuntimeHealth(c *gin.Context, runtime poolRuntimeReader) {
	var health *poolrouting.Health
	if runtime != nil {
		health = runtime.PoolHealth()
	}
	if health == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"state": "not_ready", "ready": false, "error": "pool_health_not_ready"})
		return
	}
	h.mu.Lock()
	cfg, manager := h.cfg.CloneForRuntime(), h.authManager
	path := h.configFilePath
	h.mu.Unlock()
	if cfg == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"state": "not_ready", "ready": false, "error": "configuration_unavailable"})
		return
	}
	catalog := h.poolCatalog(cfg, manager, time.Now())
	c.JSON(http.StatusOK, gin.H{"state": "available", "ready": true, "revision": poolConfigRevision(cfg, path),
		"catalog_revision": catalog.Revision, "health": health.View()})
}

// RestorePoolRuntimeHealth changes health cooldown only. It never enables a
// manually disabled provider or rewrites a protected fallback association.
func (h *Handler) RestorePoolRuntimeHealth(c *gin.Context) {
	h.restorePoolRuntimeHealth(c, h.poolRuntimeReader())
}

func (h *Handler) restorePoolRuntimeHealth(c *gin.Context, runtime poolRuntimeReader) {
	var body struct {
		ProviderID      string `json:"provider_id"`
		Revision        string `json:"revision"`
		CatalogRevision string `json:"catalog_revision"`
	}
	if err := decodePoolRoutingBody(c, &body); err != nil || body.ProviderID == "" || body.Revision == "" || body.CatalogRevision == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid_pool_health_restore_request"})
		return
	}
	var health *poolrouting.Health
	if runtime != nil {
		health = runtime.PoolHealth()
	}
	if health == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"state": "not_ready", "ready": false, "error": "pool_health_not_ready"})
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.cfg == nil || h.cfg.PoolRouting == nil {
		c.JSON(http.StatusConflict, gin.H{"error": "pool_routing_not_initialized"})
		return
	}
	if body.Revision != poolConfigRevision(h.cfg, h.configFilePath) {
		c.JSON(http.StatusConflict, gin.H{"error": "pool_config_revision_conflict"})
		return
	}
	catalog := h.poolCatalog(h.cfg, h.authManager, time.Now())
	if body.CatalogRevision != catalog.Revision {
		c.JSON(http.StatusConflict, gin.H{"error": "pool_catalog_revision_conflict"})
		return
	}
	known := false
	for _, provider := range catalog.Providers {
		known = known || provider.ID == body.ProviderID
	}
	if !known {
		c.JSON(http.StatusNotFound, gin.H{"error": "pool_provider_not_found"})
		return
	}
	if _, exists := health.View().Providers[body.ProviderID]; !exists {
		c.JSON(http.StatusConflict, gin.H{"error": "pool_runtime_revision_changed"})
		return
	}
	if health.CatalogRevision() != catalog.Revision {
		c.JSON(http.StatusConflict, gin.H{"error": "pool_runtime_revision_changed"})
		return
	}
	if err := health.RestoreForCatalog(body.ProviderID, catalog.Revision); err != nil {
		if errors.Is(err, poolrouting.ErrHealthCatalogChanged) {
			c.JSON(http.StatusConflict, gin.H{"error": "pool_runtime_revision_changed"})
			return
		}
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "pool_health_restore_failed"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"state": "available", "ready": true, "revision": body.Revision, "catalog_revision": catalog.Revision, "health": health.View()})
}

func (h *Handler) GetPoolRuntimeStatistics(c *gin.Context) {
	h.getPoolRuntimeStatistics(c, h.poolRuntimeReader())
}

func (h *Handler) getPoolRuntimeStatistics(c *gin.Context, runtime poolRuntimeReader) {
	window := time.Hour
	switch c.DefaultQuery("window", "1h") {
	case "10m":
		window = 10 * time.Minute
	case "1h":
	case "24h":
		window = 24 * time.Hour
	default:
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid_pool_statistics_window"})
		return
	}
	var statistics *poolrouting.Statistics
	if runtime != nil {
		statistics = runtime.PoolStatistics()
	}
	if statistics == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"state": "not_ready", "ready": false, "error": "pool_statistics_not_ready"})
		return
	}
	view := statistics.View(time.Now(), window, c.Query("requested_model"), c.Query("actual_model"), c.Query("provider_id"))
	// Unknown executor errors may contain credentials or user payloads. Keep
	// correlation and outcome here; raw diagnostic evidence remains server-side.
	for i := range view.Events {
		view.Events[i].Reason = poolPublicRuntimeReason(view.Events[i].Reason)
		view.Events[i].BypassReason = poolPublicRuntimeReason(view.Events[i].BypassReason)
	}
	c.JSON(http.StatusOK, gin.H{"state": "available", "ready": true, "statistics": view})
}

func poolPublicRuntimeReason(reason string) string {
	switch reason {
	case "", "ordered_fallback_disabled", "channel_unavailable", "evidence_expired", "admission_unverified",
		"cross_pool_disabled", "cross_pool_permission_unverified", "request_canceled", "timed_request", "timed_entitlement_invalid",
		"routing_identity_unverified", "owned_assignment_unverified", "owned_snapshot_unavailable", "owned_card_missing", "owned_card_unavailable",
		"owned_source_required", "owned_provider_changed", "owned_pool_changed", "evaluation_card", "timed_card", "scheduling_locked",
		"owned_model_unverified", "owned_binding_changed", "owned_binding_snapshot_unavailable", "owned_binding_policy_unverified",
		"owned_binding_revision_unavailable", "owned_binding_revision_changed":
		return reason
	default:
		return "details_available_in_server_log"
	}
}
