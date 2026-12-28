// Package poolrouting compiles exact pool bindings into finite, immutable plans.
// Compilation belongs to configuration publication, never request selection.
package poolrouting

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/poolcatalog"
)

type Pool string

const (
	Owned   Pool = "owned"
	Virtual Pool = "virtual"
)

// Stage contains physical execution identity, not a reference to another plan.
type Stage struct {
	Configured       bool      `json:"configured,omitempty"`
	Pool             Pool      `json:"pool"`
	ProviderID       string    `json:"provider_id"`
	UpstreamModel    string    `json:"upstream_model"`
	ActualModel      string    `json:"actual_model"`
	BillingModel     string    `json:"billing_model"`
	PriceRevision    string    `json:"price_revision,omitempty"`
	EvidenceRevision string    `json:"evidence_revision,omitempty"`
	ExpiresAt        time.Time `json:"expires_at,omitempty"`
}

type entry struct {
	virtualID string
	mode      string
	ordered   bool
	stages    []Stage
}

// Snapshot's maps and slices are private. Plans are copied on lookup, so a
// request cannot mutate the publication used by another request.
type Snapshot struct {
	revision string
	virtual  map[string]entry
	owned    map[[2]string]entry
}

type Plan struct {
	Revision          string  `json:"revision"`
	RequestedPool     Pool    `json:"requested_pool"`
	RequestedProvider string  `json:"requested_provider,omitempty"`
	RequestedModel    string  `json:"requested_model"`
	VirtualModelID    string  `json:"virtual_model_id,omitempty"`
	Mode              string  `json:"mode"`
	Ordered           bool    `json:"ordered"`
	SuspensionReason  string  `json:"suspension_reason,omitempty"`
	Stages            []Stage `json:"stages"`
}

// Compile rejects partial catalogs and does not substitute a model or provider.
// The caller keeps the last valid snapshot when compilation fails.
func Compile(cfg *config.PoolRoutingConfig, catalog poolcatalog.Snapshot) (*Snapshot, error) {
	if err := poolcatalog.Validate(cfg, catalog); err != nil {
		return nil, err
	}
	s := &Snapshot{virtual: map[string]entry{}, owned: map[[2]string]entry{}}
	if cfg == nil {
		return s, nil
	}
	models := map[[2]string]poolcatalog.Model{}
	for _, p := range catalog.Providers {
		for _, m := range p.Models {
			models[[2]string{p.ID, m.UpstreamModel}] = m
		}
	}
	byID := map[string]entry{}
	for _, v := range cfg.VirtualModels {
		effectiveSteps, chainEnabled := poolcatalog.EffectiveVirtualSteps(v, catalog)
		e := entry{virtualID: v.ID, mode: "direct", ordered: v.OrderedFallbackEnabled || chainEnabled}
		for _, step := range effectiveSteps {
			m := models[[2]string{step.ProviderID, step.UpstreamModel}]
			if m.CanonicalModel == "" || m.BillingModel == "" || (!m.Configured && m.ExpiresAt.IsZero()) {
				return nil, fmt.Errorf("pool route %s lacks bounded exact execution evidence", v.ID)
			}
			e.stages = append(e.stages, Stage{Configured: m.Configured, Pool: Virtual, ProviderID: step.ProviderID, UpstreamModel: step.UpstreamModel, ActualModel: m.CanonicalModel, BillingModel: m.BillingModel, PriceRevision: m.PriceRevision, EvidenceRevision: m.EvidenceRevision, ExpiresAt: m.ExpiresAt})
		}
		if !e.ordered {
			sort.SliceStable(e.stages, func(i, j int) bool {
				a, b := e.stages[i], e.stages[j]
				if cfg.ProviderOrder[a.ProviderID] != cfg.ProviderOrder[b.ProviderID] {
					return cfg.ProviderOrder[a.ProviderID] < cfg.ProviderOrder[b.ProviderID]
				}
				if a.ProviderID != b.ProviderID {
					return a.ProviderID < b.ProviderID
				}
				return a.UpstreamModel < b.UpstreamModel
			})
		}
		s.virtual[v.PublicModel], byID[v.ID] = e, e
	}
	for _, b := range cfg.OwnedBindings {
		// Retain disabled bindings as explicit tombstones. Migration must never
		// interpret an unchecked model as permission to revive legacy gpt-*.
		e := byID[b.VirtualModelID]
		e.mode = b.Mode
		if !b.Enabled {
			e.mode = "disabled"
		}
		s.owned[[2]string{b.OwnedProvider, b.OwnedModel}] = e
	}
	// A refreshed observation changes its lease, not routing identity. Do not
	// revoke signed in-flight work every time the control plane renews evidence.
	type identity struct{ Provider, Upstream, Actual, Billing, Price string }
	identities := make([]identity, 0)
	for _, v := range cfg.VirtualModels {
		for _, stage := range byID[v.ID].stages {
			identities = append(identities, identity{stage.ProviderID, stage.UpstreamModel, stage.ActualModel, stage.BillingModel, stage.PriceRevision})
		}
	}
	raw, err := json.Marshal(struct {
		Config     *config.PoolRoutingConfig
		Identities []identity
	}{cfg, identities})
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(raw)
	s.revision = hex.EncodeToString(sum[:])
	return s, nil
}

