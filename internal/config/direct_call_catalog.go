package config

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/url"
	"path"
	"sort"
	"strings"
)

// DirectCallProvider contains routing identity, never credential material.
type DirectCallProvider struct {
	ID string `json:"id"`
	// LegacyID is the pre-pool channel name or derived native auth ID. It is
	// accepted only while reading old chains; new writes must use ID. Keeping
	// this out of JSON prevents the compatibility alias becoming a second
	// public channel entry.
	LegacyID     string                     `json:"-"`
	Name         string                     `json:"name"`
	Kind         string                     `json:"kind"`
	Executor     string                     `json:"-"`
	AuthID       string                     `json:"-"`
	Disabled     bool                       `json:"disabled"`
	Models       []OpenAICompatibilityModel `json:"models"`
	SortID       int                        `json:"sort_id"`
	Source       string                     `json:"source"`
	SourceIndex  int                        `json:"source_index"`
	EndpointType string                     `json:"-"`
	Prefix       string                     `json:"-"`
}

// DirectCallKinds contains protocol/provider categories that can expose a
// virtual direct-call mouth.  xAI is kept as its own category even though
// most xAI configurations use the OpenAI-compatible transport: the brand
// and billing identity must not be collapsed into the generic OpenAI bucket.
// New compatible brands can be added here without changing model routing
// semantics; their concrete models are still discovered from configuration.
var DirectCallKinds = []string{"gemini", "codex", "claude", "vertex", "openai", "xai", "glm", "deepseek"}

// DirectCallKindsForConfig returns the built-in categories plus every
// provider-type declared by an OpenAI-compatible channel.  ProviderType is a
// brand identity, not a transport whitelist: a newly configured compatible
// brand (for example a future vendor or an internal gateway) must be routable
// without a code change.  Unknown/invalid identifiers are ignored so a
// malformed config cannot create an unsafe management route.
func DirectCallKindsForConfig(cfg *Config) []string {
	seen := make(map[string]bool, len(DirectCallKinds))
	result := make([]string, 0, len(DirectCallKinds))
	for _, kind := range DirectCallKinds {
		kind = normalizeDirectCallKind(kind)
		if kind == "" || seen[kind] {
			continue
		}
		seen[kind] = true
		result = append(result, kind)
	}
	var dynamic []string
	if cfg != nil {
		for _, provider := range cfg.OpenAICompatibility {
			kind := normalizeDirectCallKind(provider.ProviderType)
			if kind == "" {
				kind = "openai"
			}
			if !isValidDirectCallKind(kind) || seen[kind] {
				continue
			}
			seen[kind] = true
			dynamic = append(dynamic, kind)
		}
	}
	sort.Strings(dynamic)
	return append(result, dynamic...)
}

func normalizeDirectCallKind(kind string) string {
	return strings.ToLower(strings.TrimSpace(kind))
}

func isValidDirectCallKind(kind string) bool {
	if kind == "" {
		return false
	}
	for _, r := range kind {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			continue
		}
		return false
	}
	return true
}

func IsDirectCallKind(kind string) bool {
	kind = normalizeDirectCallKind(kind)
	for _, candidate := range DirectCallKinds {
		if kind == normalizeDirectCallKind(candidate) {
			return true
		}
	}
	return false
}

func IsDirectCallKindForConfig(cfg *Config, kind string) bool {
	kind = normalizeDirectCallKind(kind)
	if !isValidDirectCallKind(kind) {
		return false
	}
	for _, candidate := range DirectCallKindsForConfig(cfg) {
		if candidate == kind {
			return true
		}
	}
	return false
}

// DirectCallCategoryEnabled returns the category switch without consulting
// credentials or taking a request-path lock. Explicit values always win. For
// compatibility, an omitted value preserves an already configured legacy
// direct-call chain/order for existing categories; a newly discovered brand
// with no legacy direct-call configuration stays off. DeepSeek is deliberately
// opt-in even when an old chain is present. This keeps ordinary provider
// routes from being hijacked merely because a model appears in a catalog,
// while retaining the pre-gate behavior for configured direct-call mouths.
func DirectCallCategoryEnabled(cfg *Config, kind string) bool {
	kind = normalizeDirectCallKind(kind)
	if cfg == nil || !IsDirectCallKindForConfig(cfg, kind) {
		return false
	}
	if value, ok := cfg.DirectCallEnabled[strings.ToLower(strings.TrimSpace(kind))]; ok {
		return value
	}
	if kind == "deepseek" {
		return false
	}
	return hasLegacyDirectCallConfig(cfg, kind)
}

