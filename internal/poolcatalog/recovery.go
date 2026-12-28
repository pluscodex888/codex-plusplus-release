package poolcatalog

import (
	"sort"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/poolproof"
)

// AcceptedModel is a durable record of an exact, configured step which passed
// the ordinary catalog gate. It is not a model entitlement or a price snapshot.
type AcceptedModel struct {
	ProviderID, UpstreamModel, ConfigFingerprint      string
	CanonicalModel, Brand, WireProtocol, BillingModel string
	Capabilities                                      []string
	EvidenceRevision                                  string
}

func AcceptedModels(cfg *config.Config, catalog Snapshot, evidence []ModelEvidence) []AcceptedModel {
	if cfg == nil || cfg.PoolRouting == nil {
		return nil
	}
	configured := map[[2]string]bool{}
	for _, model := range cfg.PoolRouting.VirtualModels {
		for _, step := range model.Steps {
			configured[[2]string{step.ProviderID, step.UpstreamModel}] = true
		}
	}
	observed := map[[2]string]ModelEvidence{}
	for _, e := range evidence {
		observed[[2]string{e.ProviderID, e.UpstreamModel}] = e
	}
	var out []AcceptedModel
	for _, provider := range catalog.Providers {
		for _, model := range provider.Models {
			key := [2]string{provider.ID, model.UpstreamModel}
			e, ok := observed[key]
			if !configured[key] || !model.Selectable || !ok || e.ConfigFingerprint != ProviderFingerprint(cfg, provider.ID) {
				continue
			}
			out = append(out, AcceptedModel{ProviderID: provider.ID, UpstreamModel: model.UpstreamModel, ConfigFingerprint: e.ConfigFingerprint, CanonicalModel: model.CanonicalModel, Brand: model.Brand, WireProtocol: provider.WireProtocol, BillingModel: model.BillingModel, Capabilities: append([]string(nil), model.Capabilities...), EvidenceRevision: model.EvidenceRevision})
		}
	}
	return out
}

type RecoveryCheck struct {
	Eligible     bool
	Reason       string
	ExpiresAt    time.Time
	Capabilities []string
}

// CheckRecovery separates initial verification from runtime recovery. A stale
// complete success remains stale; a current inventory/price only bounds a
// recovery attempt, not ordinary availability. Every current credential must
// match a historical native completion under the same configuration fingerprint.
func CheckRecovery(accepted AcceptedModel, current ModelEvidence, bindings []poolproof.Binding, store *poolproof.Store, now time.Time) RecoveryCheck {
	deny := func(reason string) RecoveryCheck { return RecoveryCheck{Reason: reason} }
	if accepted.ProviderID == "" || accepted.EvidenceRevision == "" {
		return deny("model_not_previously_accepted")
	}
	if current.ProviderID != accepted.ProviderID || current.UpstreamModel != accepted.UpstreamModel || current.ConfigFingerprint != accepted.ConfigFingerprint || current.WireProtocol != accepted.WireProtocol || current.CanonicalModel != accepted.CanonicalModel || canonicalBrand(current.Brand) != canonicalBrand(accepted.Brand) || current.BillingModel != accepted.BillingModel {
		return deny("recovery_identity_changed")
	}
	if !current.Complete || !current.Available || current.Revision == "" || current.ObservedAt.IsZero() || current.ObservedAt.After(now) || !current.ExpiresAt.After(now) {
		return deny("recovery_inventory_not_current")
	}
	if !current.PriceKnown || current.PriceRevision == "" || current.BillingModel == "" {
		return deny("recovery_price_not_current")
	}
	if store == nil || len(bindings) == 0 {
		return deny("recovery_credentials_unverified")
	}
	common := map[string]bool{}
	for _, capability := range accepted.Capabilities {
		common[capability] = true
	}
	seen := map[string]bool{}
	for _, binding := range bindings {
		if binding.ProviderID != accepted.ProviderID || binding.Fingerprint != accepted.ConfigFingerprint || binding.Protocol != accepted.WireProtocol || binding.CredentialID == "" || seen[binding.CredentialID] {
			return deny("recovery_credentials_changed")
		}
		seen[binding.CredentialID] = true
		proof, reason := store.RecoveryCandidate(binding, accepted.UpstreamModel, now)
		if reason != "" {
			return deny(reason)
		}
		caps := map[string]bool{}
		for _, cap := range proof.Capabilities {
			caps[cap] = true
		}
		for cap := range common {
			if !caps[cap] {
				delete(common, cap)
			}
		}
	}
	caps := make([]string, 0, len(common))
	for cap := range common {
		caps = append(caps, cap)
	}
	sort.Strings(caps)
	if !hasTaskCapability(caps) {
		return deny("recovery_task_unverified")
	}
	return RecoveryCheck{Eligible: true, ExpiresAt: current.ExpiresAt, Capabilities: caps}
}
