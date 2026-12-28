package auth

import (
	"crypto/sha256"
	"encoding/hex"
	"sync/atomic"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/poolcatalog"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/poolproof"
)

// Fixed stripes bound memory independently of config churn. A collision only
// declines a concurrent recovery attempt; it never waits or holds a mutex.
type poolRecoveryAttempt struct {
	active  atomic.Bool
	retryAt atomic.Int64
}
type poolRecoveryAttempts [64]poolRecoveryAttempt

func (g *poolRecoveryAttempts) acquire(provider, model string) (func(bool), bool) {
	if g == nil {
		return nil, false
	}
	sum := sha256.Sum256([]byte(provider + "\x00" + model))
	cell := &g[int(sum[0])%len(g)]
	if !cell.active.CompareAndSwap(false, true) {
		return nil, false
	}
	if time.Now().UnixNano() < cell.retryAt.Load() {
		cell.active.Store(false)
		return nil, false
	}
	return func(success bool) {
		if success {
			cell.retryAt.Store(0)
		} else {
			cell.retryAt.Store(time.Now().Add(time.Minute).UnixNano())
		}
		cell.active.Store(false)
	}, true
}

// An expired completion is not a new selectable model. An already accepted
// route may make its next real attempt only after fresh inventory AND pricing
// revalidate every credential and exact identity. The native request renews
// completion proof; this control-plane operation never changes proof timestamps.
func (m *Manager) poolRuntimeRecoveryCatalog(cfg *config.Config, catalog poolcatalog.Snapshot, evidence []poolcatalog.ModelEvidence, journal *poolcatalog.RecoveryJournal, now time.Time) poolcatalog.Snapshot {
	if cfg == nil || cfg.PoolRouting == nil || journal == nil || len(evidence) == 0 {
		return catalog
	}
	saved, err := journal.Load()
	if err != nil || len(saved.Accepted) == 0 {
		return catalog
	}
	accepted := map[[2]string]poolcatalog.AcceptedModel{}
	for _, model := range saved.Accepted {
		accepted[[2]string{model.ProviderID, model.UpstreamModel}] = model
	}
	current := map[[2]string]poolcatalog.ModelEvidence{}
	for _, model := range evidence {
		current[[2]string{model.ProviderID, model.UpstreamModel}] = model
	}
	bindings := map[string][]poolproof.Binding{}
	for _, auth := range m.List() {
		if auth == nil || auth.Disabled || !IsConfigAPIKeyAuth(auth) {
			continue
		}
		id := auth.Attributes["pool_provider_id"]
		bindings[id] = append(bindings[id], poolproof.Binding{ProviderID: id, Fingerprint: auth.Attributes["pool_provider_fingerprint"], CredentialID: auth.ID, Protocol: auth.Attributes["pool_wire_protocol"]})
	}
	out := catalog
	out.Providers = append([]poolcatalog.Provider(nil), catalog.Providers...)
	for i := range out.Providers {
		provider := &out.Providers[i]
		if provider.Disabled {
			continue
		}
		provider.Models = append([]poolcatalog.Model(nil), provider.Models...)
		for j := range provider.Models {
			model := &provider.Models[j]
			// All other refusals (exclusion, missing key, negative inventory,
			// unknown price, changed config) keep their ordinary hard fence.
			if model.Selectable || model.Reason != "observation_not_verified" {
				continue
			}
			key := [2]string{provider.ID, model.UpstreamModel}
			old, exists := accepted[key]
			e, present := current[key]
			if !exists || !present || e.Source != "channel_inventory" || e.ConfigFingerprint != poolcatalog.ProviderFingerprint(cfg, provider.ID) {
				continue
			}
			check := poolcatalog.CheckRecovery(old, e, bindings[provider.ID], poolproof.Default, now)
			if !check.Eligible {
				continue
			}
			model.CanonicalModel, model.Brand, model.BillingModel = e.CanonicalModel, old.Brand, e.BillingModel
			model.Capabilities = append([]string(nil), check.Capabilities...)
			model.PriceRevision, model.ExpiresAt = e.PriceRevision, check.ExpiresAt
			digest := sha256.Sum256([]byte(old.ConfigFingerprint + "\x00" + e.Revision))
			model.EvidenceRevision = "recovery:" + hex.EncodeToString(digest[:])
			model.Selectable, model.Reason = true, "runtime_recovery_only"
		}
	}
	return out
}
