package auth

import (
	"sort"
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/thinking"
	ce "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/executor"
)

// Keep xAI/Grok distinct from generic OpenAI-compatible providers.  The
// transport may be identical, but public model identity, chain configuration,
// health and billing are brand/model scoped and must not cross over.
var directCallKinds = []string{"gemini", "codex", "claude", "vertex", "openai", "xai", "glm", "deepseek"}

type directRoutingEntry struct {
	kind        string
	model       string
	channels    []config.DirectCallProvider
	allChannels []config.DirectCallProvider
	chain       config.DirectCallChain
}

// directRoutingModelKey keeps a public model scoped to the provider kind that
// declared it.  A model name is not a globally unique brand identity: GLM,
// DeepSeek and OpenAI-compatible channels may legitimately expose the same
// alias.  Keeping the kind in the immutable routing key prevents one brand's
// chain from becoming the other brand's direct-call mouth.
type directRoutingModelKey struct {
	kind  string
	model string
}

type directRoutingSnapshot struct {
	imageTargets map[string]imageUpstream
	byModel      map[directRoutingModelKey]directRoutingEntry
	// allProviders is used only by explicit hierarchy chains.  It includes
	// every configured category so a GLM entry can intentionally fall back to
	// a DeepSeek, Gemini, GPT, or other provider without a provider-specific
	// fallback branch.
	allProviders []config.DirectCallProvider
	// modelKeys is the immutable index used on the request path.  It avoids a
	// full snapshot scan for every request when many provider channels are
	// configured.
	modelKeys        map[string][]directRoutingModelKey
	aliases          map[string]directRoutingModelKey
	ambiguousAliases map[string]bool
	enabled          map[string]bool
}

// Built only on config publication. Requests never scan credentials or take a
// manager, scheduler, admission or persistence lock to resolve their entry.
func (m *Manager) configureDirectCallRouting(cfg *config.Config) {
	snapshot := &directRoutingSnapshot{byModel: map[directRoutingModelKey]directRoutingEntry{}, modelKeys: map[string][]directRoutingModelKey{}, aliases: map[string]directRoutingModelKey{}, ambiguousAliases: map[string]bool{}, enabled: map[string]bool{}, allProviders: config.DirectCallAllProviders(cfg)}
	snapshot.imageTargets = configuredImageUpstreams(cfg, snapshot.allProviders)
	for _, kind := range config.DirectCallKindsForConfig(cfg) {
		snapshot.enabled[kind] = config.DirectCallCategoryEnabled(cfg, kind)
		providers := config.DirectCallProviders(cfg, kind)
		byModel := map[string][]config.DirectCallProvider{}
		for _, p := range providers {
			for _, model := range p.Models {
				id := config.DirectCallPublicModelID(model)
				byModel[id] = append(byModel[id], p)
			}
		}
		for id, channels := range byModel {
			sort.SliceStable(channels, func(i, j int) bool {
				if channels[i].SortID != channels[j].SortID {
					return channels[i].SortID < channels[j].SortID
				}
				return channels[i].ID < channels[j].ID
			})
			chain := cfg.DirectCallFallback[kind][id]
			chain.Steps = append([]config.DirectCallStep(nil), chain.Steps...)
			// Pool provider IDs became persistent after the original direct-call
			// chains were introduced. Accept a legacy channel name/derived native
			// auth ID while rebuilding the immutable request snapshot, but always
			// execute and health-account against the stable ID.
			for i := range chain.Steps {
				for _, provider := range snapshot.allProviders {
					if chain.Steps[i].Provider == provider.LegacyID {
						chain.Steps[i].Provider = provider.ID
						break
					}
				}
			}
			key := directRoutingModelKey{kind: kind, model: id}
			snapshot.byModel[key] = directRoutingEntry{kind: kind, model: id, channels: channels, allChannels: providers, chain: chain}
			snapshot.modelKeys[id] = append(snapshot.modelKeys[id], key)
		}
	}
	for model := range snapshot.modelKeys {
		sort.Slice(snapshot.modelKeys[model], func(i, j int) bool {
			return snapshot.modelKeys[model][i].kind < snapshot.modelKeys[model][j].kind
		})
	}
	// Prefixes remain accepted for old clients, but are not separate public mouths.
	for _, kind := range config.DirectCallKindsForConfig(cfg) {
		for _, p := range config.DirectCallProviders(cfg, kind) {
			if p.Prefix == "" {
				continue
			}
			for _, model := range p.Models {
				id := config.DirectCallPublicModelID(model)
				key := directRoutingModelKey{kind: kind, model: id}
				if _, exists := snapshot.byModel[key]; exists {
					alias := p.Prefix + "/" + id
					// A prefix must identify exactly one kind.  If two kinds reuse
					// it, leave the alias unresolved rather than routing to either
					// brand nondeterministically.
					if snapshot.ambiguousAliases[alias] {
						continue
					}
					if previous, exists := snapshot.aliases[alias]; exists && previous != key {
						delete(snapshot.aliases, alias)
						snapshot.ambiguousAliases[alias] = true
						continue
					}
					snapshot.aliases[alias] = key
				}
			}
		}
	}
	m.directRouting.Store(snapshot)
}

