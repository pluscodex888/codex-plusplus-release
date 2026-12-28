package management

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"sort"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/config"
)

// The revision covers configuration, not rapidly changing health counters.
func directChainRevision(cfg *config.Config, kind string) string {
	catalog := config.DirectCallAllProviders(cfg)
	categoryEnabled := false
	categorySet := false
	if cfg != nil && cfg.DirectCallEnabled != nil {
		categoryEnabled, categorySet = cfg.DirectCallEnabled[strings.ToLower(strings.TrimSpace(kind))]
	}
	type binding struct{ ID, Prefix, EndpointType string }
	bindings := make([]binding, 0, len(catalog))
	for _, p := range catalog {
		bindings = append(bindings, binding{p.ID, p.Prefix, p.EndpointType})
	}
	raw, _ := json.Marshal(struct {
		Chains           map[string]config.DirectCallChain
		Providers        []config.DirectCallProvider
		Bindings         []binding
		ForceModelPrefix bool
		CategoryEnabled  bool
		CategorySet      bool
	}{cfg.DirectCallFallback[kind], catalog, bindings, cfg.ForceModelPrefix, categoryEnabled, categorySet})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func (h *Handler) directCallKind(c *gin.Context) (string, bool) {
	kind := strings.ToLower(strings.TrimSpace(c.Param("kind")))
	if h == nil || h.cfg == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "configuration unavailable"})
		return "", false
	}
	if !config.IsDirectCallKindForConfig(h.cfg, kind) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "unsupported provider type"})
		return "", false
	}
	return kind, true
}

