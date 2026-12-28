package auth

import (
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
	"github.com/router-for-me/CLIProxyAPI/v7/internal/util"
	log "github.com/sirupsen/logrus"
)

const directCallHealthWindow = 10 * time.Minute

var directCallHealthCooldowns = [...]time.Duration{
	10 * time.Minute, 30 * time.Minute, time.Hour, 2 * time.Hour, 5 * time.Hour, 12 * time.Hour,
}

type directHealthBucket struct {
	Second    int64 `json:"second"`
	Successes int64 `json:"successes"`
	Failures  int64 `json:"failures"`
}

type directHealthState struct {
	Buckets           [600]directHealthBucket
	WindowStart       int64
	LastOutcome       int64
	CooldownUntil     int64
	Level             int
	LastOnlyProtected bool
}

type directHealthAvailability struct {
	Disabled      bool
	CooldownUntil int64
}

type directHealthView struct {
	Providers map[string]directHealthAvailability
}

type directHealthProvider struct {
	Kind     string
	Disabled bool
}

type directCallHealth struct {
	// This mutex never nests with Manager, scheduler, admission or persistence locks.
	mu          sync.Mutex
	configureMu sync.Mutex
	persistMu   sync.Mutex
	view        atomic.Pointer[directHealthView]
	providers   map[string]directHealthProvider
	coverage    map[string][][]string
	states      map[string]*directHealthState
	now         func() time.Time
	path        string
	loadBlocked bool
	version     uint64
	written     uint64
	pending     bool
	persistErr  string
}

type directHealthSavedProvider struct {
	Buckets       []directHealthBucket `json:"buckets,omitempty"`
	WindowStart   int64                `json:"window_start"`
	LastOutcome   int64                `json:"last_outcome"`
	CooldownUntil int64                `json:"cooldown_until"`
	Level         int                  `json:"level"`
}

type directHealthSaved struct {
	Version   int                                  `json:"version"`
	Providers map[string]directHealthSavedProvider `json:"providers"`
}

func (h *directCallHealth) clock() time.Time {
	if h.now != nil {
		return h.now()
	}
	return time.Now()
}

// configureDirectCallHealth runs only at a configuration publication boundary.
// Directory resolution and restart loading never run on the selection path.
func (m *Manager) configureDirectCallHealth(cfg *config.Config) {
	if m == nil || cfg == nil {
		return
	}
	h := &m.directHealth
	h.configureMu.Lock()
	defer h.configureMu.Unlock()
	providers, coverage := directHealthTopology(cfg)
	path := ""
	if cfg.AuthDir != "" {
		if dir, err := util.ResolveAuthDir(cfg.AuthDir); err == nil {
			path = filepath.Join(dir, ".direct-call-health", "state.json")
		}
	}
	h.mu.Lock()
	previousPath := h.path
	first := h.providers == nil
	h.mu.Unlock()
	var saved directHealthSaved
	loadErr := ""
	if path != "" && (first || path != previousPath) {
		raw, err := os.ReadFile(path)
		if err != nil && !os.IsNotExist(err) {
			loadErr = "health_state_read_failed"
		} else if err == nil && (json.Unmarshal(raw, &saved) != nil || saved.Version != 1) {
			loadErr = "health_state_invalid"
		}
	}
	now := h.clock().Unix()
	h.mu.Lock()
	defer h.mu.Unlock()
	if first || path != previousPath {
		h.path = path
		h.persistErr = loadErr
		h.loadBlocked = loadErr != ""
		if h.states == nil {
			h.states = make(map[string]*directHealthState)
		}
		for name, state := range saved.Providers {
			if _, exists := h.states[name]; exists {
				continue
			}
			h.states[name] = restoreDirectHealthState(state, now)
		}
	}
	h.providers = providers
	h.coverage = coverage
	for name := range h.states {
		if _, found := providers[name]; !found {
			delete(h.states, name)
		}
	}
	// A configuration change may remove the last alternative. Never retain an
	// automatic stop that would leave any currently advertised model unserved.
	names := make([]string, 0, len(h.states))
	for name := range h.states {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		state := h.states[name]
		if state.CooldownUntil > now && !h.canStopLocked(name, now) {
			state.CooldownUntil = 0
			state.WindowStart = now
			state.Buckets = [600]directHealthBucket{}
			state.LastOnlyProtected = true
		}
	}
	h.publishLocked()
	h.changedLocked()
}

func restoreDirectHealthState(saved directHealthSavedProvider, now int64) *directHealthState {
	level := max(0, min(saved.Level, len(directCallHealthCooldowns)))
	state := &directHealthState{WindowStart: saved.WindowStart, LastOutcome: saved.LastOutcome, CooldownUntil: saved.CooldownUntil, Level: level}
	for _, b := range saved.Buckets {
		if b.Second > now-600 && b.Second <= now && b.Successes >= 0 && b.Failures >= 0 {
			state.Buckets[b.Second%600] = b
		}
	}
	return state
}

