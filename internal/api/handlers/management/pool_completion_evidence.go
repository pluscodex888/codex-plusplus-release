package management

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/poolcatalog"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/poolproof"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/watcher/synthesizer"
)

// Completion proof may strengthen a current inventory observation. It never
// manufactures canonical identity, account entitlement, price, or freshness.
// This runs only for management catalog reads and performs no network calls.
func poolCompletionEvidence(cfg *config.Config, previous []poolcatalog.ModelEvidence, now time.Time) []poolcatalog.ModelEvidence {
	if cfg == nil || cfg.PoolRouting == nil || len(previous) == 0 {
		return previous
	}
	auths, err := synthesizer.NewConfigSynthesizer().Synthesize(&synthesizer.SynthesisContext{Config: cfg, Now: now, IDGenerator: synthesizer.NewStableIDGenerator()})
	if err != nil {
		return previous
	}
	bindings := map[string][]poolproof.Binding{}
	for _, auth := range auths {
		id := auth.Attributes["pool_provider_id"]
		if id == "" {
			continue
		}
		bindings[id] = append(bindings[id], poolproof.Binding{ProviderID: id, Fingerprint: auth.Attributes["pool_provider_fingerprint"], CredentialID: auth.ID, Protocol: auth.Attributes["pool_wire_protocol"]})
	}
	next := append([]poolcatalog.ModelEvidence(nil), previous...)
	for i := range next {
		e := &next[i]
		if e.Source != "channel_inventory" || !e.Complete || !e.Available || !e.PriceKnown || !e.ExpiresAt.After(now) || e.ObservedAt.After(now) || e.ConfigFingerprint == "" {
			continue
		}
		credentials := bindings[e.ProviderID]
		if len(credentials) == 0 {
			continue
		}
		proofs := []poolproof.Proof{}
		var common map[string]bool
		valid := true
		for _, binding := range credentials {
			if binding.Fingerprint != e.ConfigFingerprint || binding.Protocol != e.WireProtocol {
				valid = false
				break
			}
			proof, ok := poolproof.Default.Lookup(binding, e.UpstreamModel, now)
			if !ok {
				valid = false
				break
			}
			caps := map[string]bool{}
			for _, capability := range proof.Capabilities {
				caps[capability] = true
			}
			if common == nil {
				common = caps
			} else {
				for capability := range common {
					if !caps[capability] {
						delete(common, capability)
					}
				}
			}
			proofs = append(proofs, proof)
		}
		if !valid || len(common) == 0 {
			continue
		}
		// A text response cannot turn a catalog's image/video task into a proven
		// task. Keep at least one independently known task actually demonstrated.
		taskProven := false
		for _, capability := range e.Capabilities {
			if common[capability] && (capability == "text" || capability == "image_generation" || capability == "video_generation" || capability == "audio_generation") {
				taskProven = true
			}
		}
		if !taskProven {
			continue
		}
		e.Source = "successful_request"
		e.Capabilities = []string{}
		for capability := range common {
			e.Capabilities = append(e.Capabilities, capability)
		}
		sort.Strings(e.Capabilities)
		for _, proof := range proofs {
			if proof.ExpiresAt.Before(e.ExpiresAt) {
				e.ExpiresAt = proof.ExpiresAt
			}
			if proof.ObservedAt.Before(e.ObservedAt) {
				e.ObservedAt = proof.ObservedAt
			}
		}
		raw, _ := json.Marshal(struct {
			Previous string
			Proofs   []poolproof.Proof
		}{e.Revision, proofs})
		sum := sha256.Sum256(raw)
		e.Revision = hex.EncodeToString(sum[:])
	}
	return next
}
