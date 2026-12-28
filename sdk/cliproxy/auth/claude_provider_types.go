package auth

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/poolrouting"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/registry"
)

type claudeTypeModelReader func(string) []*registry.ModelInfo

func claudeAuthProviderType(cfg *config.Config, auth *Auth) string {
	if auth == nil || auth.Provider != "claude" {
		return "unknown"
	}
	declared := config.ClaudeProviderType(auth.Attributes["claude_provider_type"])
	// During config/auth hot reload a new declaration must not be combined with
	// an old physical auth. An incomplete publication stays conservatively unknown.
	if providerID := strings.TrimSpace(auth.Attributes["pool_provider_id"]); providerID != "" {
		if cfg != nil {
			for _, entry := range cfg.ClaudeKey {
				if strings.TrimSpace(entry.ProviderID) == providerID && config.ClaudeProviderType(entry.ProviderType) != declared {
					return "unknown"
				}
			}
		}
		// Stable identity survives credential/URL rotation. Do not resolve this
		// auth through another entry that happens to retain the previous key.
		return declared
	}
	// Legacy auths without a stable provider ID retain the credential resolver.
	if entry := resolveClaudeAPIKeyConfig(cfg, auth); entry != nil && config.ClaudeProviderType(entry.ProviderType) != declared {
		return "unknown"
	}
	return declared
}

func claudeTypeProviderID(auth *Auth) string {
	if id := strings.TrimSpace(auth.Attributes["pool_provider_id"]); id != "" {
		return id
	}
	// OAuth/card identities have no config provider-id. Publish a stable digest,
	// never a filename, email or credential. No type is inferred from this ID.
	digest := sha256.Sum256([]byte(auth.ID))
	return "auth_" + hex.EncodeToString(digest[:])
}

// Compile once with the publication. Every same-model candidate is included,
// even a different executor or an undeclared card, so mixed routes cannot be
// advertised as official just because one credential is official.
func claudeProviderTypeRoutes(cfg *config.Config, plan *poolrouting.Snapshot, physical map[[2]string]PoolPhysicalTarget, auths []*Auth, read claudeTypeModelReader) []poolrouting.ClaudeProviderRoute {
	type members map[[2]string]poolrouting.ClaudeProviderTarget
	routes := map[[3]string]members{}
	add := func(key [3]string, target poolrouting.ClaudeProviderTarget) {
		if target.ProviderID == "" || target.UpstreamModel == "" {
			return
		}
		if routes[key] == nil {
			routes[key] = members{}
		}
		identity := [2]string{target.ProviderID, target.UpstreamModel}
		if previous, exists := routes[key][identity]; exists && previous.ProviderType != target.ProviderType {
			target.ProviderType = "unknown"
		}
		routes[key][identity] = target
	}
	active := map[string]*Auth{}
	claudeModels := map[string]bool{}
	models := map[string][]*registry.ModelInfo{}
	for _, auth := range auths {
		if auth == nil || auth.ID == "" || auth.Disabled || auth.Status == StatusDisabled {
			continue
		}
		active[auth.ID] = auth
		if read != nil {
			models[auth.ID] = read(auth.ID)
		}
		if auth.Provider == "claude" {
			for _, model := range models[auth.ID] {
				if model != nil && model.ID != "" {
					claudeModels[model.ID] = true
				}
			}
		}
	}
	for id, auth := range active {
		for _, model := range models[id] {
			if model == nil || !claudeModels[model.ID] {
				continue
			}
			upstream := model.ID
			if auth.Prefix != "" {
				upstream = strings.TrimPrefix(upstream, auth.Prefix+"/")
			}
			if auth.Provider == "claude" {
				if mapped := resolveUpstreamModelForClaudeAPIKey(cfg, auth, upstream); mapped != "" {
					upstream = mapped
				}
			}
			add([3]string{"", "", model.ID}, poolrouting.ClaudeProviderTarget{ProviderID: claudeTypeProviderID(auth), UpstreamModel: upstream, ProviderType: claudeAuthProviderType(cfg, auth)})
		}
	}
	if plan != nil {
		entries := append(plan.Entries(), plan.ManifestEntries()...)
		for _, entry := range entries {
			resolved, exists := plan.Lookup(entry.Pool, entry.Provider, entry.Model)
			if !exists {
				continue
			}
			stages := append([]poolrouting.Stage(nil), resolved.Stages...)
			if entry.Pool == poolrouting.Owned {
				stages = append(stages, resolved.Suspend("claude_type_observation").Stages...)
			}
			key := [3]string{string(entry.Pool), entry.Provider, entry.Model}
			for _, stage := range stages {
				ids := []string{}
				if stage.Pool == poolrouting.Virtual {
					ids = physical[[2]string{stage.ProviderID, stage.UpstreamModel}].AuthIDs
				} else {
					for id, auth := range active {
						if poolAdmissionOwnedSource(auth) && executorKeyFromAuth(auth) == stage.ProviderID {
							ids = append(ids, id)
						}
					}
				}
				found := false
				for _, id := range ids {
					auth := active[id]
					if auth == nil {
						continue
					}
					found = true
					provider := stage.ProviderID
					if stage.Pool == poolrouting.Owned {
						provider = claudeTypeProviderID(auth)
					}
					add(key, poolrouting.ClaudeProviderTarget{ProviderID: provider, UpstreamModel: stage.UpstreamModel, ProviderType: claudeAuthProviderType(cfg, auth)})
				}
				if !found {
					add(key, poolrouting.ClaudeProviderTarget{ProviderID: stage.ProviderID, UpstreamModel: stage.UpstreamModel, ProviderType: "unknown"})
				}
			}
		}
	}
	keys := make([][3]string, 0, len(routes))
	for key := range routes {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		for n := 0; n < 3; n++ {
			if keys[i][n] != keys[j][n] {
				return keys[i][n] < keys[j][n]
			}
		}
		return false
	})
	result := make([]poolrouting.ClaudeProviderRoute, 0, len(keys))
	for _, key := range keys {
		route := poolrouting.ClaudeProviderRoute{Pool: poolrouting.Pool(key[0]), Provider: key[1], Model: key[2], Targets: []poolrouting.ClaudeProviderTarget{}}
		for _, target := range routes[key] {
			route.Targets = append(route.Targets, target)
		}
		sort.Slice(route.Targets, func(i, j int) bool {
			a, b := route.Targets[i], route.Targets[j]
			if a.ProviderID != b.ProviderID {
				return a.ProviderID < b.ProviderID
			}
			return a.UpstreamModel < b.UpstreamModel
		})
		result = append(result, route)
	}
	return result
}

