// Package poolcatalog builds management catalogs from configured channels and
// trusted observations. It never performs network I/O or changes live routing.
package poolcatalog

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/config"
)

//go:embed official-model-seed.json
var officialSeed []byte

type OfficialModel struct {
	Brand                          string                     `json:"brand"`
	ID                             string                     `json:"id"`
	DisplayName                    string                     `json:"display_name"`
	TaskClass                      string                     `json:"task_class"`
	Lifecycle                      string                     `json:"official_lifecycle"`
	Platforms                      []string                   `json:"documented_platforms"`
	SourceRefs                     []string                   `json:"source_refs"`
	OfficialAliases                []string                   `json:"official_aliases,omitempty"`
	AcceptedInputModalities        []string                   `json:"accepted_input_modalities,omitempty"`
	PlatformConstraints            map[string]json.RawMessage `json:"platform_constraints,omitempty"`
	ExplicitlyUnavailablePlatforms []string                   `json:"explicitly_unavailable_platforms,omitempty"`
	RetirementDate                 string                     `json:"retirement_date,omitempty"`
	DefaultForNewConfiguration     *bool                      `json:"default_for_new_configuration,omitempty"`
	DocumentedVersion              string                     `json:"documented_version,omitempty"`
	AccessNote                     string                     `json:"access_note,omitempty"`
	AliasNote                      string                     `json:"alias_note,omitempty"`
	PlatformNote                   string                     `json:"platform_note,omitempty"`
	// Official documentation never proves availability on a configured channel.
	Selectable bool `json:"selectable"`
}

type OfficialDefaults struct {
	ChannelAvailability string `json:"channel_availability"`
	Selectable          bool   `json:"selectable"`
	AutoPublish         bool   `json:"auto_publish"`
	AutoEnableRouting   bool   `json:"auto_enable_routing"`
	PriceSource         string `json:"price_source"`
}

type officialCatalog struct {
	Models   []OfficialModel   `json:"models"`
	Sources  map[string]string `json:"sources"`
	Defaults OfficialDefaults  `json:"defaults"`
}

type OwnedModel struct {
	Provider          string   `json:"provider"`
	PublicModel       string   `json:"public_model"`
	AuthIDs           []string `json:"-"`
	SourceCount       int      `json:"source_count"`
	Enabled           bool     `json:"enabled"`
	Available         bool     `json:"available"`
	UnavailableReason string   `json:"unavailable_reason,omitempty"`
	Capabilities      []string `json:"capabilities"`
}

// ModelEvidence may only be populated by trusted server integrations. A models
// page, configured model name or client-submitted boolean is not evidence.
type ModelEvidence struct {
	ProviderID, UpstreamModel, CanonicalModel, Brand, WireProtocol string
	ConfigFingerprint, Source, Revision                            string
	ObservedAt, ExpiresAt                                          time.Time
	Available                                                      bool
	UnavailableReason                                              string
	Capabilities                                                   []string
	PriceKnown                                                     bool
	BillingModel, PriceRevision                                    string
	Complete                                                       bool
	VerifiedMapping                                                bool
}

type Model struct {
	Configured       bool      `json:"configured,omitempty"`
	UpstreamModel    string    `json:"upstream_model"`
	PublicModel      string    `json:"public_model"`
	CanonicalModel   string    `json:"canonical_model,omitempty"`
	Brand            string    `json:"brand,omitempty"`
	Capabilities     []string  `json:"capabilities"`
	Selectable       bool      `json:"selectable"`
	Reason           string    `json:"reason,omitempty"`
	BillingModel     string    `json:"billing_model,omitempty"`
	EvidenceRevision string    `json:"evidence_revision,omitempty"`
	PriceRevision    string    `json:"price_revision,omitempty"`
	ExpiresAt        time.Time `json:"expires_at,omitempty"`
	// RouteKind is management metadata only.  It tells the pool editor whether
	// this physical model is covered by an enabled direct-call channel chain;
	// request execution still uses the immutable compiled pool plan.
	RouteKind       string               `json:"route_kind,omitempty"`
	DirectCallChain *DirectCallChainInfo `json:"direct_call_chain,omitempty"`
}

// DirectCallChainInfo is a credential-free projection used by the pool editor
// and compiler.  It deliberately contains stable provider/model identities,
// never API keys, endpoints or request contents.
type DirectCallChainInfo struct {
	Kind            string                    `json:"kind"`
	PublicModel     string                    `json:"public_model"`
	EntryProviderID string                    `json:"entry_provider_id,omitempty"`
	EntryModel      string                    `json:"entry_model,omitempty"`
	Steps           []DirectCallChainStepInfo `json:"steps"`
}