// hasLegacyDirectCallConfig identifies configurations written before the
// category-level switch was introduced. The old route was opt-in through a
// per-model fallback map or an explicit channel order. Do not infer enablement
// from the mere presence of provider models: those models may belong to the
// ordinary provider route and must remain untouched until an operator enables
// the virtual mouth.
func hasLegacyDirectCallConfig(cfg *Config, kind string) bool {
	for configuredKind := range cfg.DirectCallFallback {
		if normalizeDirectCallKind(configuredKind) == kind {
			return true
		}
	}
	if len(cfg.DirectCallOrder) == 0 {
		return false
	}
	for _, provider := range DirectCallProviders(cfg, kind) {
		if _, ok := cfg.DirectCallOrder[provider.ID]; ok {
			return true
		}
		if provider.LegacyID != "" {
			if _, ok := cfg.DirectCallOrder[provider.LegacyID]; ok {
				return true
			}
		}
	}
	return false
}

func DirectCallPublicModelID(model OpenAICompatibilityModel) string {
	if alias := strings.TrimSpace(model.Alias); alias != "" {
		return alias
	}
	return strings.TrimSpace(model.Name)
}

// DirectCallNativeAuthID mirrors the config synthesizer's stable auth identity.
// Occurrence disambiguates otherwise identical entries in their original order.
func DirectCallNativeAuthID(kind, apiKey, baseURL, proxyURL string, occurrence int) string {
	kind += ":apikey"
	h := sha256.New()
	_, _ = h.Write([]byte(kind))
	parts := []string{apiKey, baseURL}
	if strings.HasPrefix(kind, "vertex:") {
		parts = append(parts, proxyURL)
	}
	for _, part := range parts {
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(strings.TrimSpace(part)))
	}
	id := kind + ":" + hex.EncodeToString(h.Sum(nil))[:12]
	if occurrence > 0 {
		id += fmt.Sprintf("-%d", occurrence)
	}
	return id
}

func directCallCompatExecutor(name string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	if name == "" {
		return "openai-compatibility"
	}
	if name == "openai-compatibility" || strings.HasPrefix(name, "openai-compatible-") {
		return name
	}
	return "openai-compatible-" + name
}

type directCallModel interface {
	GetName() string
	GetAlias() string
}

func directCallModels[T directCallModel](models []T, _ string, excluded []string) []OpenAICompatibilityModel {
	result := make([]OpenAICompatibilityModel, 0, len(models))
	// An empty provider model list is intentionally empty. Static registry
	// metadata is not proof that this credential/channel currently serves a
	// model; advertising it would violate the official-directory intersection
	// contract and allow a request to select a phantom entry.
	for _, model := range models {
		result = append(result, OpenAICompatibilityModel{Name: model.GetName(), Alias: model.GetAlias()})
	}
	out := result[:0]
	for _, model := range result {
		blocked := false
		for _, pattern := range excluded {
			for _, id := range []string{model.Name, DirectCallPublicModelID(model)} {
				if match, _ := path.Match(strings.ToLower(pattern), strings.ToLower(id)); match {
					blocked = true
				}
			}
		}
		if !blocked && model.Name != "" {
			out = append(out, model)
		}
	}
	return out
}

