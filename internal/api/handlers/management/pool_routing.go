package management

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"reflect"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/poolcatalog"
	coreauth "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/auth"
	"gopkg.in/yaml.v3"
)

var errPoolDiskConflict = errors.New("pool configuration changed on disk; reload before saving")

// SetPoolCatalogEvidence accepts observations from trusted discovery/pricing
// integrations. There is deliberately no client endpoint for asserting that an
// arbitrary model exists or has a configured price.
func (h *Handler) SetPoolCatalogEvidence(models []poolcatalog.ModelEvidence) {
	if h == nil {
		return
	}
	next := make([]poolcatalog.ModelEvidence, len(models))
	for i, model := range models {
		next[i] = model
		next[i].Capabilities = append([]string(nil), model.Capabilities...)
	}
	h.poolEvidence.Store(&poolEvidenceSnapshot{models: next})
}

func (h *Handler) poolCatalog(cfg *config.Config, manager *coreauth.Manager, now time.Time) poolcatalog.Snapshot {
	return poolcatalog.BuildConfigured(cfg, poolOwnedModels(manager), now)
}

func poolConfigRevision(cfg *config.Config, configPath string) string {
	disk, _ := os.ReadFile(configPath)
	return poolConfigRevisionWithDisk(cfg, disk)
}

func poolConfigRevisionWithDisk(cfg *config.Config, disk []byte) string {
	// Include private configuration in the digest, never in the response. Key,
	// endpoint and alias changes must invalidate observations and stale edits.
	raw, _ := yaml.Marshal(cfg)
	raw = append(append(raw, 0), disk...)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func (h *Handler) GetPoolRouting(c *gin.Context) {
	h.mu.Lock()
	cfg, manager := h.cfg.CloneForRuntime(), h.authManager
	h.mu.Unlock()
	if cfg == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "configuration_unavailable"})
		return
	}
	catalog := h.poolCatalog(cfg, manager, time.Now())
	c.JSON(http.StatusOK, poolRoutingRuntimeResponse(cfg, catalog, poolConfigRevision(cfg, h.configFilePath), manager))
}

func poolRoutingResponse(cfg *config.Config, catalog poolcatalog.Snapshot, revision string) gin.H {
	return gin.H{
		"revision": revision, "catalog_revision": catalog.Revision,
		"config": cfg.PoolRouting, "catalog": catalog,
		"initialized":     cfg.PoolRouting != nil,
		"execution_ready": false, "runtime_revision": "", "state": "staged",
	}
}

func poolRoutingRuntimeResponse(cfg *config.Config, catalog poolcatalog.Snapshot, revision string, manager *coreauth.Manager) gin.H {
	response := poolRoutingResponse(cfg, catalog, revision)
	response["recovery"] = manager.PoolRecoveryStatus()
	if ready, runtimeRevision := manager.PoolRuntimeStatus(); ready {
		response["execution_ready"], response["runtime_revision"], response["state"] = true, runtimeRevision, "active"
	}
	return response
}

func decodePoolRoutingBody(c *gin.Context, target any) error {
	decoder := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return fmt.Errorf("expected one JSON object")
	}
	return nil
}

// InitializePoolRouting persists stable identities explicitly. GET requests and
// configuration reads never mutate existing installations or enable routing.
func (h *Handler) InitializePoolRouting(c *gin.Context) {
	var body struct {
		Revision string `json:"revision"`
	}
	if err := decodePoolRoutingBody(c, &body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid_pool_routing_request"})
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.cfg == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "configuration_unavailable"})
		return
	}
	if body.Revision != poolConfigRevision(h.cfg, h.configFilePath) {
		c.JSON(http.StatusConflict, gin.H{"error": "pool_config_revision_conflict"})
		return
	}
	candidate := h.cfg.CloneForRuntime()
	if candidate.PoolRouting == nil {
		candidate.PoolRouting = &config.PoolRoutingConfig{SchemaVersion: config.PoolRoutingSchemaVersion}
	}
	if err := config.EnsurePoolProviderIDs(candidate); err != nil {
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": "pool_provider_identity_invalid", "message": err.Error()})
		return
	}
	if !reflect.DeepEqual(candidate, h.cfg) {
		if err := h.savePoolCandidateLocked(candidate, body.Revision); err != nil {
			poolSaveError(c, err)
			return
		}
	}
	c.JSON(http.StatusOK, poolRoutingRuntimeResponse(h.cfg, h.poolCatalog(h.cfg, h.authManager, time.Now()), poolConfigRevision(h.cfg, h.configFilePath), h.authManager))
}

func (h *Handler) PutPoolRouting(c *gin.Context) {
	var body struct {
		Revision        string                    `json:"revision"`
		CatalogRevision string                    `json:"catalog_revision"`
		Config          *config.PoolRoutingConfig `json:"config"`
	}
	if err := decodePoolRoutingBody(c, &body); err != nil || body.Config == nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid_pool_routing_request"})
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
	if err := config.ValidatePoolRouting(body.Config); err != nil {
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": "pool_routing_invalid", "message": err.Error()})
		return
	}
	if err := poolcatalog.Validate(body.Config, catalog); err != nil {
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": "pool_catalog_unavailable", "message": err.Error()})
		return
	}
	candidate := h.cfg.CloneForRuntime()
	candidate.PoolRouting = body.Config
	if err := h.savePoolCandidateLocked(candidate, body.Revision); err != nil {
		poolSaveError(c, err)
		return
	}
	c.JSON(http.StatusOK, poolRoutingRuntimeResponse(h.cfg, h.poolCatalog(h.cfg, h.authManager, time.Now()), poolConfigRevision(h.cfg, h.configFilePath), h.authManager))
}

