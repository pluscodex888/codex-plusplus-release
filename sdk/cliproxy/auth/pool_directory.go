package auth

import (
	"strings"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/poolcatalog"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/poolrouting"
)

type poolDirectoryEntry struct {
	model  string
	stages []poolrouting.Stage
}

// poolDirectory is built alongside a runtime publication. No credential scan,
// registry mutation or configuration lookup occurs during model projection.
type poolDirectory struct {
	entries []poolDirectoryEntry
	hidden  map[string]bool
	owned   map[string]bool
}

func buildPoolDirectory(plan *poolrouting.Snapshot, catalog poolcatalog.Snapshot, physical map[[2]string]PoolPhysicalTarget) *poolDirectory {
	d := &poolDirectory{hidden: map[string]bool{}, owned: map[string]bool{}}
	for _, model := range catalog.OwnedModels {
		// A temporarily unavailable owned model still owns its public namespace.
		d.owned[model.PublicModel] = true
	}
	aliases := map[[2]string]string{}
	for _, provider := range catalog.Providers {
		for _, model := range provider.Models {
			aliases[[2]string{provider.ID, model.UpstreamModel}] = model.PublicModel
		}
	}
	for _, item := range plan.Entries() {
		if item.Pool != poolrouting.Virtual {
			continue
		}
		route, ok := plan.Lookup(item.Pool, item.Provider, item.Model)
		if !ok {
			continue
		}
		d.entries = append(d.entries, poolDirectoryEntry{model: item.Model, stages: route.Stages})
		for _, stage := range route.Stages {
			if stage.Pool != poolrouting.Virtual {
				continue
			}
			key := [2]string{stage.ProviderID, stage.UpstreamModel}
			// Hide only exact configured physical names. Never canonicalize by a
			// brand prefix, fuzzy suffix, or an official metadata seed.
			for _, id := range []string{stage.UpstreamModel, stage.ActualModel, aliases[key], physical[key].SelectionModel} {
				if id != "" {
					d.hidden[id] = true
				}
			}
		}
	}
	return d
}

// PoolPublicModels publishes one explicit virtual entry after legacy model
// formatting. Unconfigured models and owned names retain their old identity.
// Home-owned directories do not call this method.
func (m *Manager) PoolPublicModels(models []map[string]any, format string) []map[string]any {
	if m == nil {
		return models
	}
	snapshot := m.poolRuntime.Load()
	if snapshot == nil || snapshot.directory == nil {
		return models
	}
	return snapshot.directory.project(models, format, time.Now(), func(stage poolrouting.Stage) bool {
		_, physical := snapshot.physical[[2]string{stage.ProviderID, stage.UpstreamModel}]
		return physical && snapshot.services != nil && snapshot.services.health != nil && snapshot.services.health.AvailableFor(stage.ProviderID, stage.UpstreamModel)
	})
}

func poolDirectoryModelID(model map[string]any, format string) string {
	if format == "gemini" {
		id, _ := model["name"].(string)
		return strings.TrimPrefix(id, "models/")
	}
	id, _ := model["id"].(string)
	return id
}

func (d *poolDirectory) project(models []map[string]any, format string, now time.Time, available func(poolrouting.Stage) bool) []map[string]any {
	canonical := make(map[string]bool, len(d.entries))
	for _, entry := range d.entries {
		canonical[entry.model] = true
	}
	owned := make(map[string]bool, len(d.owned))
	for id := range d.owned {
		owned[id] = true
	}
	for _, model := range models {
		if model["billing_source"] == "card_pool" {
			owned[poolDirectoryModelID(model, format)] = true
		}
	}
	result := make([]map[string]any, 0, len(models)+len(d.entries))
	seen := map[string]bool{}
	for _, model := range models {
		id := poolDirectoryModelID(model, format)
		if id != "" && !owned[id] && (d.hidden[id] || canonical[id]) {
			continue
		}
		// Preserve unrelated rows byte-for-byte; deduplication is restricted to
		// explicit pool names, not every historic model in the registry.
		result = append(result, model)
		seen[id] = true
	}
	for _, entry := range d.entries {
		if owned[entry.model] || seen[entry.model] {
			continue
		}
		live := false
		for _, stage := range entry.stages {
			if (stage.Configured || stage.ExpiresAt.After(now)) && available != nil && available(stage) {
				live = true
				break
			}
		}
		if !live {
			continue
		}
		// Minimal metadata avoids promising one channel's context limits or
		// tools on every other channel in the same finite fallback plan.
		model := map[string]any{"id": entry.model, "object": "model", "owned_by": "virtual_pool", "billing_source": "ai_provider", "billing_pools": []string{"__ai_channel_default__"}}
		switch format {
		case "gemini":
			model["name"], model["displayName"] = "models/"+entry.model, entry.model
		case "claude":
			model["type"], model["display_name"] = "model", entry.model
		}
		result = append(result, model)
		seen[entry.model] = true
	}
	return result
}
