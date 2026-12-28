package auth

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/nativehistory"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/poolcatalog"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/poolproof"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/poolrouting"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/registry"
)

// ErrPoolRuntimeUnavailable means admission has not consumed the request.
// Keep this operational state distinct from a verified identity conflict.
var ErrPoolRuntimeUnavailable = errors.New("pool routing runtime not ready")
var ErrPoolRequestIdentityMismatch = errors.New("pool routing request identity mismatch")

// A verified, otherwise identical request may refresh this pre-admission fence.
var ErrPoolRuntimeRevisionChanged = errors.New("pool routing runtime revision changed")

type PoolPhysicalTarget struct {
	Executor, SelectionModel string
	Fingerprint              string
	AuthIDs                  []string
	RecoveryOnly             bool
}

type poolRuntimeSnapshot struct {
	plan                *poolrouting.Snapshot
	revision            string
	entries             []poolrouting.ManifestEntry
	physical            map[[2]string]PoolPhysicalTarget
	expires             time.Time
	services            *poolRuntimeServices
	managed             map[string]bool
	configDigest        string
	fenceDigest         string
	executionDigest     string
	directory           *poolDirectory
	acceptedModels      map[[2]string]poolcatalog.Model
	purposeTargets      []poolrouting.PurposeTarget
	claudeProviderTypes json.RawMessage
}

type poolRuntimeServices struct {
	fallbackLeases   poolFallbackLeases
	settings         config.PoolExecutionConfig
	key              []byte
	billing          *poolrouting.BillingClient
	retiredBilling   []*poolrouting.BillingClient
	health           *poolrouting.Health
	stats            *poolrouting.Statistics
	recovery         *poolcatalog.RecoveryJournal
	recoverySink     *poolRecoverySink
	bootID           string
	recoveryAttempts *poolRecoveryAttempts
}

type poolReplayShard struct {
	sync.Mutex
	used map[string]int64
}

type poolEntryFence struct {
	managed map[string]bool
	digest  string
}

func (m *Manager) configurePoolFence(cfg *config.Config) {
	if cfg == nil || cfg.PoolExecution == nil || !cfg.PoolExecution.Enabled || cfg.PoolRouting == nil {
		m.poolFence.Store(nil)
		m.poolRuntime.Store(nil)
		return
	}
	f := &poolEntryFence{managed: map[string]bool{}}
	for _, v := range cfg.PoolRouting.VirtualModels {
		f.managed[v.PublicModel] = true
	}
	for _, b := range cfg.PoolRouting.OwnedBindings {
		f.managed[b.OwnedModel] = true
	}
	fingerprints := map[string]string{}
	var catalog poolcatalog.Snapshot
	named := map[string][]config.PoolVirtualStep{}
	for _, v := range cfg.PoolRouting.VirtualModels {
		steps := v.Steps
		if v.DirectCall != nil {
			if catalog.DirectRoutes == nil {
				catalog.DirectRoutes = poolcatalog.DirectRoutes(cfg)
			}
			steps, _ = poolcatalog.EffectiveVirtualSteps(v, catalog)
			named[v.ID] = steps
		}
		for _, step := range steps {
			fingerprints[step.ProviderID] = poolcatalog.ProviderFingerprint(cfg, step.ProviderID)
		}
	}
	raw, _ := json.Marshal(struct {
		Routing      *config.PoolRoutingConfig
		Settings     *config.PoolExecutionConfig
		Fingerprints map[string]string
		Named        map[string][]config.PoolVirtualStep `json:",omitempty"`
	}{cfg.PoolRouting, cfg.PoolExecution, fingerprints, named})
	sum := sha256.Sum256(raw)
	f.digest = hex.EncodeToString(sum[:])
	m.poolFence.Store(f)
}

type poolRequestReplay struct{ shards [64]poolReplayShard }

func (r *poolRequestReplay) consume(id string, now time.Time) bool {
	h := sha256.Sum256([]byte(id))
	s := &r.shards[int(h[0])%len(r.shards)]
	s.Lock()
	defer s.Unlock()
	if s.used == nil {
		s.used = make(map[string]int64)
	}
	if until := s.used[id]; until > now.Unix() {
		return false
	}
	if len(s.used) >= 2048 {
		for key, until := range s.used {
			if until <= now.Unix() {
				delete(s.used, key)
			}
		}
		if len(s.used) >= 2048 {
			return false
		}
	}
	s.used[id] = now.Add(10 * time.Minute).Unix()
	return true
}

