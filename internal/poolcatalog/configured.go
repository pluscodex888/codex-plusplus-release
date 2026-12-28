package poolcatalog

import (
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/config"
)

// BuildConfigured uses only saved exact mappings. It does not discover models,
// attest capabilities, or consume completion proofs. Pricing remains the
// billing authority's responsibility at each signed stage grant.
func BuildConfigured(cfg *config.Config, owned []OwnedModel, now time.Time) Snapshot {
	s := Build(cfg, owned, nil, now)
	s.ConfigurationDriven = true
	for i := range s.Providers {
		p := &s.Providers[i]
		brand := canonicalBrand(p.Kind)
		switch p.Kind {
		case "codex-api-key", "openai-compatibility":
			brand = "openai"
		case "gemini-api-key", "vertex-api-key":
			brand = "google"
		case "claude-api-key":
			brand = "anthropic"
		}
		for j := range p.Models {
			m := &p.Models[j]
			m.Configured = true
			// Exact public IDs retain their explicit administrator price mapping.
			// A display alias (for example "GPT-6 Astra") cannot be a billing
			// key. Use its saved exact upstream ID, without rewriting the public
			// alias or guessing a price from a provider response/model prefix.
			billingModel := m.PublicModel
			if !configuredExactBillingID(billingModel) && configuredExactBillingID(m.UpstreamModel) {
				billingModel = m.UpstreamModel
			}
			m.CanonicalModel, m.BillingModel, m.Brand = billingModel, billingModel, brand
			m.Selectable, m.Reason = true, ""
			switch {
			case p.ID == "":
				m.Selectable, m.Reason = false, "provider_identity_missing"
			case p.Disabled:
				m.Selectable, m.Reason = false, "provider_disabled"
			case !p.credentials:
				m.Selectable, m.Reason = false, "credential_missing"
			case p.WireProtocol == "unsupported":
				m.Selectable, m.Reason = false, "protocol_unsupported"
			case excludedModel(*p, *m):
				m.Selectable, m.Reason = false, "model_excluded"
			}
		}
	}
	// Runtime availability and transient observation leases are not editor
	// revisions. Structural configuration and real credential sources are.
	identityOwned := append([]OwnedModel(nil), s.OwnedModels...)
	for i := range identityOwned {
		identityOwned[i].Available = false
		identityOwned[i].UnavailableReason = ""
		identityOwned[i].Capabilities = nil
	}
	fingerprints := make([]string, 0, len(s.Providers))
	for _, p := range s.Providers {
		fingerprints = append(fingerprints, p.ID+":"+p.fingerprint)
	}
	sort.Strings(fingerprints)
	s.Revision = digest(struct {
		DirectRoutes map[string]map[string][]config.PoolVirtualStep
		Mode         string
		Providers    []Provider
		Owned        []OwnedModel
		Fingerprints []string
	}{s.DirectRoutes, "configured", s.Providers, identityOwned, fingerprints})
	return s
}

// Keep the signed-stage price catalog's exact-ID grammar. Invalid display
// aliases must not reach its batch price lookup and reject an otherwise valid
// physical fallback before it is dispatched. Missing prices still fail at the
// billing authority; this only selects between two explicitly saved IDs.
func configuredExactBillingID(value string) bool {
	return value != "" && len(value) <= 256 && utf8.ValidString(value) &&
		!strings.ContainsAny(value, "*?[]") &&
		strings.IndexFunc(value, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) < 0
}

// AvailabilityUntil is a health-topology lifetime, not a verification lease.
// Configured mappings remain eligible until changed or manually disabled.
func (m Model) AvailabilityUntil() int64 {
	if m.Configured {
		return 1<<63 - 1
	}
	if m.ExpiresAt.IsZero() {
		return 0
	}
	return m.ExpiresAt.Unix()
}