func (m *Manager) directCallPlan(providers []string, req ce.Request, opts ce.Options) *directCallPlan {
	return m.directCallPlanFor(providers, req, opts, nil)
}

func (m *Manager) directCallPlanFor(providers []string, req ce.Request, opts ce.Options, image *imageRoute) *directCallPlan {
	// A direct virtual-channel route is only valid for an ordinary request.
	// Explicit pool/pinned/evaluation metadata belongs to the native card
	// scheduler; allowing the direct route to consume it would bypass package,
	// evaluation, or scheduling-lock isolation before the scheduler can prove
	// the selected card.  The metadata is server-produced (not a client
	// authorization surface), so this check remains a cheap read-only fence.
	if directCallDedicatedContext(opts) {
		return nil
	}
	purpose := opts.Headers.Get("X-Aiot-Call-Purpose")
	if primaryFallbackAttempted(opts) || purpose == "fallback" || purpose == "assistant" {
		return nil
	}
	snapshot := m.directRouting.Load()
	if image != nil {
		snapshot = image.snapshot
	}
	if snapshot == nil {
		return nil
	}
	model := thinking.ParseSuffix(req.Model).ModelName
	var keys []directRoutingModelKey
	if alias, ok := snapshot.aliases[model]; ok && !snapshot.ambiguousAliases[model] {
		keys = []directRoutingModelKey{alias}
	} else {
		keys = append(keys, snapshot.modelKeys[model]...)
	}
	if len(keys) == 0 {
		return nil
	}
	// Registry provider IDs are the only trusted request-side brand hint.  A
	// model exposed by more than one kind is ambiguous when the caller did not
	// carry a matching provider, so fail closed instead of borrowing a chain.
	providerSet := make(map[string]bool, len(providers))
	for _, provider := range providers {
		providerSet[provider] = true
	}
	entries := make([]directRoutingEntry, 0, len(keys))
	for _, key := range keys {
		entry, exists := snapshot.byModel[key]
		if !exists {
			continue
		}
		if image != nil {
			eligible := make([]config.DirectCallProvider, 0, len(entry.channels))
			for _, channel := range entry.channels {
				if image.permitsModel(channel.ID, entry.model) {
					eligible = append(eligible, channel)
				}
			}
			if len(eligible) == 0 {
				continue
			}
			entry.channels = eligible
		}
		if len(providerSet) > 0 {
			matched := false
			for _, channel := range entry.channels {
				if providerSet[channel.Executor] {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
		}
		entries = append(entries, entry)
	}
	if len(entries) != 1 {
		return nil
	}
	if !snapshot.enabled[entries[0].kind] {
		return nil
	}
	// A configured model owns a single public entry. An enabled explicit chain
	// takes precedence; otherwise matching channels compete by sort ID.
	var selected *directRoutingEntry
	if entries[0].chain.Enabled {
		selected = &entries[0]
	}
	path, _ := opts.Metadata[ce.RequestPathMetadataKey].(string)
	uncommitted := opts.Headers.Get("X-Aiot-Uncommitted-Round") == "v1" && opts.Headers.Get("X-CodexPP-Smart-Scheduling") != "disabled"
	plan := &directCallPlan{private: strings.Contains(path, "/private-round/") || uncommitted, provisional: uncommitted,
		entryOnly: image != nil || opts.Headers.Get("X-CodexPP-Smart-Scheduling") == "disabled"}
	if selected != nil {
		plan.kind = selected.kind
		plan.steps = append([]config.DirectCallStep(nil), selected.chain.Steps...)
		if image != nil {
			steps := plan.steps[:0]
			for _, step := range plan.steps {
				if image.permitsModel(step.Provider, step.Model) {
					steps = append(steps, step)
				}
			}
			plan.steps = steps
		}
		plan.providers = append([]config.DirectCallProvider(nil), snapshot.allProviders...)
		return plan
	}
	var chosen *config.DirectCallProvider
	entry := entries[0]
	for i := range entry.channels {
		channel := &entry.channels[i]
		if channel.Disabled || !m.DirectCallProviderAvailable(channel.ID) {
			continue
		}
		if chosen == nil || channel.SortID < chosen.SortID || (channel.SortID == chosen.SortID && channel.ID < chosen.ID) {
			chosen = channel
			plan.kind = entry.kind
		}
	}
	if chosen != nil {
		plan.providers = []config.DirectCallProvider{*chosen}
		for _, configured := range chosen.Models {
			if config.DirectCallPublicModelID(configured) == entry.model {
				plan.steps = []config.DirectCallStep{{Provider: chosen.ID, Model: configured.Name}}
				break
			}
		}
	}
	return plan
}

func directCallDedicatedContext(opts ce.Options) bool {
	if opts.Metadata == nil {
		return false
	}
	if group, _ := opts.Metadata[ce.CredentialGroupMetadataKey].(string); strings.TrimSpace(group) != "" {
		// This includes signed timed/package groups and ordinary named pools. A
		// fixed pool must remain in the native scheduler rather than borrowing a
		// virtual mouth.
		return true
	}
	for _, key := range []string{ce.PinnedAuthMetadataKey, ce.SelectedAuthMetadataKey} {
		if value, ok := opts.Metadata[key].(string); ok && strings.TrimSpace(value) != "" {
			return true
		}
	}
	for _, key := range []string{admissionEvaluationOnlyKey, AttributeSchedulingLock, evaluationKey, timedPoolKey, timedPoolShareOrdinaryKey} {
		if enabled, ok := opts.Metadata[key].(bool); ok && enabled {
			return true
		}
	}
	return false
}

// Used only when prefix-only registry entries leave the canonical public model
// without a provider registration. Executor selection still enforces real auth.
func (m *Manager) DirectCallModelProviders(model string) []string {
	snapshot := m.directRouting.Load()
	if snapshot == nil {
		return nil
	}
	model = thinking.ParseSuffix(model).ModelName
	onlyKind := ""
	if alias, ok := snapshot.aliases[model]; ok && !snapshot.ambiguousAliases[model] {
		model, onlyKind = alias.model, alias.kind
	}
	providers := []string{}
	seen := map[string]bool{}
	keys := make([]directRoutingModelKey, 0, len(snapshot.byModel))
	for _, key := range snapshot.modelKeys[model] {
		if onlyKind != "" && key.kind != onlyKind {
			continue
		}
		// Map iteration order must not leak into the public provider list.  The
		// registry uses this list as a routing hint, so keep kind/model ordering
		// stable even when several brands expose the same public model ID.
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].kind != keys[j].kind {
			return keys[i].kind < keys[j].kind
		}
		return keys[i].model < keys[j].model
	})
	for _, key := range keys {
		entry := snapshot.byModel[key]
		for _, p := range entry.channels {
			if !p.Disabled && !seen[p.Executor] {
				seen[p.Executor] = true
				providers = append(providers, p.Executor)
			}
		}
	}
	return providers
}