type DirectCallChainStepInfo struct {
	ProviderID   string `json:"provider_id"`
	ProviderName string `json:"provider_name,omitempty"`
	Kind         string `json:"kind,omitempty"`
	Model        string `json:"model"`
	PublicModel  string `json:"public_model,omitempty"`
}

type Provider struct {
	ID           string  `json:"id"`
	Name         string  `json:"name"`
	Kind         string  `json:"provider_kind"`
	WireProtocol string  `json:"wire_protocol"`
	Disabled     bool    `json:"disabled"`
	Models       []Model `json:"models"`
	fingerprint  string
	excluded     []string
	credentials  bool
}

type Snapshot struct {
	DirectRoutes        map[string]map[string][]config.PoolVirtualStep `json:"direct_routes,omitempty"`
	ConfigurationDriven bool                                           `json:"configuration_driven,omitempty"`
	Revision            string                                         `json:"revision"`
	Providers           []Provider                                     `json:"providers"`
	OwnedModels         []OwnedModel                                   `json:"owned_models"`
	OfficialModels      []OfficialModel                                `json:"official_models"`
	OfficialSources     map[string]string                              `json:"official_sources"`
	OfficialDefaults    OfficialDefaults                               `json:"official_defaults"`
	BuiltAt             time.Time                                      `json:"built_at"`
}