// PublishPoolRouting runs on the control plane. The request path loads one
// immutable publication and never clones all credentials or loads a catalog.
func (m *Manager) PublishPoolRouting(cfg *config.Config, catalog poolcatalog.Snapshot) error {
	return m.PublishPoolRoutingWithEvidence(cfg, catalog, nil)
}

// PublishPoolRoutingWithEvidence is the control-plane publication entry used
// by management discovery. It persists only exact catalog metadata and native
// completion proofs; prompts, responses, URLs and credential values never
// enter the journal.
func (m *Manager) PublishPoolRoutingWithEvidence(cfg *config.Config, catalog poolcatalog.Snapshot, evidence []poolcatalog.ModelEvidence) error {
	if m == nil || cfg == nil {
		return errors.New("pool routing configuration unavailable")
	}
	m.poolPublishMu.Lock()
	defer m.poolPublishMu.Unlock()
	m.configurePoolFence(cfg)
	services := m.poolServices.Load()
	settings := config.PoolExecutionConfig{}
	if cfg.PoolExecution != nil {
		settings = *cfg.PoolExecution
	}
	if settings.HealthFile == "" && cfg.AuthDir != "" {
		settings.HealthFile = filepath.Join(cfg.AuthDir, "pool-routing-health-v1.json")
	}
	recoveryPath := settings.HealthFile
	if recoveryPath != "" {
		recoveryPath = filepath.Join(filepath.Dir(recoveryPath), "pool-routing-recovery-v1.json")
	}
	if services == nil {
		h, err := poolrouting.NewHealth(settings.HealthFile)
		if err != nil {
			return err
		}
		boot := make([]byte, 32)
		if _, err = rand.Read(boot); err != nil {
			return err
		}
		recovery := poolcatalog.NewRecoveryJournal(recoveryPath)
		if saved, loadErr := recovery.Load(); loadErr == nil {
			// Restore is conservative: expired proof stays a recovery candidate and
			// never becomes ordinary selectable evidence by loading this checkpoint.
			_ = poolproof.Default.RestoreCheckpoint(saved.Proofs)
			// A persisted success is only a candidate. It is accepted again only
			// after the current exact catalog, prices, fingerprints and credentials
			// pass CheckRecovery; stale records remain in the journal for audit.
			if recovered := m.recoverPoolEvidence(cfg, catalog, saved, time.Now().UTC()); len(recovered) > 0 {
				evidence = mergePoolEvidence(evidence, recovered)
			}
		}
		statsPath := ""
		if settings.HealthFile != "" {
			statsPath = filepath.Join(filepath.Dir(settings.HealthFile), "pool-routing-statistics-v1.json")
		}
		services = &poolRuntimeServices{settings: settings, health: h, stats: poolrouting.NewStatistics(statsPath), recovery: recovery, bootID: hex.EncodeToString(boot), recoveryAttempts: &poolRecoveryAttempts{}}
		if recoveryPath != "" {
			services.recoverySink = newPoolRecoverySink(recoveryPath, cfg, catalog)
		}
		m.poolServices.Store(services)
	}
	// Publish health stops even when an expired discovery prevents compiling a
	// newly edited route. A last good route must not revive a stopped channel.
	if err := services.health.Configure(cfg.PoolRouting, catalog); err != nil {
		m.poolRuntime.Store(nil)
		return err
	}
	if !settings.Enabled || cfg.PoolRouting == nil {
		m.poolRuntime.Store(nil)
		return nil
	}
	if settings.HealthFile != services.settings.HealthFile {
		m.poolRuntime.Store(nil)
		return errors.New("pool routing health store cannot move while running")
	}
	key, err := os.ReadFile(settings.SecretFile)
	if err != nil {
		m.poolRuntime.Store(nil)
		return errors.New("pool routing signing key unavailable")
	}
	key = bytes.TrimSpace(key)
	if settings != services.settings || !bytes.Equal(key, services.key) {
		client, err := poolrouting.NewBillingClientWithConnectAddress(settings.BillingBaseURL, settings.KeyID, key, settings.BillingConnectAddress)
		if err != nil {
			m.poolRuntime.Store(nil)
			return err
		}
		if settings.HealthFile != "" {
			path, pathErr := filepath.Abs(filepath.Join(filepath.Dir(settings.HealthFile), "pool-billing-receipts-v1.sqlite3"))
			if pathErr != nil {
				m.poolRuntime.Store(nil)
				client.Close()
				return pathErr
			}
			if err = client.EnableReceiptRecovery(path); err != nil {
				m.poolRuntime.Store(nil)
				client.Close()
				return err
			}
		}
		retired := append([]*poolrouting.BillingClient(nil), services.retiredBilling...)
		if services.billing != nil {
			services.billing.StopReceiptRecovery()
			retired = append(retired, services.billing)
		}
		services = &poolRuntimeServices{settings: settings, key: bytes.Clone(key), billing: client, retiredBilling: retired, health: services.health, stats: services.stats, recovery: services.recovery, recoverySink: services.recoverySink, bootID: services.bootID, recoveryAttempts: services.recoveryAttempts}
		m.poolServices.Store(services)
	}
	// Recovery is restricted to previously accepted exact routes. The public
	// management catalog remains unchanged and cannot authorize a new binding.
	if !catalog.ConfigurationDriven {
		catalog = m.poolRuntimeRecoveryCatalog(cfg, catalog, evidence, services.recovery, time.Now().UTC())
	}
	// Direct-call chains are an alternate route authority for a pool entry.
	// Include their structural state in the publication identity so enabling,
	// disabling or reordering a chain cannot be mistaken for an availability-only
	// refresh of the old single-model plan.
	configBytes, _ := json.Marshal(struct {
		PoolRouting        *config.PoolRoutingConfig
		DirectCallEnabled  map[string]bool
		DirectCallFallback map[string]map[string]config.DirectCallChain
		DirectCallOrder    map[string]int
	}{cfg.PoolRouting, cfg.DirectCallEnabled, cfg.DirectCallFallback, cfg.DirectCallOrder})
	configSum := sha256.Sum256(configBytes)
	configDigest := hex.EncodeToString(configSum[:])
	previous := m.poolRuntime.Load()
	if fence := m.poolFence.Load(); !catalog.ConfigurationDriven && previous != nil && fence != nil && previous.configDigest == configDigest && previous.fenceDigest == fence.digest {
		catalog = poolRuntimeCapabilityCatalog(catalog, previous.acceptedModels)
	}
	// A saved owned entry is a route identity, not a claim that a card is
	// available. Removing the last card must not unpublish its fallback (or
	// unrelated plans). Editor validation still requires real registered models.
	if catalog.ConfigurationDriven {
		catalog.OwnedModels = append([]poolcatalog.OwnedModel(nil), catalog.OwnedModels...)
		known := make(map[[2]string]bool, len(catalog.OwnedModels))
		for _, model := range catalog.OwnedModels {
			known[[2]string{model.Provider, model.PublicModel}] = true
		}
		for _, binding := range cfg.PoolRouting.OwnedBindings {
			key := [2]string{binding.OwnedProvider, binding.OwnedModel}
			if !known[key] {
				catalog.OwnedModels = append(catalog.OwnedModels, poolcatalog.OwnedModel{Provider: key[0], PublicModel: key[1], UnavailableReason: "credential_missing"})
				known[key] = true
			}
		}
	}
	compiled, err := poolrouting.Compile(cfg.PoolRouting, catalog)
	if err == nil && !catalog.ConfigurationDriven && services.recoverySink != nil {
		// A rejected publication must not overwrite the last accepted journal.
		// Serialize discovery and completion saves through one writer so an
		// overlapping publication cannot erase a newly completed request.
		services.recoverySink.persistBatch(cfg, catalog, evidence)
	}
	accepted := poolRuntimeAcceptedModels(cfg.PoolRouting, catalog)
	if err != nil {
		if previous == nil || previous.configDigest != configDigest || !poolRuntimeAvailabilityOnly(err) {
			m.poolRuntime.Store(nil)
			return err
		}
		// Operational unavailability is not a configuration deletion. Retain
		// exact identities, while current health and credential views skip stale
		// candidates. Their original evidence expiry is never extended.
		compiled = previous.plan
		accepted = previous.acceptedModels
	}
	physical := m.buildPoolPhysical(cfg, catalog)
	entries := compiled.Entries()
	managed := make(map[string]bool, len(entries))
	for _, entry := range entries {
		managed[entry.Model] = true
	}
	expires := time.Now().Add(10 * time.Minute)
	purposeTargets := poolPurposeTargets(cfg, compiled)
	claudeTypes := claudeProviderTypeRoutes(cfg, compiled, physical, m.List(), registry.GetGlobalRegistry().GetModelsForClient)
	raw, _ := json.Marshal(struct {
		Plan, Boot          string
		Physical            map[string]PoolPhysicalTarget
		Settings            config.PoolExecutionConfig
		PurposeTargets      []poolrouting.PurposeTarget       `json:"purpose_targets,omitempty"`
		ClaudeProviderTypes []poolrouting.ClaudeProviderRoute `json:"claude_provider_types,omitempty"`
	}{compiled.Revision(), services.bootID, poolPhysicalRevision(physical), settings, purposeTargets, claudeTypes})
	sum := sha256.Sum256(raw)
	fenceDigest := ""
	if f := m.poolFence.Load(); f != nil {
		fenceDigest = f.digest
	}
	keyHash := sha256.Sum256(key)
	executionRaw, _ := json.Marshal(struct {
		Fence, Boot, Key string
		Physical         map[string]PoolPhysicalTarget
		PurposeTargets   []poolrouting.PurposeTarget `json:"purpose_targets,omitempty"`
	}{fenceDigest, services.bootID, hex.EncodeToString(keyHash[:]), poolPhysicalRevision(physical), purposeTargets})
	executionSum := sha256.Sum256(executionRaw)
	m.poolRuntime.Store(&poolRuntimeSnapshot{plan: compiled, revision: hex.EncodeToString(sum[:]), entries: entries, physical: physical, expires: expires, services: services, managed: managed, configDigest: configDigest, fenceDigest: fenceDigest, executionDigest: hex.EncodeToString(executionSum[:]), directory: buildPoolDirectory(compiled, catalog, physical), acceptedModels: accepted, purposeTargets: purposeTargets, claudeProviderTypes: encodeClaudeProviderTypes(hex.EncodeToString(sum[:]), claudeTypes)})
	return nil
}