// Keep one model entry independent of the number of channels and aliases.
// Routing uses the same canonical ID; registry credentials remain registered so
// per-channel fallback and admission are still available internally.
func (m *Manager) DirectCallPublicModels(models []map[string]any) []map[string]any {
	snapshot := m.directRouting.Load()
	if snapshot == nil {
		return models
	}
	result := make([]map[string]any, 0, len(models))
	seen := map[string]bool{}
	for _, row := range models {
		id, _ := row["id"].(string)
		if strings.TrimSpace(id) == "" {
			result = append(result, row)
			continue
		}
		canonical := id
		alias, isAlias := snapshot.aliases[id]
		if isAlias {
			canonical = alias.model
		}
		activeKinds := 0
		for _, key := range snapshot.modelKeys[canonical] {
			if snapshot.enabled[key.kind] {
				activeKinds++
			}
		}
		if !isAlias && activeKinds > 1 {
			// The registry does not carry provider-kind provenance in a model
			// row. Publishing one arbitrary row here would make an ambiguous
			// cross-brand model appear routable and let the request path choose
			// the wrong billing/health chain. Require a configured prefix alias
			// (which carries the kind) instead.
			continue
		}
		publicID := canonical
		if isAlias && activeKinds > 1 {
			// A prefixed alias is the only unambiguous public mouth while two
			// categories expose the same canonical model ID.
			publicID = id
		}
		if seen[publicID] {
			continue
		}
		seen[publicID] = true
		copy := make(map[string]any, len(row))
		for k, v := range row {
			copy[k] = v
		}
		copy["id"] = publicID
		result = append(result, copy)
	}
	return result
}