// directHealthTopology precomputes model coverage so recording an outcome never
// scans credential configuration, accesses storage or takes admission locks.
func directHealthTopology(cfg *config.Config) (map[string]directHealthProvider, map[string][][]string) {
	providers := make(map[string]directHealthProvider)
	models := make(map[string]map[string]bool)
	for _, kind := range config.DirectCallKindsForConfig(cfg) {
		catalog := config.DirectCallProviders(cfg, kind)
		for _, provider := range catalog {
			providers[provider.ID] = directHealthProvider{Kind: kind, Disabled: provider.Disabled}
			for _, model := range provider.Models {
				public := config.DirectCallPublicModelID(model)
				if public == "" {
					continue
				}
				key := kind + "\x00" + strings.ToLower(public)
				if models[key] == nil {
					models[key] = make(map[string]bool)
				}
				models[key][provider.ID] = true
			}
		}
		for public, chain := range cfg.DirectCallFallback[kind] {
			if !chain.Enabled {
				continue
			}
			eligible := make(map[string]bool)
			for _, step := range chain.Steps {
				for _, provider := range catalog {
					if provider.ID != step.Provider && provider.LegacyID != step.Provider {
						continue
					}
					for _, model := range provider.Models {
						if model.Name == step.Model || model.Alias == step.Model {
							eligible[provider.ID] = true
						}
					}
				}
			}
			models[kind+"\x00"+strings.ToLower(strings.TrimSpace(public))] = eligible
		}
	}
	coverage := make(map[string][][]string)
	for _, candidates := range models {
		names := make([]string, 0, len(candidates))
		for name := range candidates {
			names = append(names, name)
		}
		for _, name := range names {
			coverage[name] = append(coverage[name], names)
		}
	}
	return providers, coverage
}

func (h *directCallHealth) publishLocked() {
	view := &directHealthView{Providers: make(map[string]directHealthAvailability, len(h.providers))}
	for name, p := range h.providers {
		entry := directHealthAvailability{Disabled: p.Disabled}
		if state := h.states[name]; state != nil {
			entry.CooldownUntil = state.CooldownUntil
		}
		view.Providers[name] = entry
	}
	h.view.Store(view)
}

// DirectCallProviderAvailable is an allocation-free, lock-free selection read.
// Expiry automatically reopens a provider without waiting for a timer or write.
// Unknown names are left to the existing selector rather than affecting cards.
func (m *Manager) DirectCallProviderAvailable(name string) bool {
	if m == nil {
		return true
	}
	h := &m.directHealth
	view := h.view.Load()
	if view == nil {
		return true
	}
	provider, exists := view.Providers[name]
	return !exists || (!provider.Disabled && provider.CooldownUntil <= h.clock().Unix())
}

func (h *directCallHealth) canStopLocked(name string, now int64) bool {
	groups := h.coverage[name]
	if len(groups) == 0 {
		return false
	}
	for _, candidates := range groups {
		alternative := false
		for _, other := range candidates {
			p, exists := h.providers[other]
			if other == name || !exists || p.Disabled {
				continue
			}
			state := h.states[other]
			if state == nil || state.CooldownUntil <= now {
				alternative = true
				break
			}
		}
		if !alternative {
			return false
		}
	}
	return true
}

func (state *directHealthState) counts(now int64) (successes, failures int64) {
	for _, b := range state.Buckets {
		if b.Second > now-600 && b.Second <= now {
			successes += b.Successes
			failures += b.Failures
		}
	}
	return
}

// RecordDirectCallHealth accepts exactly one final upstream outcome per attempt.
// Callers exclude user cancellations and never count bootstrap/HTTP 200 as a
// successful streamed business response.
func (m *Manager) RecordDirectCallHealth(provider string, success bool) {
	if m == nil {
		return
	}
	h := &m.directHealth
	now := h.clock().Unix()
	h.mu.Lock()
	defer h.mu.Unlock()
	p, exists := h.providers[provider]
	if !exists || p.Disabled {
		return
	}
	state := h.states[provider]
	if state == nil {
		state = &directHealthState{WindowStart: now}
		h.states[provider] = state
	}
	if state.CooldownUntil > now {
		// Late outcomes cannot erase or extend a committed automatic stop.
		return
	}
	if state.CooldownUntil != 0 {
		state.WindowStart = now
		state.CooldownUntil = 0
		state.Buckets = [600]directHealthBucket{}
		h.publishLocked()
	}
	if state.LastOutcome != 0 && now-state.LastOutcome >= int64(directCallHealthWindow/time.Second) {
		// No requests during a whole window cannot prove sustained recovery.
		state.WindowStart = now
		state.Buckets = [600]directHealthBucket{}
	}
	state.LastOutcome = now
	bucket := &state.Buckets[now%600]
	if bucket.Second != now {
		*bucket = directHealthBucket{Second: now}
	}
	if success {
		bucket.Successes++
	} else {
		bucket.Failures++
	}
	successes, failures := state.counts(now)
	state.LastOnlyProtected = false
	if failures > successes {
		if h.canStopLocked(provider, now) {
			index := min(state.Level, len(directCallHealthCooldowns)-1)
			state.CooldownUntil = now + int64(directCallHealthCooldowns[index]/time.Second)
			state.Level = min(state.Level+1, len(directCallHealthCooldowns))
			h.publishLocked()
		} else {
			state.LastOnlyProtected = true
		}
	} else if now-state.WindowStart >= int64(directCallHealthWindow/time.Second) && successes+failures > 0 {
		// An idle period alone is not evidence of recovery: this branch requires
		// a new successful/healthy-window outcome and never runs on expiry reads.
		state.Level = 0
	}
	h.changedLocked()
}