// DirectCallProviders projects configured API providers, not OAuth card pools.
// Sort IDs never reorder the original config arrays or change their identities.
func DirectCallProviders(cfg *Config, kind string) []DirectCallProvider {
	result := []DirectCallProvider{}
	kind = normalizeDirectCallKind(kind)
	if cfg == nil || !IsDirectCallKindForConfig(cfg, kind) {
		return result
	}
	for i, p := range cfg.OpenAICompatibility {
		providerKind := strings.ToLower(strings.TrimSpace(p.ProviderType))
		if providerKind == "" {
			providerKind = "openai"
		}
		if providerKind != kind {
			continue
		}
		id := strings.TrimSpace(p.ProviderID)
		if id == "" {
			id = p.Name
		}
		legacyID := strings.TrimSpace(p.Name)
		if legacyID == id {
			legacyID = ""
		}
		result = append(result, DirectCallProvider{ID: id, LegacyID: legacyID, Name: p.Name, Kind: kind, Executor: directCallCompatExecutor(p.Name), Disabled: p.Disabled, Models: append([]OpenAICompatibilityModel(nil), p.Models...), SortID: i + 1, Source: "openai-compatibility", SourceIndex: i, EndpointType: p.EndpointType, Prefix: p.Prefix})
	}
	seen := map[string]int{}
	addNative := func(providerID, key, base, proxy, prefix, source string, index int, models []OpenAICompatibilityModel) {
		if strings.TrimSpace(key) == "" {
			return
		}
		baseID := DirectCallNativeAuthID(kind, key, base, proxy, 0)
		id := DirectCallNativeAuthID(kind, key, base, proxy, seen[baseID])
		seen[baseID]++
		name := kind
		if prefix != "" {
			name += " / " + prefix
		}
		if base != "" {
			if parsed, err := url.Parse(base); err == nil {
				parsed.User, parsed.RawQuery, parsed.Fragment = nil, "", ""
				name += " / " + parsed.String()
			}
		}
		stableID := strings.TrimSpace(providerID)
		if stableID == "" {
			stableID = id
		}
		legacyID := id
		if legacyID == stableID {
			legacyID = ""
		}
		result = append(result, DirectCallProvider{ID: stableID, LegacyID: legacyID, Name: name, Kind: kind, Executor: kind, AuthID: id, Models: models, SortID: len(cfg.OpenAICompatibility) + index + 1, Source: source, SourceIndex: index, Prefix: prefix})
	}
	switch kind {
	case "gemini":
		for i, p := range cfg.GeminiKey {
			addNative(p.ProviderID, p.APIKey, p.BaseURL, p.ProxyURL, p.Prefix, "gemini-api-key", i, directCallModels(p.Models, kind, p.ExcludedModels))
		}
	case "codex":
		for i, p := range cfg.CodexKey {
			addNative(p.ProviderID, p.APIKey, p.BaseURL, p.ProxyURL, p.Prefix, "codex-api-key", i, directCallModels(p.Models, kind, p.ExcludedModels))
		}
	case "claude":
		for i, p := range cfg.ClaudeKey {
			addNative(p.ProviderID, p.APIKey, p.BaseURL, p.ProxyURL, p.Prefix, "claude-api-key", i, directCallModels(p.Models, kind, p.ExcludedModels))
		}
	case "vertex":
		for i, p := range cfg.VertexCompatAPIKey {
			addNative(p.ProviderID, p.APIKey, p.BaseURL, p.ProxyURL, p.Prefix, "vertex-api-key", i, directCallModels(p.Models, kind, p.ExcludedModels))
		}
	}
	for i := range result {
		if id, exists := cfg.DirectCallOrder[result[i].ID]; exists {
			result[i].SortID = id
		} else if result[i].LegacyID != "" {
			// Preserve ordering written before persistent provider IDs were
			// introduced; a later explicit save rewrites it under the stable ID.
			if id, exists := cfg.DirectCallOrder[result[i].LegacyID]; exists {
				result[i].SortID = id
			}
		}
	}
	sort.SliceStable(result, func(i, j int) bool {
		if result[i].SortID == result[j].SortID {
			return result[i].ID < result[j].ID
		}
		return result[i].SortID < result[j].SortID
	})
	return result
}

// DirectCallAllProviders returns one immutable catalogue for hierarchy steps.
// A chain is stored under the public model's category, but its later steps may
// intentionally use another configured vendor.  Provider IDs are persistent
// and globally unique, so the runtime can resolve those steps without taking a
// request-path configuration lock.
func DirectCallAllProviders(cfg *Config) []DirectCallProvider {
	if cfg == nil {
		return nil
	}
	result := make([]DirectCallProvider, 0)
	seen := make(map[string]bool)
	for _, kind := range DirectCallKindsForConfig(cfg) {
		for _, provider := range DirectCallProviders(cfg, kind) {
			if provider.ID == "" || seen[provider.ID] {
				continue
			}
			seen[provider.ID] = true
			result = append(result, provider)
		}
	}
	sort.SliceStable(result, func(i, j int) bool {
		if result[i].Kind != result[j].Kind {
			return result[i].Kind < result[j].Kind
		}
		if result[i].SortID != result[j].SortID {
			return result[i].SortID < result[j].SortID
		}
		return result[i].ID < result[j].ID
	})
	return result
}

func DirectCallModelIDs(cfg *Config, kind string) []string {
	seen := map[string]bool{}
	for _, p := range DirectCallProviders(cfg, kind) {
		for _, m := range p.Models {
			if id := DirectCallPublicModelID(m); id != "" {
				seen[id] = true
			}
		}
	}
	ids := make([]string, 0, len(seen))
	for id := range seen {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}