func mergePoolEvidence(primary, recovered []poolcatalog.ModelEvidence) []poolcatalog.ModelEvidence {
	if len(recovered) == 0 {
		return primary
	}
	result := make([]poolcatalog.ModelEvidence, 0, len(primary)+len(recovered))
	seen := make(map[[2]string]bool, len(primary)+len(recovered))
	for _, e := range primary {
		key := [2]string{e.ProviderID, e.UpstreamModel}
		if seen[key] {
			continue
		}
		seen[key] = true
		result = append(result, e)
	}
	for _, e := range recovered {
		key := [2]string{e.ProviderID, e.UpstreamModel}
		if seen[key] {
			continue
		}
		seen[key] = true
		result = append(result, e)
	}
	return result
}

func poolRuntimeAvailabilityOnly(err error) bool {
	var validation *poolcatalog.ValidationError
	if !errors.As(err, &validation) || len(validation.Issues) == 0 {
		return false
	}
	for _, issue := range validation.Issues {
		if strings.HasPrefix(issue, "owned model unavailable: ") {
			continue
		}
		transient := false
		for _, reason := range []string{"provider_disabled", "credential_missing", "observation_expired_or_unknown", "observation_not_verified", "channel_model_unavailable", "channel_configuration_changed", "model_price_not_configured", "channel_unverified", "capability_evidence_unavailable"} {
			if strings.HasSuffix(issue, ": "+reason) {
				transient = true
				break
			}
		}
		if !transient {
			return false
		}
	}
	return true
}

