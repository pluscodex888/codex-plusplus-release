package poolcatalog

import (
	"slices"
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/config"
)

// DirectCallChainForModel finds the one enabled direct-call chain that owns a
// configured physical model.  The first physical provider/model is preferred
// when the same public alias exists in more than one category; otherwise a
// unique enabled alias is accepted.  This keeps pool routing tied to the
// exact selected channel rather than guessing from a model name alone.
func DirectCallChainForModel(cfg *config.Config, providerID, upstreamModel, publicModel string) (DirectCallChainInfo, bool) {
	if cfg == nil || strings.TrimSpace(providerID) == "" || strings.TrimSpace(upstreamModel) == "" {
		return DirectCallChainInfo{}, false
	}
	all := config.DirectCallAllProviders(cfg)
	byID := make(map[string]config.DirectCallProvider, len(all)*2)
	for _, provider := range all {
		byID[provider.ID] = provider
		if provider.LegacyID != "" {
			byID[provider.LegacyID] = provider
		}
	}
	keys := []string{}
	seenKey := map[string]bool{}
	for _, key := range []string{strings.TrimSpace(publicModel), strings.TrimSpace(upstreamModel)} {
		if key != "" && !seenKey[key] {
			seenKey[key] = true
			keys = append(keys, key)
		}
	}
	// Direct-call category order is stable for built-ins and sorted for dynamic
	// compatible brands, so the returned choice is deterministic.
	type candidate struct {
		kind  string
		model string
		chain config.DirectCallChain
	}
	var candidates []candidate
	for _, kind := range config.DirectCallKindsForConfig(cfg) {
		if !config.DirectCallCategoryEnabled(cfg, kind) {
			continue
		}
		group := cfg.DirectCallFallback[kind]
		for _, key := range keys {
			chain, ok := group[key]
			if !ok || !chain.Enabled || len(chain.Steps) == 0 {
				continue
			}
			chain = config.CanonicalizeDirectCallChain(chain, all)
			candidates = append(candidates, candidate{kind: kind, model: key, chain: chain})
		}
	}
	if len(candidates) == 0 {
		return DirectCallChainInfo{}, false
	}
	// Prefer a chain whose configured entry is exactly this pool step.  This is
	// the disambiguator for shared aliases across provider categories.
	chosen := -1
	for i, item := range candidates {
		step := item.chain.Steps[0]
		if step.Provider == providerID && step.Model == upstreamModel {
			if chosen >= 0 {
				// Two exact enabled chains would make the pool entry ambiguous;
				// fail closed instead of silently selecting one.
				return DirectCallChainInfo{}, false
			}
			chosen = i
		}
	}
	if chosen < 0 {
		// A chain is attached only to its exact physical entry.  A shared
		// public alias on another provider must remain a standalone model.
		return DirectCallChainInfo{}, false
	}
	item := candidates[chosen]
	info := DirectCallChainInfo{Kind: item.kind, PublicModel: item.model, Steps: make([]DirectCallChainStepInfo, 0, len(item.chain.Steps))}
	for _, step := range item.chain.Steps {
		provider, ok := byID[step.Provider]
		if !ok || provider.ID == "" {
			return DirectCallChainInfo{}, false
		}
		found := false
		public := ""
		for _, model := range provider.Models {
			if model.Name == step.Model {
				found, public = true, config.DirectCallPublicModelID(model)
				break
			}
		}
		if !found {
			return DirectCallChainInfo{}, false
		}
		if info.EntryProviderID == "" {
			info.EntryProviderID, info.EntryModel = provider.ID, step.Model
		}
		info.Steps = append(info.Steps, DirectCallChainStepInfo{ProviderID: provider.ID, ProviderName: provider.Name, Kind: provider.Kind, Model: step.Model, PublicModel: public})
	}
	return info, true
}

