package management

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/poolrouting"
)

// PreviewPoolRouting uses the real compiler but never acquires an admission
// lease, writes configuration, authorizes billing, or contacts an upstream.
func (h *Handler) PreviewPoolRouting(c *gin.Context) {
	var body struct {
		Revision        string                    `json:"revision"`
		CatalogRevision string                    `json:"catalog_revision"`
		Config          *config.PoolRoutingConfig `json:"config"`
		Pool            poolrouting.Pool          `json:"pool"`
		Provider        string                    `json:"provider"`
		Model           string                    `json:"model"`
	}
	if err := decodePoolRoutingBody(c, &body); err != nil || (body.Pool != poolrouting.Owned && body.Pool != poolrouting.Virtual) || body.Model == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid_pool_preview_request"})
		return
	}
	h.mu.Lock()
	cfg, manager, path := h.cfg.CloneForRuntime(), h.authManager, h.configFilePath
	h.mu.Unlock()
	if cfg == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "configuration_unavailable"})
		return
	}
	if body.Revision != poolConfigRevision(cfg, path) {
		c.JSON(http.StatusConflict, gin.H{"error": "pool_config_revision_conflict"})
		return
	}
	catalog := h.poolCatalog(cfg, manager, time.Now())
	if body.CatalogRevision != catalog.Revision {
		c.JSON(http.StatusConflict, gin.H{"error": "pool_catalog_revision_conflict"})
		return
	}
	routing := cfg.PoolRouting
	if body.Config != nil {
		routing = body.Config
	}
	compiled, err := poolrouting.Compile(routing, catalog)
	if err != nil {
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": "pool_preview_invalid", "message": err.Error()})
		return
	}
	plan, found := compiled.Lookup(body.Pool, body.Provider, body.Model)
	c.JSON(http.StatusOK, gin.H{"matched": found, "plan": plan, "execution_ready": false, "state": "preview_only", "admission": "not_acquired", "billing": "not_authorized"})
}