func poolPhysicalRevision(targets map[[2]string]PoolPhysicalTarget) map[string]PoolPhysicalTarget {
	out := make(map[string]PoolPhysicalTarget, len(targets))
	for key, value := range targets {
		out[key[0]+"\x00"+key[1]] = value
	}
	return out
}

func (m *Manager) buildPoolPhysical(cfg *config.Config, catalog poolcatalog.Snapshot) map[[2]string]PoolPhysicalTarget {
	byProvider := map[string][]*Auth{}
	for _, auth := range m.List() {
		if auth == nil || !IsConfigAPIKeyAuth(auth) || auth.Disabled {
			continue
		}
		id := auth.Attributes["pool_provider_id"]
		if id != "" && auth.Attributes["pool_provider_fingerprint"] == poolcatalog.ProviderFingerprint(cfg, id) {
			byProvider[id] = append(byProvider[id], auth)
		}
	}
	out := map[[2]string]PoolPhysicalTarget{}
	r := registry.GetGlobalRegistry()
	for _, provider := range catalog.Providers {
		for _, model := range provider.Models {
			if provider.Disabled || !model.Selectable {
				continue
			}
			key := [2]string{provider.ID, model.UpstreamModel}
			for _, auth := range byProvider[provider.ID] {
				name := model.PublicModel
				if name == "" {
					name = model.UpstreamModel
				}
				if auth.Prefix != "" {
					name = auth.Prefix + "/" + name
				}
				if !r.ClientSupportsModel(auth.ID, name) {
					continue
				}
				target := out[key]
				executor := executorKeyFromAuth(auth)
				if target.Executor != "" && (target.Executor != executor || target.SelectionModel != name) {
					continue
				}
				target.Executor, target.SelectionModel = executor, name
				target.Fingerprint = auth.Attributes["pool_provider_fingerprint"]
				target.RecoveryOnly = model.Reason == "runtime_recovery_only"
				target.AuthIDs = append(target.AuthIDs, auth.ID)
				out[key] = target
			}
		}
	}
	for key, value := range out {
		sort.Strings(value.AuthIDs)
		out[key] = value
	}
	return out
}

