package poolrouting

import (
	"context"
	"errors"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/poolcatalog"
)

const healthWindow = 600

var healthCooldowns = [...]time.Duration{10 * time.Minute, 30 * time.Minute, time.Hour, 2 * time.Hour, 5 * time.Hour, 12 * time.Hour}

var ErrHealthCatalogChanged = errors.New("pool health catalog revision changed")

type HealthOutcome uint8

const (
	HealthNeutral HealthOutcome = iota // Cancellation or no actual upstream attempt.
	HealthSuccess                      // A complete protocol terminal response.
	HealthFailure                      // Actual upstream failure, including after output.
)

// HealthAttempt is a process-local, single-use result ticket. Persisted epochs
// fence restart state; the owner also rejects tickets from another Health.
type HealthAttempt struct {
	ProviderID string `json:"provider_id"`
	Epoch      uint64 `json:"epoch"`
	AttemptID  uint64 `json:"attempt_id"`
	owner      *Health
}

type healthBucket struct {
	Second    int64 `json:"second"`
	Successes int64 `json:"successes"`
	Failures  int64 `json:"failures"`
}

type healthState struct {
	Buckets                                 [healthWindow]healthBucket
	Epoch                                   uint64
	Level                                   int
	WindowStart, LastOutcome, CooldownUntil int64
	Protected                               bool
	Active                                  map[uint64]uint64
}

type healthPublished struct {
	CooldownUntil int64
	Epoch         uint64
}
type healthChannel struct {
	name, kind string
	disabled   bool
	models     map[string]int64
	state      atomic.Pointer[healthPublished]
}
type healthCandidate struct {
	provider, model string
	expires         int64
}
type healthTopology struct {
	catalogRevision string
	providers       map[string]*healthChannel
	coverage        map[string][][]healthCandidate
}

// Health owns a short isolated result lock. Selection reads only immutable
// topology and atomic per-provider state; no manager/admission locks or I/O.
type Health struct {
	mu                              sync.Mutex
	view                            atomic.Pointer[healthTopology]
	topology                        *healthTopology
	states                          map[string]*healthState
	now                             func() time.Time
	nextAttempt                     uint64
	closed                          atomic.Bool
	path                            string
	version, written, failedVersion uint64
	pending                         bool
	persistErr                      string
	notify                          chan struct{}
	persistWrite                    func(string, []byte) error
}

type ProviderHealthView struct {
	Name              string   `json:"name"`
	Kind              string   `json:"kind"`
	Available         bool     `json:"available"`
	ManualDisabled    bool     `json:"manual_disabled"`
	Successes         int64    `json:"successes"`
	Failures          int64    `json:"failures"`
	SuccessRate       *float64 `json:"success_rate"`
	CooldownUntil     int64    `json:"cooldown_until"`
	Level             int      `json:"level"`
	Epoch             uint64   `json:"epoch"`
	WindowStart       int64    `json:"window_start"`
	LastOnlyProtected bool     `json:"last_only_protected"`
}

type HealthView struct {
	Providers          map[string]ProviderHealthView `json:"providers"`
	Revision           uint64                        `json:"revision"`
	PersistencePending bool                          `json:"persistence_pending"`
	PersistenceError   string                        `json:"persistence_error,omitempty"`
}

func (h *Health) clock() time.Time {
	if h.now != nil {
		return h.now()
	}
	return time.Now()
}

func healthBrand(brand string) string {
	brand = strings.ToLower(strings.TrimSpace(brand))
	switch brand {
	case "glm":
		return "zhipu"
	case "gemini", "vertex":
		return "google"
	}
	return brand
}

