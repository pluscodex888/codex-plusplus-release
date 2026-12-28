package management

import (
	"errors"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/poolrouting"
)

// PreparePoolRuntime publishes the saved local configuration before the HTTP
// listener opens. It performs no discovery, model call or admission. A failed
// publication remains fail-closed while management stays available for repair.
func (h *Handler) PreparePoolRuntime() error {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	cfg, manager := h.cfg.CloneForRuntime(), h.authManager
	h.mu.Unlock()
	if cfg == nil || cfg.Home.Enabled || cfg.PoolExecution == nil || !cfg.PoolExecution.Enabled || cfg.PoolRouting == nil {
		return nil
	}
	if manager == nil {
		return errors.New("pool routing manager unavailable")
	}
	return manager.PublishPoolRouting(cfg, h.poolCatalog(cfg, manager, time.Now()))
}

// GetPoolRuntimeManifest publishes on the authenticated control plane. New API
// refreshes it in the background; request dispatch never calls this endpoint.
func (h *Handler) GetPoolRuntimeManifest(c *gin.Context) {
	h.mu.Lock()
	cfg, manager := h.cfg.CloneForRuntime(), h.authManager
	h.mu.Unlock()
	if cfg == nil || manager == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "pool_runtime_not_ready"})
		return
	}
	claudeValues := c.Request.Header.Values(poolrouting.ManifestClaudeProviderTypesHeader)
	claudeNegotiated := len(claudeValues) == 1 && claudeValues[0] == poolrouting.ManifestClaudeProviderTypesV1
	if claudeNegotiated && (cfg.PoolExecution == nil || !cfg.PoolExecution.Enabled || cfg.PoolRouting == nil) {
		assertion, err := manager.DirectClaudeProviderTypesManifest(cfg, time.Now())
		if err != nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "claude_provider_types_not_ready"})
			return
		}
		c.Header("Cache-Control", "no-store")
		c.JSON(http.StatusOK, gin.H{"assertion": assertion})
		return
	}
	now := time.Now()
	catalog := h.poolCatalog(cfg, manager, now)
	if err := manager.PublishPoolRouting(cfg, catalog); err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "pool_runtime_not_ready", "message": err.Error()})
		return
	}
	manifest := manager.PoolRuntimeManifest
	if c.GetHeader(poolrouting.ManifestExtensionsHeader) == poolrouting.ManifestModelCapacityV1 {
		manifest = manager.PoolRuntimeManifestWithCapacity
	}
	if values := c.Request.Header.Values(poolrouting.ManifestNativeCandidatesHeader); len(values) == 1 && values[0] == poolrouting.ManifestNativeCandidatesV2 {
		manifest = func(now time.Time) (string, error) {
			return manager.PoolRuntimeManifestWithNativeCandidates(now, c.GetHeader(poolrouting.ManifestExtensionsHeader) == poolrouting.ManifestModelCapacityV1)
		}
	}
	if values := c.Request.Header.Values(poolrouting.ManifestAdmissionRoutesHeader); len(values) == 1 && values[0] == poolrouting.ManifestAdmissionRoutesV1 {
		manifest = func(now time.Time) (string, error) {
			values := c.Request.Header.Values(poolrouting.ManifestNativeCandidatesHeader)
			includeNative := len(values) == 1 && values[0] == poolrouting.ManifestNativeCandidatesV2
			return manager.PoolRuntimeManifestWithAdmissionRoutes(now, c.GetHeader(poolrouting.ManifestExtensionsHeader) == poolrouting.ManifestModelCapacityV1, includeNative)
		}
	}
	if claudeNegotiated {
		manifest = func(now time.Time) (string, error) {
			native := c.Request.Header.Values(poolrouting.ManifestNativeCandidatesHeader)
			admission := c.Request.Header.Values(poolrouting.ManifestAdmissionRoutesHeader)
			return manager.PoolRuntimeManifestWithClaudeProviderTypes(now,
				c.GetHeader(poolrouting.ManifestExtensionsHeader) == poolrouting.ManifestModelCapacityV1,
				len(native) == 1 && native[0] == poolrouting.ManifestNativeCandidatesV2,
				len(admission) == 1 && admission[0] == poolrouting.ManifestAdmissionRoutesV1)
		}
	}
	assertion, err := manifest(time.Now())
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "pool_runtime_not_ready"})
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"assertion": assertion})
}