func (m *Manager) PoolPhysicalCandidates(providerID, upstreamModel string) (PoolPhysicalTarget, bool) {
	if m == nil {
		return PoolPhysicalTarget{}, false
	}
	s := m.poolRuntime.Load()
	if s == nil {
		return PoolPhysicalTarget{}, false
	}
	target, ok := s.physical[[2]string{providerID, upstreamModel}]
	target.AuthIDs = append([]string(nil), target.AuthIDs...)
	return target, ok
}

func (m *Manager) PoolPhysicalCandidatesFor(ctx context.Context, providerID, upstreamModel string) (PoolPhysicalTarget, bool) {
	if summary := contextSummaryFrom(ctx); summary != nil && summary.claims.Pool == "virtual" {
		if !m.contextSummaryRuntimeCurrent(summary) {
			return PoolPhysicalTarget{}, false
		}
		target, found := summary.snapshot.physical[[2]string{providerID, upstreamModel}]
		target.AuthIDs = append([]string(nil), target.AuthIDs...)
		return target, found
	}
	if ctx != nil {
		if ingress, ok := ctx.Value(poolIngressKey{}).(*poolIngress); ok {
			target, found := ingress.snapshot.physical[[2]string{providerID, upstreamModel}]
			target.AuthIDs = append([]string(nil), target.AuthIDs...)
			return target, found
		}
	}
	return m.PoolPhysicalCandidates(providerID, upstreamModel)
}

func (m *Manager) PoolRuntimeCurrent(ctx context.Context) bool {
	if ctx == nil || ctx.Err() != nil {
		return false
	}
	if summary := contextSummaryFrom(ctx); summary != nil {
		return m.contextSummaryRuntimeCurrent(summary)
	}
	ingress, ok := ctx.Value(poolIngressKey{}).(*poolIngress)
	if !ok {
		return true
	}
	s := m.poolRuntime.Load()
	f := m.poolFence.Load()
	return s != nil && f != nil && f.digest == ingress.snapshot.fenceDigest && s.executionDigest == ingress.snapshot.executionDigest && s.expires.After(time.Now())
}

func (m *Manager) PoolHealth() *poolrouting.Health {
	if m != nil {
		if s := m.poolServices.Load(); s != nil {
			return s.health
		}
	}
	return nil
}
func (m *Manager) PoolStatistics() *poolrouting.Statistics {
	if m != nil {
		if s := m.poolServices.Load(); s != nil {
			return s.stats
		}
	}
	return nil
}