// DirectCallHealthStatus returns only counters and operational state, never
// provider credentials, request payloads or upstream error bodies.
func (m *Manager) DirectCallHealthStatus() map[string]any {
	result := make(map[string]any)
	if m == nil {
		return result
	}
	h := &m.directHealth
	now := h.clock().Unix()
	h.mu.Lock()
	defer h.mu.Unlock()
	for name, provider := range h.providers {
		var successes, failures, until, start int64
		level, protected := 0, false
		if state := h.states[name]; state != nil {
			if state.CooldownUntil == 0 || state.CooldownUntil > now {
				successes, failures = state.counts(now)
			}
			until, start, level, protected = state.CooldownUntil, state.WindowStart, state.Level, state.LastOnlyProtected
		}
		if until <= now {
			until = 0
		}
		var rate any
		if successes+failures > 0 {
			rate = 100 * float64(successes) / float64(successes+failures)
		}
		result[name] = map[string]any{
			"kind": provider.Kind, "successes": successes, "failures": failures,
			"success_rate": rate, "cooldown_until": until, "level": level,
			"manual_disabled": provider.Disabled, "last_only_protected": protected,
			"available": !provider.Disabled && until == 0, "window_start": start,
			"persistence_error": h.persistErr,
		}
	}
	return result
}

// ResetDirectCallHealth immediately reopens an automatically stopped provider.
// It does not change manually disabled configuration or erase escalation.
func (m *Manager) ResetDirectCallHealth(provider string) error {
	if m == nil {
		return errors.New("provider health is unavailable")
	}
	h := &m.directHealth
	now := h.clock().Unix()
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, exists := h.providers[provider]; !exists {
		return errors.New("unknown direct-call provider")
	}
	level := 0
	if state := h.states[provider]; state != nil {
		level = state.Level
	}
	h.states[provider] = &directHealthState{WindowStart: now, Level: level}
	h.publishLocked()
	h.changedLocked()
	return nil
}

func (h *directCallHealth) changedLocked() {
	h.version++
	if h.path == "" || h.loadBlocked || h.pending {
		return
	}
	h.pending = true
	go h.persistLoop()
}

// persistLoop coalesces outcomes and performs all JSON and disk work outside
// the health lock. It exits when caught up, so idle managers own no worker.
func (h *directCallHealth) persistLoop() {
	for {
		time.Sleep(250 * time.Millisecond)
		err := h.persist()
		h.mu.Lock()
		if err != nil || h.written == h.version || h.path == "" || h.loadBlocked {
			h.pending = false
			h.mu.Unlock()
			return
		}
		h.mu.Unlock()
	}
}

func (h *directCallHealth) persist() error {
	h.persistMu.Lock()
	defer h.persistMu.Unlock()
	h.mu.Lock()
	if h.path == "" || h.loadBlocked || h.written == h.version {
		h.mu.Unlock()
		return nil
	}
	path, version := h.path, h.version
	now := h.clock().Unix()
	saved := directHealthSaved{Version: 1, Providers: make(map[string]directHealthSavedProvider, len(h.states))}
	for name, state := range h.states {
		p := directHealthSavedProvider{WindowStart: state.WindowStart, LastOutcome: state.LastOutcome, CooldownUntil: state.CooldownUntil, Level: state.Level}
		for _, b := range state.Buckets {
			if b.Second > now-600 && b.Second <= now && b.Successes+b.Failures > 0 {
				p.Buckets = append(p.Buckets, b)
			}
		}
		saved.Providers[name] = p
	}
	h.mu.Unlock()
	raw, err := json.Marshal(saved)
	if err == nil {
		err = os.MkdirAll(filepath.Dir(path), 0700)
	}
	if err == nil {
		err = os.WriteFile(path+".next", raw, 0600)
	}
	if err == nil {
		err = os.Rename(path+".next", path)
	}
	h.mu.Lock()
	if path == h.path {
		if err == nil {
			h.written = version
			h.persistErr = ""
		} else {
			h.persistErr = "health_state_write_failed"
		}
	}
	h.mu.Unlock()
	if err != nil {
		log.Warn("direct_call_health_state_write_failed")
	}
	return err
}

// flushDirectCallHealth is for orderly shutdown; request paths never wait for it.
func (m *Manager) flushDirectCallHealth() error {
	if m == nil {
		return nil
	}
	return m.directHealth.persist()
}