func (s *Snapshot) Revision() string {
	if s == nil {
		return ""
	}
	return s.revision
}

func (s *Snapshot) Entries() []ManifestEntry {
	if s == nil {
		return nil
	}
	out := make([]ManifestEntry, 0, len(s.virtual)+len(s.owned))
	for model := range s.virtual {
		out = append(out, ManifestEntry{Pool: Virtual, Model: model})
	}
	for key := range s.owned {
		out = append(out, ManifestEntry{Pool: Owned, Provider: key[0], Model: key[1]})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Pool != out[j].Pool {
			return out[i].Pool < out[j].Pool
		}
		if out[i].Provider != out[j].Provider {
			return out[i].Provider < out[j].Provider
		}
		return out[i].Model < out[j].Model
	})
	return out
}

// ManifestEntries returns the physical virtual-stage identities that New API
// needs to verify a canonical-to-billing mapping. Entries intentionally stays
// the public-directory projection above; changing it would hide the public
// virtual model from the client model list. A signed manifest is a separate
// control-plane projection and therefore carries each exact stage identity.
func (s *Snapshot) ManifestEntries() []ManifestEntry {
	if s == nil {
		return nil
	}
	// The receiver indexes proof entries by canonical model. Multiple physical
	// channels may serve the same exact mapping, so provider identity is not a
	// duplicate key here; conflicting billing proofs remain separate and are
	// rejected by the receiver rather than silently overwritten.
	type manifestIdentity struct {
		pool                  Pool
		model, billing, price string
	}
	byIdentity := map[manifestIdentity]ManifestEntry{}
	for _, e := range s.virtual {
		for _, stage := range e.stages {
			entry := ManifestEntry{Pool: Virtual, Provider: stage.ProviderID, Model: stage.ActualModel}
			if stage.ActualModel != stage.BillingModel && stage.BillingModel != "" && stage.PriceRevision != "" {
				entry.BillingModel = stage.BillingModel
				entry.PriceRevision = stage.PriceRevision
			}
			identity := manifestIdentity{entry.Pool, entry.Model, entry.BillingModel, entry.PriceRevision}
			if current, ok := byIdentity[identity]; !ok || entry.Provider < current.Provider {
				byIdentity[identity] = entry
			}
		}
	}
	for key := range s.owned {
		entry := ManifestEntry{Pool: Owned, Provider: key[0], Model: key[1]}
		identity := manifestIdentity{entry.Pool, entry.Model, entry.BillingModel, entry.PriceRevision}
		byIdentity[identity] = entry
	}
	out := make([]ManifestEntry, 0, len(byIdentity))
	for _, entry := range byIdentity {
		out = append(out, entry)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Pool != out[j].Pool {
			return out[i].Pool < out[j].Pool
		}
		if out[i].Provider != out[j].Provider {
			return out[i].Provider < out[j].Provider
		}
		if out[i].Model != out[j].Model {
			return out[i].Model < out[j].Model
		}
		if out[i].BillingModel != out[j].BillingModel {
			return out[i].BillingModel < out[j].BillingModel
		}
		return out[i].PriceRevision < out[j].PriceRevision
	})
	return out
}

// Lookup is O(1) plus at most 16 physical stages. The pool is resolved by the
// caller from authenticated registry identity, never guessed from a model name.
func (s *Snapshot) Lookup(pool Pool, provider, model string) (Plan, bool) {
	if s == nil {
		return Plan{}, false
	}
	var e entry
	var ok bool
	switch pool {
	case Virtual:
		e, ok = s.virtual[model]
	case Owned:
		e, ok = s.owned[[2]string{provider, model}]
	default:
		return Plan{}, false
	}
	if !ok {
		return Plan{}, false
	}
	p := Plan{Revision: s.revision, RequestedPool: pool, RequestedProvider: provider, RequestedModel: model, VirtualModelID: e.virtualID, Mode: e.mode, Ordered: e.ordered}
	owned := Stage{Pool: Owned, ProviderID: provider, UpstreamModel: model, ActualModel: model, BillingModel: model}
	if pool == Owned && (e.mode == "fallback" || e.mode == "disabled") {
		p.Stages = append(p.Stages, owned)
	}
	if e.mode != "disabled" {
		p.Stages = append(p.Stages, e.stages...)
	}
	if pool == Owned && e.mode == "prepend" {
		p.Stages = append(p.Stages, owned)
	}
	return p, true
}

// Suspend preserves the exact binding and its revision while executing only
// its owned entry. An isolated request must not fall through to legacy fallback.
func (p Plan) Suspend(reason string) Plan {
	p.Stages = append([]Stage(nil), p.Stages...)
	if p.RequestedPool != Owned {
		return p
	}
	p.SuspensionReason = reason
	p.Stages = []Stage{{Pool: Owned, ProviderID: p.RequestedProvider, UpstreamModel: p.RequestedModel, ActualModel: p.RequestedModel, BillingModel: p.RequestedModel}}
	return p
}