func digest(value any) string {
	raw, _ := json.Marshal(value)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func canonicalBrand(brand string) string {
	brand = strings.ToLower(strings.TrimSpace(brand))
	if brand == "glm" {
		return "zhipu"
	}
	if brand == "gemini" || brand == "vertex" {
		return "google"
	}
	return brand
}

func seedCatalog() officialCatalog {
	var seed officialCatalog
	if err := json.Unmarshal(officialSeed, &seed); err != nil {
		return officialCatalog{}
	}
	// Seed changes cannot silently publish or authorize models.
	seed.Defaults.Selectable = false
	seed.Defaults.AutoPublish = false
	seed.Defaults.AutoEnableRouting = false
	for i := range seed.Models {
		seed.Models[i].Selectable = false
	}
	return seed
}

func configuredProviders(cfg *config.Config) []Provider {
	out := []Provider{}
	if cfg == nil {
		return out
	}
	add := func(id, name, kind, protocol string, disabled, credentials bool, models []Model, excluded []string, value any) {
		out = append(out, Provider{ID: id, Name: name, Kind: kind, WireProtocol: protocol, Disabled: disabled, Models: models, fingerprint: digest(value), excluded: excluded, credentials: credentials})
	}
	for _, p := range cfg.OpenAICompatibility {
		protocol := "openai-chat"
		switch p.Protocol {
		case "", "chat", "chat-completions":
		case "responses":
			protocol = "openai-responses"
		default:
			protocol = "unsupported"
		}
		kind := p.ProviderType
		if kind == "" {
			kind = "openai-compatibility"
		}
		credentials := false
		for _, k := range p.APIKeyEntries {
			if strings.TrimSpace(k.APIKey) != "" {
				credentials = true
			}
		}
		add(p.ProviderID, p.Name, kind, protocol, p.Disabled, credentials, modelMappings(p.Models), nil, p)
	}
	for _, p := range cfg.GeminiKey {
		add(p.ProviderID, "Gemini", "gemini-api-key", "gemini", false, p.APIKey != "", modelMappings(p.Models), p.ExcludedModels, p)
	}
	for _, p := range cfg.CodexKey {
		add(p.ProviderID, "Codex", "codex-api-key", "openai-responses", false, p.APIKey != "", modelMappings(p.Models), p.ExcludedModels, p)
	}
	for _, p := range cfg.ClaudeKey {
		add(p.ProviderID, "Claude", "claude-api-key", "anthropic", false, p.APIKey != "", modelMappings(p.Models), p.ExcludedModels, p)
	}
	for _, p := range cfg.VertexCompatAPIKey {
		add(p.ProviderID, "Vertex", "vertex-api-key", "vertex", false, p.APIKey != "", modelMappings(p.Models), p.ExcludedModels, p)
	}
	return out
}

type namedModel interface {
	GetName() string
	GetAlias() string
}

func modelMappings[T namedModel](models []T) []Model {
	out := []Model{}
	for _, m := range models {
		id, alias := strings.TrimSpace(m.GetName()), strings.TrimSpace(m.GetAlias())
		if id == "" {
			continue
		}
		if alias == "" {
			alias = id
		}
		out = append(out, Model{UpstreamModel: id, PublicModel: alias, Reason: "channel_unverified"})
	}
	return out
}

// ProviderFingerprint binds evidence to credentials, endpoint, models, region,
// headers and protocol. Its value stays internal and is never a provider ID.
func ProviderFingerprint(cfg *config.Config, providerID string) string {
	if providerID == "" {
		return ""
	}
	for _, p := range configuredProviders(cfg) {
		if p.ID == providerID {
			return p.fingerprint
		}
	}
	return ""
}

func Build(cfg *config.Config, owned []OwnedModel, evidence []ModelEvidence, now time.Time) Snapshot {
	seed := seedCatalog()
	s := Snapshot{Providers: configuredProviders(cfg), OfficialModels: seed.Models, OfficialSources: seed.Sources, OfficialDefaults: seed.Defaults, OwnedModels: append([]OwnedModel(nil), owned...), BuiltAt: now}
	known := map[string]OfficialModel{}
	for _, m := range s.OfficialModels {
		known[canonicalBrand(m.Brand)+"\x00"+m.ID] = m
	}
	observations := map[string]ModelEvidence{}
	ambiguous := map[string]bool{}
	for _, e := range evidence {
		key := e.ProviderID + "\x00" + e.UpstreamModel
		if _, exists := observations[key]; exists {
			ambiguous[key] = true
		}
		observations[key] = e
	}
	for i := range s.Providers {
		p := &s.Providers[i]
		seen := map[string]bool{}
		for _, m := range p.Models {
			seen[m.UpstreamModel] = true
		}
		// Unconfigured models may be discovered only by this channel's complete,
		// current observation; the official seed never fills missing models.
		for _, e := range evidence {
			if p.ID != "" && e.ProviderID == p.ID && e.ConfigFingerprint == p.fingerprint && !seen[e.UpstreamModel] {
				p.Models = append(p.Models, Model{UpstreamModel: e.UpstreamModel, PublicModel: e.UpstreamModel})
				seen[e.UpstreamModel] = true
			}
		}
		for j := range p.Models {
			m := &p.Models[j]
			key := p.ID + "\x00" + m.UpstreamModel
			e, exists := observations[key]
			m.Reason = "channel_unverified"
			if p.ID == "" {
				m.Reason = "provider_identity_missing"
				continue
			}
			if p.Disabled {
				m.Reason = "provider_disabled"
				continue
			}
			if !p.credentials {
				m.Reason = "credential_missing"
				continue
			}
			if p.WireProtocol == "unsupported" {
				m.Reason = "protocol_unsupported"
				continue
			}
			if excludedModel(*p, *m) {
				m.Reason = "model_excluded"
				continue
			}
			if ambiguous[key] {
				m.Reason = "conflicting_observations"
				continue
			}
			if !exists {
				continue
			}
			m.EvidenceRevision, m.PriceRevision, m.ExpiresAt = e.Revision, e.PriceRevision, e.ExpiresAt
			if e.ConfigFingerprint != p.fingerprint {
				m.Reason = "channel_configuration_changed"
				continue
			}
			if e.ObservedAt.IsZero() || e.ObservedAt.After(now) || !now.Before(e.ExpiresAt) || e.Revision == "" {
				m.Reason = "observation_expired_or_unknown"
				continue
			}
			if e.Source != "successful_request" && e.Source != "explicit_validation" && !(e.Source == "models_list" && e.Complete) {
				m.Reason = "observation_not_verified"
				continue
			}
			if !e.Available {
				m.Reason = "channel_model_unavailable"
				continue
			}
			if e.WireProtocol != p.WireProtocol {
				m.Reason = "protocol_mismatch"
				continue
			}
			m.CanonicalModel, m.Brand = e.CanonicalModel, canonicalBrand(e.Brand)
			if m.CanonicalModel == "" || m.Brand == "" {
				m.Reason = "model_identity_unknown"
				continue
			}
			if _, official := known[m.Brand+"\x00"+m.CanonicalModel]; !official && !e.VerifiedMapping {
				m.Reason = "model_mapping_unverified"
				continue
			}
			if m.CanonicalModel != m.UpstreamModel && !e.VerifiedMapping {
				m.Reason = "model_mapping_unverified"
				continue
			}
			if len(e.Capabilities) == 0 {
				m.Reason = "capabilities_unknown"
				continue
			}
			if !hasTaskCapability(e.Capabilities) {
				m.Reason = "task_capabilities_unknown"
				continue
			}
			if !e.PriceKnown || e.BillingModel == "" || e.PriceRevision == "" {
				m.Reason = "model_price_not_configured"
				continue
			}
			m.Capabilities, m.BillingModel = append([]string(nil), e.Capabilities...), e.BillingModel
			sort.Strings(m.Capabilities)
			m.Selectable, m.Reason = true, ""
		}
		sort.Slice(p.Models, func(i, j int) bool { return p.Models[i].UpstreamModel < p.Models[j].UpstreamModel })
	}
	sort.Slice(s.Providers, func(i, j int) bool {
		if s.Providers[i].ID == s.Providers[j].ID {
			return s.Providers[i].Name < s.Providers[j].Name
		}
		return s.Providers[i].ID < s.Providers[j].ID
	})
	for i := range s.OwnedModels {
		s.OwnedModels[i].Capabilities = append([]string(nil), s.OwnedModels[i].Capabilities...)
		sort.Strings(s.OwnedModels[i].Capabilities)
	}
	annotateDirectCallChains(cfg, &s)
	sort.Slice(s.OwnedModels, func(i, j int) bool {
		return s.OwnedModels[i].Provider+"\x00"+s.OwnedModels[i].PublicModel < s.OwnedModels[j].Provider+"\x00"+s.OwnedModels[j].PublicModel
	})
	// Observation leases and receipt IDs are not editing revisions. Renewing
	// unchanged evidence must not invalidate an open form. Preserve the actual
	// receipts in the response and validate current availability on every write.
	identityProviders := append([]Provider(nil), s.Providers...)
	for i := range identityProviders {
		identityProviders[i].Models = append([]Model(nil), s.Providers[i].Models...)
		for j := range identityProviders[i].Models {
			identityProviders[i].Models[j].EvidenceRevision = ""
			identityProviders[i].Models[j].ExpiresAt = time.Time{}
		}
	}
	s.Revision = digest(struct {
		DirectRoutes map[string]map[string][]config.PoolVirtualStep
		Providers    []Provider
		Owned        []OwnedModel
		Official     []OfficialModel
		Sources      map[string]string
		Defaults     OfficialDefaults
	}{s.DirectRoutes, identityProviders, s.OwnedModels, s.OfficialModels, s.OfficialSources, s.OfficialDefaults})
	return s
}

func excludedModel(p Provider, m Model) bool {
	for _, pattern := range p.excluded {
		for _, id := range []string{m.UpstreamModel, m.PublicModel} {
			if matched, _ := path.Match(pattern, id); matched {
				return true
			}
		}
	}
	return false
}

type ValidationError struct {
	Issues []string `json:"issues"`
}

func (e *ValidationError) Error() string { return strings.Join(e.Issues, "; ") }

func Validate(routing *config.PoolRoutingConfig, s Snapshot) error {
	if err := config.ValidatePoolRouting(routing); err != nil {
		return err
	}
	if routing == nil {
		return nil
	}
	issues := []string{}
	providers := map[string]Provider{}
	for _, p := range s.Providers {
		if p.ID != "" {
			providers[p.ID] = p
		}
	}
	owned := map[string]OwnedModel{}
	ownedPublic := map[string]bool{}
	for _, m := range s.OwnedModels {
		owned[m.Provider+"\x00"+m.PublicModel] = m
		ownedPublic[m.PublicModel] = true
	}
	targets := map[string][]Model{}
	canonicalEntries := map[string]string{}
	publicEntries := map[string]bool{}
	for _, v := range routing.VirtualModels {
		if publicEntries[v.PublicModel] {
			issues = append(issues, "duplicate public virtual model: "+v.PublicModel)
		}
		publicEntries[v.PublicModel] = true
		// Existing owned public IDs retain ownership. A virtual entry must use an
		// explicit distinct alias, never win merely through sort order.
		if ownedPublic[v.PublicModel] {
			issues = append(issues, "owned public model collision: "+v.PublicModel)
		}
		effectiveSteps, chainEnabled := EffectiveVirtualSteps(v, s)
		if v.DirectCall != nil && canonicalBrand(v.Brand) != canonicalBrand(v.DirectCall.Kind) {
			issues = append(issues, "direct-call category mismatch: "+v.ID)
		}
		if v.DirectCall != nil && (len(effectiveSteps) == 0 || len(effectiveSteps) > 16) {
			issues = append(issues, "missing or oversized direct-call route: "+v.ID)
		}
		for i, step := range effectiveSteps {
			p, ok := providers[step.ProviderID]
			if !ok {
				issues = append(issues, "provider missing: "+step.ProviderID)
				continue
			}
			var found *Model
			for j := range p.Models {
				if p.Models[j].UpstreamModel == step.UpstreamModel {
					found = &p.Models[j]
					break
				}
			}
			if found == nil {
				issues = append(issues, "channel model missing: "+step.ProviderID+"/"+step.UpstreamModel)
				continue
			}
			if !found.Selectable && !s.ConfigurationDriven {
				issues = append(issues, fmt.Sprintf("%s/%s: %s", step.ProviderID, step.UpstreamModel, found.Reason))
				continue
			}
			// The public entry's brand describes its first physical model.
			// Later configured fallback layers may use another provider brand;
			// each retains its own actual model and billing identity.
			if i == 0 && v.DirectCall == nil && canonicalBrand(v.Brand) != found.Brand {
				issues = append(issues, "virtual model brand mismatch: "+v.ID)
				continue
			}
			targets[v.ID] = append(targets[v.ID], *found)
			if i == 0 {
				key := found.Brand + "\x00" + found.CanonicalModel
				if old := canonicalEntries[key]; old != "" && old != v.ID {
					issues = append(issues, "duplicate canonical virtual entry: "+found.CanonicalModel)
				}
				canonicalEntries[key] = v.ID
			}
		}
		if v.DirectCall == nil && chainEnabled && len(effectiveSteps) > 1 && len(v.Steps) > 0 {
			// An enabled chain is compiled into the pool route.  Its first
			// step must remain the configured virtual entry, otherwise a stale
			// catalog annotation could silently redirect the model.
			first := effectiveSteps[0]
			if first.ProviderID != v.Steps[0].ProviderID || first.UpstreamModel != v.Steps[0].UpstreamModel {
				issues = append(issues, "direct-call chain entry changed: "+v.ID)
			}
		}
		if chain := targets[v.ID]; !s.ConfigurationDriven && len(chain) > 1 {
			for _, cap := range chain[0].Capabilities {
				if !isTaskCapability(cap) {
					continue
				}
				for _, next := range chain[1:] {
					if !hasCapability(next.Capabilities, cap) {
						issues = append(issues, "virtual chain task mismatch: "+v.ID+" requires "+cap)
					}
				}
			}
		}
	}
	for id := range routing.ProviderOrder {
		if _, ok := providers[id]; !ok {
			issues = append(issues, "provider-order reference missing: "+id)
		}
	}
	for _, binding := range routing.OwnedBindings {
		m, exists := owned[binding.OwnedProvider+"\x00"+binding.OwnedModel]
		if !exists {
			issues = append(issues, "owned model missing: "+binding.OwnedProvider+"/"+binding.OwnedModel)
			continue
		}
		if !binding.Enabled {
			continue
		}
		if s.ConfigurationDriven {
			continue
		}
		if !m.Enabled || !m.Available {
			issues = append(issues, "owned model unavailable: "+binding.OwnedModel)
		}
		if !hasTaskCapability(m.Capabilities) {
			issues = append(issues, "owned model capabilities unknown: "+binding.OwnedModel)
		}
		for _, target := range targets[binding.VirtualModelID] {
			for _, cap := range m.Capabilities {
				found := false
				for _, actual := range target.Capabilities {
					if actual == cap {
						found = true
					}
				}
				if !found {
					issues = append(issues, "target capability missing: "+cap)
				}
			}
		}
	}
	if len(issues) > 0 {
		return &ValidationError{Issues: issues}
	}
	return nil
}

func isTaskCapability(cap string) bool {
	return cap == "text" || cap == "image_generation" || cap == "video_generation" || cap == "audio_generation"
}

func hasTaskCapability(caps []string) bool {
	for _, cap := range caps {
		if isTaskCapability(cap) {
			return true
		}
	}
	return false
}

func hasCapability(caps []string, wanted string) bool {
	for _, cap := range caps {
		if cap == wanted {
			return true
		}
	}
	return false
}
