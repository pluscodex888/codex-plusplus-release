package config

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
)

type poolProviderIdentity struct {
	id       *string
	family   string
	identity string
}

// EnsurePoolProviderIDs assigns random persistent IDs only at an explicit save
// boundary. Loading configuration and constructing runtime auth never call it.
// A failure leaves all existing and missing IDs unchanged.
func EnsurePoolProviderIDs(cfg *Config) error {
	if err := validatePoolProviderIDs(cfg); err != nil {
		return err
	}
	providers := poolProviderIdentities(cfg)
	ids := make([]string, len(providers))
	used := make(map[string]bool, len(providers))
	for i, provider := range providers {
		ids[i] = *provider.id
		if ids[i] != "" {
			used[ids[i]] = true
		}
	}
	for i := range providers {
		if ids[i] != "" {
			continue
		}
		for {
			var random [16]byte
			if _, err := rand.Read(random[:]); err != nil {
				return fmt.Errorf("generate pool provider identity: %w", err)
			}
			id := "vp_" + hex.EncodeToString(random[:])
			if !used[id] {
				ids[i], used[id] = id, true
				break
			}
		}
	}
	if err := validatePoolProviderReferences(cfg, used); err != nil {
		return err
	}
	for i, provider := range providers {
		*provider.id = ids[i]
	}
	return nil
}

// PreservePoolProviderIDs restores IDs omitted by legacy clients only when the
// old and new channel identities match one-to-one. Array positions never match
// identities. Renaming or key rotation can explicitly retain the original ID.
// The caller separately preserves an omitted pool-routing section and performs
// availability validation before persistence. This function never creates IDs.
func PreservePoolProviderIDs(previous, next *Config) error {
	if err := validatePoolProviderIDs(previous); err != nil {
		return fmt.Errorf("previous pool provider identities: %w", err)
	}
	if err := validatePoolProviderIDs(next); err != nil {
		return err
	}
	oldProviders, newProviders := poolProviderIdentities(previous), poolProviderIdentities(next)
	oldByID := make(map[string]poolProviderIdentity, len(oldProviders))
	oldByIdentity := make(map[string][]poolProviderIdentity, len(oldProviders))
	newCounts := make(map[string]int, len(newProviders))
	for _, provider := range oldProviders {
		oldByIdentity[provider.identity] = append(oldByIdentity[provider.identity], provider)
		if *provider.id != "" {
			oldByID[*provider.id] = provider
		}
	}
	for _, provider := range newProviders {
		newCounts[provider.identity]++
	}
	ids := make([]string, len(newProviders))
	used := make(map[string]bool, len(newProviders))
	for i, provider := range newProviders {
		id := *provider.id
		if id != "" {
			if old, exists := oldByID[id]; exists && old.family != provider.family {
				return fmt.Errorf("pool provider identity cannot move between configuration families")
			}
		} else {
			matches := oldByIdentity[provider.identity]
			hasID := false
			for _, match := range matches {
				hasID = hasID || *match.id != ""
			}
			if hasID {
				if len(matches) != 1 || newCounts[provider.identity] != 1 {
					return fmt.Errorf("ambiguous pool provider identity; supply original provider-id")
				}
				id = *matches[0].id
			}
		}
		if id != "" {
			if used[id] {
				return fmt.Errorf("duplicate restored pool provider identity")
			}
			used[id] = true
		}
		ids[i] = id
	}
	if err := validatePoolProviderReferences(next, used); err != nil {
		return err
	}
	for i, provider := range newProviders {
		*provider.id = ids[i]
	}
	return nil
}

func validatePoolProviderIDs(cfg *Config) error {
	seen := make(map[string]bool)
	for _, provider := range poolProviderIdentities(cfg) {
		id := *provider.id
		if id == "" {
			continue
		}
		if !validPoolID(id) || seen[id] {
			return fmt.Errorf("invalid or duplicate pool provider-id")
		}
		seen[id] = true
	}
	return nil
}

func validatePoolProviderReferences(cfg *Config, ids map[string]bool) error {
	if cfg == nil || cfg.PoolRouting == nil {
		return nil
	}
	for i, model := range cfg.PoolRouting.VirtualModels {
		for j, step := range model.Steps {
			if !ids[step.ProviderID] {
				return fmt.Errorf("virtual-models[%d].steps[%d]: referenced provider is missing or changed identity", i, j)
			}
		}
	}
	for id := range cfg.PoolRouting.ProviderOrder {
		if !ids[id] {
			return fmt.Errorf("provider-order references a missing or changed provider identity")
		}
	}
	return nil
}

func poolProviderIdentities(cfg *Config) []poolProviderIdentity {
	if cfg == nil {
		return nil
	}
	providers := make([]poolProviderIdentity, 0, len(cfg.OpenAICompatibility)+len(cfg.GeminiKey)+len(cfg.CodexKey)+len(cfg.ClaudeKey)+len(cfg.VertexCompatAPIKey))
	add := func(id *string, family string, parts ...string) {
		// These private exact-match tuples may include credentials. They never
		// become public IDs, log fields, errors, or persisted fingerprints.
		parts = append([]string{family}, parts...)
		for i := range parts {
			parts[i] = strings.TrimSpace(parts[i])
		}
		identity, _ := json.Marshal(parts)
		providers = append(providers, poolProviderIdentity{id: id, family: family, identity: string(identity)})
	}
	for i := range cfg.OpenAICompatibility {
		p := &cfg.OpenAICompatibility[i]
		kind := strings.ToLower(strings.TrimSpace(p.ProviderType))
		if kind == "" {
			kind = "openai"
		}
		add(&p.ProviderID, "openai-compatibility", kind, p.Name, p.BaseURL, p.Prefix)
	}
	for i := range cfg.GeminiKey {
		p := &cfg.GeminiKey[i]
		add(&p.ProviderID, "gemini-api-key", p.APIKey, p.BaseURL, p.Prefix, p.ProxyURL)
	}
	for i := range cfg.CodexKey {
		p := &cfg.CodexKey[i]
		add(&p.ProviderID, "codex-api-key", p.APIKey, p.BaseURL, p.Prefix, p.ProxyURL)
	}
	for i := range cfg.ClaudeKey {
		p := &cfg.ClaudeKey[i]
		add(&p.ProviderID, "claude-api-key", p.APIKey, p.BaseURL, p.Prefix, p.ProxyURL)
	}
	for i := range cfg.VertexCompatAPIKey {
		p := &cfg.VertexCompatAPIKey[i]
		add(&p.ProviderID, "vertex-api-key", p.APIKey, p.BaseURL, p.Prefix, p.ProxyURL)
	}
	return providers
}