func (h *Handler) GetDirectCallChain(c *gin.Context) {
	kind, ok := h.directCallKind(c)
	if !ok {
		return
	}
	h.mu.Lock()
	cfg := h.cfg.CloneForRuntime()
	revision := directChainRevision(cfg, kind)
	h.mu.Unlock()
	catalog := config.DirectCallProviders(cfg, kind)
	allCatalog := config.DirectCallAllProviders(cfg)
	health := map[string]any{}
	if h.authManager != nil {
		health = h.authManager.DirectCallHealthStatus()
	}
	providers := make([]gin.H, 0, len(allCatalog))
	byID := map[string]config.DirectCallProvider{}
	available := func(p config.DirectCallProvider) bool {
		return !p.Disabled && (h.authManager == nil || h.authManager.DirectCallProviderAvailable(p.ID))
	}
	for _, p := range allCatalog {
		byID[p.ID] = p
		if p.LegacyID != "" {
			byID[p.LegacyID] = p // read compatibility for chains saved before persistent IDs
		}
		models := make([]string, 0, len(p.Models))
		publicModels := map[string]string{}
		for _, m := range p.Models {
			models = append(models, m.Name)
			publicModels[config.DirectCallPublicModelID(m)] = m.Name
		}
		providers = append(providers, gin.H{"id": p.ID, "name": p.Name, "kind": p.Kind, "disabled": p.Disabled, "models": models, "public_models": publicModels, "sort_id": p.SortID, "source": p.Source, "source_index": p.SourceIndex, "health": health[p.ID]})
	}
	ids := config.DirectCallModelIDs(cfg, kind)
	seen := map[string]bool{}
	for _, id := range ids {
		seen[id] = true
	}
	for id := range cfg.DirectCallFallback[kind] {
		if !seen[id] {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	models := make([]gin.H, 0, len(ids))
	for _, id := range ids {
		chain := cfg.DirectCallFallback[kind][id]
		chain = config.CanonicalizeDirectCallChain(chain, allCatalog)
		if chain.Steps == nil {
			chain.Steps = []config.DirectCallStep{}
		}
		entryProvider, entryModel := "", ""
		if chain.Enabled {
			for _, step := range chain.Steps {
				if p, exists := byID[step.Provider]; exists && available(p) {
					for _, m := range p.Models {
						if m.Name == step.Model {
							entryProvider, entryModel = p.ID, step.Model
							break
						}
					}
					if entryProvider != "" {
						break
					}
				}
			}
		} else {
			for _, p := range catalog {
				if !available(p) {
					continue
				}
				for _, m := range p.Models {
					if config.DirectCallPublicModelID(m) == id {
						entryProvider, entryModel = p.ID, m.Name
						break
					}
				}
				if entryProvider != "" {
					break
				}
			}
		}
		models = append(models, gin.H{"id": id, "chain": chain, "entry_provider": entryProvider, "entry_model": entryModel})
	}
	c.JSON(http.StatusOK, gin.H{"revision": revision, "models": models, "providers": providers, "category_enabled": config.DirectCallCategoryEnabled(cfg, kind)})
}

// PatchDirectCallCategory changes one provider category atomically. It does
// not rewrite per-model steps, so turning the category off and back on keeps
// the user's explicit chain and ordering intact.
func (h *Handler) PatchDirectCallCategory(c *gin.Context) {
	kind, ok := h.directCallKind(c)
	if !ok {
		return
	}
	var body struct {
		Revision string `json:"revision"`
		Enabled  *bool  `json:"enabled"`
	}
	if c.ShouldBindJSON(&body) != nil || body.Enabled == nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid direct-call category"})
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if body.Revision != directChainRevision(h.cfg, kind) {
		c.JSON(http.StatusConflict, gin.H{"error": "configuration changed; reload before saving"})
		return
	}
	previous := h.cfg.DirectCallEnabled
	next := make(map[string]bool, len(previous)+1)
	for key, value := range previous {
		next[key] = value
	}
	next[kind] = *body.Enabled
	h.cfg.DirectCallEnabled = next
	if !h.persistLocked(c) {
		h.cfg.DirectCallEnabled = previous
	}
}

func (h *Handler) PutDirectCallChain(c *gin.Context) {
	kind, ok := h.directCallKind(c)
	if !ok {
		return
	}
	var body struct {
		Model    string                 `json:"model"`
		Chain    config.DirectCallChain `json:"chain"`
		Revision string                 `json:"revision"`
	}
	if c.ShouldBindJSON(&body) != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid direct-call chain"})
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if body.Revision != directChainRevision(h.cfg, kind) {
		c.JSON(http.StatusConflict, gin.H{"error": "configuration changed; reload before saving"})
		return
	}
	found := false
	for _, id := range config.DirectCallModelIDs(h.cfg, kind) {
		if id == body.Model {
			found = true
			break
		}
	}
	if !found {
		c.JSON(http.StatusBadRequest, gin.H{"error": "public model is unavailable in this provider group"})
		return
	}
	providers := config.DirectCallAllProviders(h.cfg)
	if err := config.ValidateDirectCallChain(kind, body.Chain, providers); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	previous := h.cfg.DirectCallFallback
	next := make(map[string]map[string]config.DirectCallChain, len(previous)+1)
	for k, v := range previous {
		next[k] = v
	}
	// An explicit chain save is also the safe migration point for legacy
	// channel names.  Keep runtime compatibility for old files, but persist a
	// single stable identity for every already-configured group in this atomic
	// write instead of leaving mixed IDs behind indefinitely.
	for groupKind, group := range next {
		groupProviders := config.DirectCallAllProviders(h.cfg)
		if len(groupProviders) == 0 {
			continue
		}
		canonicalGroup := make(map[string]config.DirectCallChain, len(group))
		for model, oldChain := range group {
			canonicalGroup[model] = config.CanonicalizeDirectCallChain(oldChain, groupProviders)
		}
		next[groupKind] = canonicalGroup
	}
	group := make(map[string]config.DirectCallChain, len(next[kind])+1)
	for k, v := range next[kind] {
		group[k] = v
	}
	body.Chain = config.CanonicalizeDirectCallChain(body.Chain, providers)
	group[body.Model] = body.Chain
	next[kind] = group
	h.cfg.DirectCallFallback = next
	if !h.persistLocked(c) {
		h.cfg.DirectCallFallback = previous
	}
}

func (h *Handler) PatchDirectCallOrder(c *gin.Context) {
	kind, ok := h.directCallKind(c)
	if !ok {
		return
	}
	var body struct {
		Revision  string `json:"revision"`
		Provider  string `json:"provider"`
		SortID    *int   `json:"sort_id"`
		Direction string `json:"direction"`
	}
	if c.ShouldBindJSON(&body) != nil || (body.SortID == nil && body.Direction == "") || (body.SortID != nil && (body.Direction != "" || *body.SortID < 0 || *body.SortID > 1000000000)) || (body.Direction != "" && body.Direction != "up" && body.Direction != "down") {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid direct-call order"})
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if body.Revision != directChainRevision(h.cfg, kind) {
		c.JSON(http.StatusConflict, gin.H{"error": "configuration changed; reload before saving"})
		return
	}
	catalog := config.DirectCallProviders(h.cfg, kind)
	index := -1
	for i, p := range catalog {
		if p.ID == body.Provider || p.LegacyID == body.Provider {
			body.Provider = p.ID
			index = i
			break
		}
	}
	if index < 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "channel is unavailable in this provider group"})
		return
	}
	previous := h.cfg.DirectCallOrder
	next := make(map[string]int, len(previous)+len(catalog))
	for k, v := range previous {
		next[k] = v
	}
	// Persist order under stable provider IDs only.  Legacy names remain
	// accepted at the request boundary, but stale aliases must not compete with
	// the stable key after an explicit reorder.
	for _, provider := range catalog {
		if provider.LegacyID != "" {
			delete(next, provider.LegacyID)
		}
	}
	if body.SortID != nil {
		next[body.Provider] = *body.SortID
	} else {
		target := index - 1
		if body.Direction == "down" {
			target = index + 1
		}
		if target >= 0 && target < len(catalog) {
			catalog[index], catalog[target] = catalog[target], catalog[index]
		}
		for i, p := range catalog {
			next[p.ID] = (i + 1) * 10
		}
	}
	h.cfg.DirectCallOrder = next
	if !h.persistLocked(c) {
		h.cfg.DirectCallOrder = previous
	}
}

func (h *Handler) ReopenDirectCallProvider(c *gin.Context) {
	kind, ok := h.directCallKind(c)
	if !ok {
		return
	}
	var body struct {
		Provider string `json:"provider"`
	}
	if c.ShouldBindJSON(&body) != nil || body.Provider == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid channel"})
		return
	}
	h.mu.Lock()
	catalog := config.DirectCallProviders(h.cfg, kind)
	h.mu.Unlock()
	found := false
	for _, p := range catalog {
		if p.ID == body.Provider || p.LegacyID == body.Provider {
			body.Provider = p.ID
			found = true
			break
		}
	}
	if !found {
		c.JSON(http.StatusBadRequest, gin.H{"error": "channel is unavailable in this provider group"})
		return
	}
	if h.authManager == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "runtime manager unavailable"})
		return
	}
	if err := h.authManager.ResetDirectCallHealth(body.Provider); err != nil {
		c.JSON(http.StatusConflict, gin.H{"error": "channel recovery failed"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}