// EffectiveVirtualSteps returns the physical route that a virtual entry owns.
// An enabled direct-call chain on the first configured step is authoritative:
// its ordered steps are placed first, followed by any explicitly configured
// pool steps that are not already in the chain.  The bool reports whether the
// chain supplied the route order.
func EffectiveVirtualSteps(v config.PoolVirtualModel, snapshot Snapshot) ([]config.PoolVirtualStep, bool) {
	steps := append([]config.PoolVirtualStep(nil), v.Steps...)
	if ref := v.DirectCall; ref != nil {
		route := snapshot.DirectRoutes[ref.Kind][ref.Model]
		if len(route) == 0 {
			return nil, false
		}
		result := append([]config.PoolVirtualStep(nil), route...)
		for _, extra := range steps {
			if !slices.Contains(result, extra) {
				result = append(result, extra)
			}
		}
		return result, true
	}
	if len(steps) == 0 {
		return steps, false
	}
	var first Model
	found := false
	for _, provider := range snapshot.Providers {
		if provider.ID != steps[0].ProviderID {
			continue
		}
		for _, model := range provider.Models {
			if model.UpstreamModel == steps[0].UpstreamModel {
				first, found = model, true
				break
			}
		}
		break
	}
	if !found || first.DirectCallChain == nil || len(first.DirectCallChain.Steps) == 0 {
		return steps, false
	}
	chain := first.DirectCallChain
	if chain.Steps[0].ProviderID != steps[0].ProviderID || chain.Steps[0].Model != steps[0].UpstreamModel {
		return steps, false
	}
	result := make([]config.PoolVirtualStep, 0, len(chain.Steps)+len(steps)-1)
	seen := make(map[config.PoolVirtualStep]bool, len(chain.Steps)+len(steps)-1)
	for _, chainStep := range chain.Steps {
		step := config.PoolVirtualStep{ProviderID: chainStep.ProviderID, UpstreamModel: chainStep.Model}
		if seen[step] {
			continue
		}
		seen[step] = true
		result = append(result, step)
	}
	for _, step := range steps[1:] {
		if seen[step] {
			continue
		}
		seen[step] = true
		result = append(result, step)
	}
	return result, true
}

// annotateDirectCallChains adds route labels to the management catalog after
// all configured model aliases have been assembled.  Catalog revisions then
// change when a chain is enabled/disabled, causing stale pool editors to
// reload instead of silently saving the old route.
func annotateDirectCallChains(cfg *config.Config, snapshot *Snapshot) {
	if cfg == nil || snapshot == nil {
		return
	}
	snapshot.DirectRoutes = DirectRoutes(cfg)
	for pi := range snapshot.Providers {
		provider := &snapshot.Providers[pi]
		for mi := range provider.Models {
			model := &provider.Models[mi]
			model.RouteKind = "single_model"
			if chain, ok := DirectCallChainForModel(cfg, provider.ID, model.UpstreamModel, model.PublicModel); ok {
				copy := chain
				copy.Steps = append([]DirectCallChainStepInfo(nil), chain.Steps...)
				model.RouteKind = "channel_chain"
				model.DirectCallChain = &copy
			}
		}
	}
}

// DirectRoutes resolves named direct-call entries for a single configuration publication.
func DirectRoutes(cfg *config.Config) map[string]map[string][]config.PoolVirtualStep {
	// Use the same category, public aliases and provider order as the direct-call editor.
	routesByKind := make(map[string]map[string][]config.PoolVirtualStep)
	all := config.DirectCallAllProviders(cfg)
	for _, kind := range config.DirectCallKindsForConfig(cfg) {
		routes := make(map[string][]config.PoolVirtualStep)
		for _, p := range config.DirectCallProviders(cfg, kind) {
			if p.Disabled {
				continue
			}
			for _, m := range p.Models {
				alias := config.DirectCallPublicModelID(m)
				if len(routes[alias]) == 0 {
					routes[alias] = []config.PoolVirtualStep{{ProviderID: p.ID, UpstreamModel: m.Name}}
				}
			}
		}
		if config.DirectCallCategoryEnabled(cfg, kind) {
			for alias, chain := range cfg.DirectCallFallback[kind] {
				if !chain.Enabled {
					continue
				}
				route := make([]config.PoolVirtualStep, 0, len(chain.Steps))
				for _, step := range config.CanonicalizeDirectCallChain(chain, all).Steps {
					route = append(route, config.PoolVirtualStep{ProviderID: step.Provider, UpstreamModel: step.Model})
				}
				routes[alias] = route
			}
		}
		if len(routes) != 0 {
			routesByKind[kind] = routes
		}
	}
	return routesByKind
}