// PoolRecoveryEvidence returns the last trusted catalog observations that were
// durably checkpointed by the control plane. It is deliberately read-only and
// never makes a network request; the catalog builder still revalidates the
// provider fingerprint, expiry and protocol before exposing a model.
func (m *Manager) PoolRecoveryEvidence(cfg *config.Config, now time.Time) []poolcatalog.ModelEvidence {
	if m == nil || cfg == nil || cfg.PoolExecution == nil || cfg.PoolRouting == nil {
		return nil
	}
	path := strings.TrimSpace(cfg.PoolExecution.HealthFile)
	if path == "" && cfg.AuthDir != "" {
		path = filepath.Join(cfg.AuthDir, "pool-routing-health-v1.json")
	}
	if path == "" {
		return nil
	}
	checkpoint, err := poolcatalog.NewRecoveryJournal(filepath.Join(filepath.Dir(path), "pool-routing-recovery-v1.json")).Load()
	if err != nil {
		return nil
	}
	// Restore before management builds its catalog. A fresh in-process revoke
	// has a newer sequence and cannot be replaced by an older disk checkpoint.
	if err := poolproof.Default.RestoreCheckpoint(checkpoint.Proofs); err != nil {
		return nil
	}
	bindings := make(map[string][]poolproof.Binding)
	for _, auth := range m.List() {
		if auth == nil || auth.Disabled || !IsConfigAPIKeyAuth(auth) {
			continue
		}
		id := auth.Attributes["pool_provider_id"]
		bindings[id] = append(bindings[id], poolproof.Binding{ProviderID: id, Fingerprint: auth.Attributes["pool_provider_fingerprint"], CredentialID: auth.ID, Protocol: auth.Attributes["pool_wire_protocol"]})
	}
	out := make([]poolcatalog.ModelEvidence, 0, len(checkpoint.Evidence))
	for _, evidence := range checkpoint.Evidence {
		if evidence.ProviderID == "" || evidence.UpstreamModel == "" || evidence.ConfigFingerprint == "" || evidence.Revision == "" || evidence.ObservedAt.IsZero() || evidence.ObservedAt.After(now) || !evidence.ExpiresAt.After(now) {
			continue
		}
		copy := evidence
		copy.Capabilities = append([]string(nil), evidence.Capabilities...)
		if copy.Source == "successful_request" {
			valid := len(bindings[copy.ProviderID]) > 0 && copy.ConfigFingerprint == poolcatalog.ProviderFingerprint(cfg, copy.ProviderID)
			for _, binding := range bindings[copy.ProviderID] {
				proof, ok := poolproof.Default.Lookup(binding, copy.UpstreamModel, now)
				if !ok || binding.Fingerprint != copy.ConfigFingerprint || binding.Protocol != copy.WireProtocol {
					valid = false
					break
				}
				if proof.ExpiresAt.Before(copy.ExpiresAt) {
					copy.ExpiresAt = proof.ExpiresAt
				}
				caps := make(map[string]bool, len(proof.Capabilities))
				for _, capability := range proof.Capabilities {
					caps[capability] = true
				}
				kept := copy.Capabilities[:0]
				for _, capability := range copy.Capabilities {
					if caps[capability] {
						kept = append(kept, capability)
					}
				}
				copy.Capabilities = kept
			}
			if !valid || len(copy.Capabilities) == 0 {
				continue
			}
		}
		copy.UnavailableReason = ""
		out = append(out, copy)
	}
	return out
}

func (m *Manager) PoolRuntimeStatus() (bool, string) {
	if m == nil {
		return false, ""
	}
	s, f := m.poolRuntime.Load(), m.poolFence.Load()
	if s == nil || f == nil || f.digest != s.fenceDigest || !s.expires.After(time.Now()) {
		return false, ""
	}
	return true, s.revision
}