// savePoolCandidateLocked uses the existing atomic config writer, verifies the
// persisted representation, and publishes memory only after successful readback.
// Execution activation is a separate gate; saving is not runtime acceptance.
func (h *Handler) savePoolCandidateLocked(candidate *config.Config, expectedRevision string) error {
	before, err := os.ReadFile(h.configFilePath)
	if err != nil {
		return fmt.Errorf("cannot read previous configuration")
	}
	if poolConfigRevisionWithDisk(h.cfg, before) != expectedRevision {
		return errPoolDiskConflict
	}
	var previous config.Config
	if err = yaml.Unmarshal(before, &previous); err != nil {
		return fmt.Errorf("cannot parse previous configuration")
	}
	if !poolRoutingEqual(previous.PoolRouting, h.cfg.PoolRouting) || !poolProviderConfigsEqual(&previous, h.cfg) {
		return errPoolDiskConflict
	}
	patched, err := renderPoolConfigUpdate(before, candidate)
	if err != nil {
		return err
	}
	// A refreshed form may have acknowledged unrelated external edits that are
	// not yet in h.cfg. Patch only our fields in those latest disk bytes.
	latest, err := os.ReadFile(h.configFilePath)
	if err != nil || !bytes.Equal(latest, before) {
		return errPoolDiskConflict
	}
	if err = config.WriteConfigFile(h.configFilePath, patched); err != nil {
		return fmt.Errorf("cannot persist candidate configuration")
	}
	raw, err := os.ReadFile(h.configFilePath)
	if err == nil && !bytes.Equal(raw, patched) {
		// Another writer owns these bytes. Never roll it back to our snapshot.
		return errPoolDiskConflict
	}
	var restored config.Config
	if err == nil {
		err = yaml.Unmarshal(raw, &restored)
	}
	if err != nil || !poolRoutingEqual(restored.PoolRouting, candidate.PoolRouting) ||
		!poolProviderIDsEqual(&restored, candidate) || !poolProtectedAssociationsEqual(&restored, &previous) ||
		!poolProviderConfigsEqual(&restored, candidate) {
		current, readErr := os.ReadFile(h.configFilePath)
		if readErr != nil || !bytes.Equal(current, patched) {
			return fmt.Errorf("readback failed; current configuration retained because rollback ownership is unknown")
		}
		if restoreErr := config.WriteConfigFile(h.configFilePath, before); restoreErr != nil {
			return fmt.Errorf("readback failed and previous configuration could not be restored")
		}
		return fmt.Errorf("persisted pool configuration did not match candidate; previous configuration restored")
	}
	// Publish only the fields owned by this endpoint. Runtime-only state and
	// unrelated settings keep their existing lifecycle and reload behavior.
	publishPoolFields(h.cfg, candidate)
	return nil
}

func poolSaveError(c *gin.Context, err error) {
	status, code := http.StatusInternalServerError, "pool_config_save_failed"
	if errors.Is(err, errPoolDiskConflict) {
		status, code = http.StatusConflict, "pool_config_revision_conflict"
	}
	c.JSON(status, gin.H{"error": code, "message": err.Error()})
}

func poolProviderConfigsEqual(a, b *config.Config) bool {
	a, b = a.CloneForRuntime(), b.CloneForRuntime()
	for _, cfg := range []*config.Config{a, b} {
		cfg.SanitizeGeminiKeys()
		cfg.SanitizeVertexCompatKeys()
		cfg.SanitizeCodexKeys()
		cfg.SanitizeClaudeKeys()
		cfg.SanitizeOpenAICompatibility()
	}
	projection := func(cfg *config.Config) []byte {
		raw, _ := yaml.Marshal([]any{cfg.OpenAICompatibility, cfg.CodexKey, cfg.ClaudeKey, cfg.GeminiKey, cfg.VertexCompatAPIKey})
		return raw
	}
	return bytes.Equal(projection(a), projection(b))
}

func poolRoutingEqual(a, b *config.PoolRoutingConfig) bool {
	left, _ := yaml.Marshal(a)
	right, _ := yaml.Marshal(b)
	return bytes.Equal(left, right)
}

func poolProviderIDsEqual(a, b *config.Config) bool {
	ids := func(c *config.Config) []string {
		out := []string{}
		for _, p := range c.OpenAICompatibility {
			out = append(out, p.ProviderID)
		}
		for _, p := range c.CodexKey {
			out = append(out, p.ProviderID)
		}
		for _, p := range c.GeminiKey {
			out = append(out, p.ProviderID)
		}
		for _, p := range c.ClaudeKey {
			out = append(out, p.ProviderID)
		}
		for _, p := range c.VertexCompatAPIKey {
			out = append(out, p.ProviderID)
		}
		return out
	}
	return reflect.DeepEqual(ids(a), ids(b))
}

func poolProtectedAssociationsEqual(a, b *config.Config) bool {
	associations := func(c *config.Config) map[string]string {
		out := map[string]string{}
		for _, p := range c.OpenAICompatibility {
			if p.GatewayFallbackProvider != "" {
				out[p.Name] = p.GatewayFallbackProvider
			}
		}
		return out
	}
	return reflect.DeepEqual(associations(a), associations(b))
}