// Configure does not activate routing. It deliberately accepts temporarily
// unavailable catalog models so a later manual stop/expiry cannot retain an old
// available topology. The management save boundary validates full model claims.
func (h *Health) Configure(cfg *config.PoolRoutingConfig, catalog poolcatalog.Snapshot) error {
	if h == nil || h.closed.Load() {
		return errors.New("pool health is closed")
	}
	if err := config.ValidatePoolRouting(cfg); err != nil {
		return err
	}
	topology := &healthTopology{catalogRevision: catalog.Revision, providers: map[string]*healthChannel{}, coverage: map[string][][]healthCandidate{}}
	models := map[[2]string]poolcatalog.Model{}
	for _, p := range catalog.Providers {
		if p.ID == "" || topology.providers[p.ID] != nil {
			return errors.New("pool health provider identity is missing or duplicate")
		}
		channel := &healthChannel{name: p.Name, kind: p.Kind, disabled: p.Disabled, models: map[string]int64{}}
		for _, model := range p.Models {
			key := [2]string{p.ID, model.UpstreamModel}
			if _, exists := models[key]; exists {
				return errors.New("pool health upstream identity is duplicate")
			}
			models[key] = model
			if model.Selectable && model.AvailabilityUntil() > 0 {
				channel.models[model.UpstreamModel] = model.AvailabilityUntil()
			}
		}
		topology.providers[p.ID] = channel
	}
	if cfg != nil {
		for _, model := range cfg.VirtualModels {
			var candidates []healthCandidate
			members := map[string]bool{}
			steps, _ := poolcatalog.EffectiveVirtualSteps(model, catalog)
			for _, step := range steps {
				actual, exists := models[[2]string{step.ProviderID, step.UpstreamModel}]
				if !exists || !actual.Selectable || actual.AvailabilityUntil() == 0 || healthBrand(actual.Brand) != healthBrand(model.Brand) {
					continue
				}
				candidates = append(candidates, healthCandidate{step.ProviderID, step.UpstreamModel, actual.AvailabilityUntil()})
				members[step.ProviderID] = true
			}
			for id := range members {
				topology.coverage[id] = append(topology.coverage[id], candidates)
			}
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed.Load() {
		return errors.New("pool health is closed")
	}
	if h.states == nil {
		h.states = map[string]*healthState{}
	}
	previousTopology := h.topology
	h.topology = topology
	for id, node := range topology.providers {
		state := h.states[id]
		if state == nil {
			state = &healthState{Epoch: 1, WindowStart: h.clock().Unix(), Active: map[uint64]uint64{}}
			h.states[id] = state
		} else if previousTopology != nil && (previousTopology.providers[id] == nil || previousTopology.providers[id].disabled != node.disabled) {
			state.Epoch++
			state.Active = map[uint64]uint64{}
		}
		node.state.Store(&healthPublished{state.CooldownUntil, state.Epoch})
	}
	// Removing an alternative must never preserve an automatic last-channel stop.
	ids := make([]string, 0, len(topology.providers))
	for id := range topology.providers {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	now := h.clock().Unix()
	for _, id := range ids {
		state := h.states[id]
		if state.CooldownUntil > now && !healthCanStop(topology, id, now) {
			h.reopenLocked(id, now, true)
		}
	}
	h.view.Store(topology)
	h.changedLocked()
	return nil
}

func healthRawAvailable(node *healthChannel, now int64) bool {
	if node == nil || node.disabled {
		return false
	}
	state := node.state.Load()
	return state != nil && state.CooldownUntil <= now
}

// Only the configured candidates for each exact virtual model protect its last
// channel. Owned cards and unrelated same-brand models are never substitutes.
func healthCanStop(topology *healthTopology, providerID string, now int64) bool {
	groups := topology.coverage[providerID]
	if len(groups) == 0 {
		return false
	}
	for _, group := range groups {
		selfEligible, alternative := false, false
		for _, candidate := range group {
			node := topology.providers[candidate.provider]
			if node == nil || node.disabled || candidate.expires <= now {
				continue
			}
			if candidate.provider == providerID {
				selfEligible = true
				continue
			}
			if healthRawAvailable(node, now) {
				alternative = true
			}
		}
		if selfEligible && !alternative {
			return false
		}
	}
	return true
}

func healthAvailable(topology *healthTopology, providerID, model string, now int64) bool {
	if topology == nil {
		return false
	}
	node := topology.providers[providerID]
	if node == nil || node.disabled {
		return false
	}
	valid := false
	if model != "" {
		valid = node.models[model] > now
	} else {
		for _, expires := range node.models {
			if expires > now {
				valid = true
				break
			}
		}
	}
	if !valid {
		return false
	}
	return healthRawAvailable(node, now) || !healthCanStop(topology, providerID, now)
}

func (h *Health) Available(providerID string) bool { return h.AvailableFor(providerID, "") }

func (h *Health) AvailableFor(providerID, upstreamModel string) bool {
	return h != nil && !h.closed.Load() && healthAvailable(h.view.Load(), providerID, upstreamModel, h.clock().Unix())
}

func (h *Health) publishLocked(id string) {
	if h.topology == nil || h.topology.providers[id] == nil {
		return
	}
	s := h.states[id]
	h.topology.providers[id].state.Store(&healthPublished{s.CooldownUntil, s.Epoch})
}

func (h *Health) reopenLocked(id string, now int64, protected bool) {
	s := h.states[id]
	s.Epoch++
	s.CooldownUntil, s.LastOutcome, s.WindowStart = 0, 0, now
	s.Buckets = [healthWindow]healthBucket{}
	s.Active = map[uint64]uint64{}
	s.Protected = protected
	h.publishLocked(id)
}

func (h *Health) Begin(providerID string) (HealthAttempt, bool) { return h.BeginFor(providerID, "") }

func (h *Health) BeginFor(providerID, upstreamModel string) (HealthAttempt, bool) {
	if h == nil || h.closed.Load() {
		return HealthAttempt{}, false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.clock().Unix()
	if h.closed.Load() || !healthAvailable(h.topology, providerID, upstreamModel, now) {
		return HealthAttempt{}, false
	}
	s := h.states[providerID]
	if s.CooldownUntil != 0 {
		h.reopenLocked(providerID, now, s.CooldownUntil > now)
		h.changedLocked()
	}
	h.nextAttempt++
	if s.Active == nil {
		s.Active = map[uint64]uint64{}
	}
	s.Active[h.nextAttempt] = s.Epoch
	return HealthAttempt{ProviderID: providerID, Epoch: s.Epoch, AttemptID: h.nextAttempt, owner: h}, true
}

func (s *healthState) counts(now int64) (successes, failures int64) {
	for _, b := range s.Buckets {
		if b.Second > now-healthWindow && b.Second <= now {
			successes += b.Successes
			failures += b.Failures
		}
	}
	return
}

// Record returns false for duplicate/forged/late tickets. Neutral outcomes are
// consumed but never count as model failures. All work remains in this isolated
// in-memory component; persistence is queued and coalesced separately.
func (h *Health) Record(attempt HealthAttempt, outcome HealthOutcome) bool {
	if h == nil || attempt.owner != h || h.closed.Load() || outcome > HealthFailure {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed.Load() || h.topology == nil || h.topology.providers[attempt.ProviderID] == nil {
		return false
	}
	s := h.states[attempt.ProviderID]
	now := h.clock().Unix()
	if s.CooldownUntil != 0 && s.CooldownUntil <= now {
		h.reopenLocked(attempt.ProviderID, now, false)
		h.changedLocked()
	}
	if s.Epoch != attempt.Epoch || s.Active[attempt.AttemptID] != attempt.Epoch {
		return false
	}
	delete(s.Active, attempt.AttemptID)
	if outcome == HealthNeutral {
		return true
	}
	if s.LastOutcome == 0 && now-s.WindowStart >= healthWindow || s.LastOutcome != 0 && now-s.LastOutcome >= healthWindow {
		s.WindowStart = now
		s.Buckets = [healthWindow]healthBucket{}
	}
	s.LastOutcome = now
	bucket := &s.Buckets[now%healthWindow]
	if bucket.Second != now {
		*bucket = healthBucket{Second: now}
	}
	if outcome == HealthSuccess {
		bucket.Successes++
	} else {
		bucket.Failures++
	}
	successes, failures := s.counts(now)
	s.Protected = false
	if failures > successes {
		if healthCanStop(h.topology, attempt.ProviderID, now) {
			s.CooldownUntil = now + int64(healthCooldowns[min(s.Level, len(healthCooldowns)-1)]/time.Second)
			s.Level = min(s.Level+1, len(healthCooldowns))
			s.Epoch++
			s.Active = map[uint64]uint64{}
		} else {
			s.Protected = true
		}
	} else if now-s.WindowStart >= healthWindow && successes+failures > 0 {
		s.Level = 0
	}
	h.publishLocked(attempt.ProviderID)
	h.changedLocked()
	return true
}

// Restore clears only the automatic health stop. Manual provider disablement
// and escalation history remain intact; old attempts lose their epoch.
func (h *Health) Restore(providerID string) error {
	return h.restore(providerID, "")
}

// CatalogRevision identifies the immutable evidence topology, independently of
// the health event counter. Selection and management observations do not lock.
func (h *Health) CatalogRevision() string {
	if h != nil {
		if topology := h.view.Load(); topology != nil {
			return topology.catalogRevision
		}
	}
	return ""
}

// RestoreForCatalog checks the revision under the same lock as restoration so
// a concurrent control-plane publication cannot restore a different topology.
func (h *Health) RestoreForCatalog(providerID, revision string) error {
	if revision == "" {
		return ErrHealthCatalogChanged
	}
	return h.restore(providerID, revision)
}

func (h *Health) restore(providerID, revision string) error {
	if h == nil || h.closed.Load() {
		return errors.New("pool health is closed")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed.Load() {
		return errors.New("pool health is closed")
	}
	if revision != "" && (h.topology == nil || h.topology.catalogRevision != revision) {
		return ErrHealthCatalogChanged
	}
	if h.topology == nil || h.topology.providers[providerID] == nil {
		return errors.New("unknown pool provider")
	}
	h.reopenLocked(providerID, h.clock().Unix(), false)
	h.changedLocked()
	return nil
}

func (h *Health) View() HealthView {
	out := HealthView{Providers: map[string]ProviderHealthView{}}
	if h == nil {
		out.PersistenceError = "health_unavailable"
		return out
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	out.Revision, out.PersistencePending, out.PersistenceError = h.version, h.path != "" && h.written != h.version, h.persistErr
	if h.topology == nil {
		return out
	}
	now := h.clock().Unix()
	for id, channel := range h.topology.providers {
		s := h.states[id]
		v := ProviderHealthView{Name: channel.name, Kind: channel.kind, ManualDisabled: channel.disabled, Epoch: s.Epoch, Level: s.Level, WindowStart: s.WindowStart}
		v.Available = !h.closed.Load() && healthAvailable(h.topology, id, "", now)
		v.LastOnlyProtected = s.Protected || s.CooldownUntil > now && v.Available
		if s.CooldownUntil > now && !v.Available {
			v.CooldownUntil = s.CooldownUntil
		}
		if s.CooldownUntil == 0 || s.CooldownUntil > now {
			v.Successes, v.Failures = s.counts(now)
		}
		if v.Successes+v.Failures > 0 {
			rate := 100 * float64(v.Successes) / float64(v.Successes+v.Failures)
			v.SuccessRate = &rate
		}
		out.Providers[id] = v
	}
	return out
}

// Flush waits for the separate persistence worker; request paths never call it.
func (h *Health) Flush(ctx context.Context) error {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	target := h.version
	for h.path != "" && h.written < target {
		if h.failedVersion >= target && h.persistErr != "" {
			err := errors.New(h.persistErr)
			h.mu.Unlock()
			return err
		}
		if !h.pending {
			h.pending = true
			go h.persistLoop()
		}
		done := h.notify
		h.mu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-done:
		}
		h.mu.Lock()
	}
	h.mu.Unlock()
	return nil
}

func (h *Health) Close(ctx context.Context) error {
	if h == nil {
		return nil
	}
	h.closed.Store(true)
	return h.Flush(ctx)
}