func encodeClaudeProviderTypes(revision string, routes []poolrouting.ClaudeProviderRoute) json.RawMessage {
	raw, err := json.Marshal(poolrouting.ClaudeProviderTypes{Version: 1, RuntimeRevision: revision, Routes: routes})
	if err != nil {
		return nil
	}
	if _, err = poolrouting.ParseClaudeProviderTypes(raw, revision); err != nil {
		return nil
	}
	return raw
}

// Direct-only CPA deployments may publish typed routing metadata with the
// existing configured control key. Ready remains false and Entries is empty:
// this assertion cannot grant pool execution, billing or fallback authority.
func (m *Manager) DirectClaudeProviderTypesManifest(cfg *config.Config, now time.Time) (string, error) {
	if m == nil || cfg == nil || cfg.PoolExecution == nil || cfg.PoolExecution.KeyID == "" || cfg.PoolExecution.SecretFile == "" {
		return "", ErrPoolRuntimeUnavailable
	}
	key, err := os.ReadFile(cfg.PoolExecution.SecretFile)
	if err != nil {
		return "", ErrPoolRuntimeUnavailable
	}
	key = bytes.TrimSpace(key)
	if len(key) < 32 {
		return "", ErrPoolRuntimeUnavailable
	}
	routes := claudeProviderTypeRoutes(cfg, nil, nil, m.List(), registry.GetGlobalRegistry().GetModelsForClient)
	raw, err := json.Marshal(struct {
		Domain string
		Routes []poolrouting.ClaudeProviderRoute
	}{"claude-direct-provider-types-v1", routes})
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(raw)
	revision := hex.EncodeToString(digest[:])
	types := encodeClaudeProviderTypes(revision, routes)
	if len(types) == 0 {
		return "", ErrPoolRuntimeUnavailable
	}
	manifest := poolrouting.Manifest{Version: 1, KeyID: cfg.PoolExecution.KeyID, RuntimeRevision: revision, Ready: false, Entries: []poolrouting.ManifestEntry{}, IssuedAt: now.Unix(), ExpiresAt: now.Add(5 * time.Minute).Unix(), ClaudeProviderTypes: types}
	signed, err := poolrouting.SignManifest(manifest, key)
	if err != nil {
		return "", err
	}
	envelope, err := json.Marshal(struct {
		Assertion string `json:"assertion"`
	}{signed})
	if err != nil || len(envelope) > 1<<20 {
		return "", ErrPoolRuntimeUnavailable
	}
	return signed, nil
}