func (m *Manager) closePoolRuntime() error {
	m.poolRuntime.Store(nil)
	if services := m.poolServices.Load(); services != nil {
		services.billing.Close()
		for _, billing := range services.retiredBilling {
			billing.Close()
		}
		if services.stats != nil {
			services.stats.Close()
		}
		if services.recoverySink != nil {
			services.recoverySink.close()
		}
		if services.health == nil {
			return nil
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return services.health.Close(ctx)
	}
	return nil
}

func (m *Manager) PoolRuntimeManifest(now time.Time) (string, error) {
	return m.poolRuntimeManifest(now, false)
}

type poolIngressKey struct{}
type poolIngress struct {
	snapshot   *poolRuntimeSnapshot
	claims     poolrouting.RequestClaims
	started    atomic.Bool
	imageEntry bool
}

func InheritPoolRequest(ctx, source context.Context) context.Context {
	if source != nil {
		if ingress, ok := source.Value(poolIngressKey{}).(*poolIngress); ok {
			return context.WithValue(ctx, poolIngressKey{}, ingress)
		}
	}
	return ctx
}

func (m *Manager) VerifyPoolIngress(ctx context.Context, token, method, path, model string, body []byte) (context.Context, error) {
	sum := sha256.Sum256(body)
	return m.VerifyPoolIngressDigest(ctx, token, method, path, model, hex.EncodeToString(sum[:]))
}

// VerifyPoolIngressDigest accepts a digest computed locally from the complete
// request wire. Callers must finish reading and validating the body before
// admission; a digest supplied by a remote caller is not trusted evidence.
func (m *Manager) VerifyPoolIngressDigest(ctx context.Context, token, method, path, model, digest string) (context.Context, error) {
	return m.verifyPoolIngressDigest(ctx, token, method, path, model, digest, false)
}

// VerifyImagePoolIngressDigest binds the existing virtual image entry to the
// same verified native Images request or explicitly selected GPT Responses tool.
func (m *Manager) VerifyImagePoolIngressDigest(ctx context.Context, token, method, path, sourceModel, digest string, body []byte) (context.Context, error) {
	if method != "POST" || !poolrouting.IsImageIngress(path, sourceModel, body) {
		return ctx, ErrPoolRequestIdentityMismatch
	}
	return m.verifyPoolIngressDigest(ctx, token, method, path, poolrouting.DedicatedImageEntry, digest, true)
}

func (m *Manager) verifyPoolIngressDigest(ctx context.Context, token, method, path, model, digest string, imageEntry bool) (context.Context, error) {
	if len(digest) != sha256.Size*2 {
		return ctx, errors.New("pool routing request digest invalid")
	}
	decoded, err := hex.DecodeString(digest)
	if err != nil || len(decoded) != sha256.Size || hex.EncodeToString(decoded) != digest {
		return ctx, errors.New("pool routing request digest invalid")
	}
	s := m.poolRuntime.Load()
	if s == nil || !s.expires.After(time.Now()) {
		return ctx, ErrPoolRuntimeUnavailable
	}
	if f := m.poolFence.Load(); f == nil || f.digest != s.fenceDigest {
		return ctx, errors.New("pool routing configuration awaiting publication")
	}
	c, err := poolrouting.VerifyRequest(token, map[string][]byte{s.services.settings.KeyID: s.services.key}, time.Now())
	if err != nil {
		return ctx, err
	}
	if c.Method != method || c.Path != path || c.RequestedModel != model || c.RequestDigest != digest {
		return ctx, ErrPoolRequestIdentityMismatch
	}
	if c.PlanRevision != s.revision {
		return ctx, ErrPoolRuntimeRevisionChanged
	}
	plan, ok := s.plan.Lookup(c.RequestedPool, c.RequestedProvider, c.RequestedModel)
	if !ok {
		return ctx, errors.New("pool routing exact entry unavailable")
	}
	ingress := &poolIngress{snapshot: s, claims: c, imageEntry: imageEntry}
	if _, err = ingress.exactTargetPlan(plan); err != nil {
		return ctx, err
	}
	if !m.poolReplay.consume(c.RequestID, time.Now()) {
		return ctx, errors.New("pool routing request already consumed")
	}
	ctx = context.WithValue(ctx, poolIngressKey{}, ingress)
	return nativehistory.WithClientDualIngress(ctx, c.RequestID, c.RequestDigest), nil
}

// PoolModelProviders is a control-plane-compiled exact directory. The sentinel
// reaches the pool entry only; physical executors are chosen inside that entry.
func (m *Manager) PoolModelProviders(model string) []string {
	if m == nil {
		return nil
	}
	s := m.poolRuntime.Load()
	if s == nil {
		return nil
	}
	if f := m.poolFence.Load(); f == nil || f.digest != s.fenceDigest || !s.expires.After(time.Now()) {
		return nil
	}
	// Saved owned entries also need the pool sentinel when their last live
	// registry provider disappears. The signed pool ingress still authorizes
	// the exact provider/model; this sentinel grants no physical credential.
	if s.managed[model] {
		return []string{"pool-routing"}
	}
	return nil
}
