package auth

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"strings"
	"time"

	internalconfig "github.com/router-for-me/CLIProxyAPI/v7/internal/config"
	log "github.com/sirupsen/logrus"
	"golang.org/x/net/proxy"
)

const standbyKey = "__cliproxy_standby"
const standbyHeldKey = "__cliproxy_standby_held_by"
const standbyQuotaKey = "__cliproxy_standby_quota"
const standbyWindow = 30 * time.Minute
const standbyProbeInterval = 5 * time.Minute

// StandbyState is the durable, single-card journal for a primary/backup pair.
// The backup owns the journal; enabled flags are reconciled from it after a
// partial write or restart. It never contains proxy URLs or credentials.
type StandbyState struct {
	Enabled         bool        `json:"enabled"`
	PrimaryID       string      `json:"primary_id,omitempty"`
	Active          bool        `json:"active"`
	ManualEnabled   bool        `json:"manual_enabled,omitempty"`
	ManualDisabled  bool        `json:"manual_disabled,omitempty"`
	SOCKSFailures   int         `json:"socks_failures"`
	Switches        []time.Time `json:"switches,omitempty"`
	NextProbe       time.Time   `json:"next_probe,omitempty"`
	Reason          string      `json:"reason,omitempty"`
	RecoveryAllowed bool        `json:"recovery_allowed"`
	LastProbe       string      `json:"last_probe,omitempty"`
	Blocked         string      `json:"blocked,omitempty"`
}

type standbyQuotaObservation struct {
	Available bool      `json:"available"`
	At        time.Time `json:"at"`
}

func readStandbyMetadata(a *Auth, key string, out any) {
	if a == nil {
		return
	}
	b, err := json.Marshal(a.Metadata[key])
	if err == nil {
		_ = json.Unmarshal(b, out)
	}
}

func StandbyForAuth(a *Auth) StandbyState {
	var state StandbyState
	readStandbyMetadata(a, standbyKey, &state)
	return state
}

func putStandby(a *Auth, state StandbyState) {
	if a.Metadata == nil {
		a.Metadata = map[string]any{}
	}
	a.Metadata[standbyKey] = state
}

func observeStandbyQuota(a *Auth, available bool, now time.Time) {
	if a.Metadata == nil {
		a.Metadata = map[string]any{}
	}
	a.Metadata[standbyQuotaKey] = standbyQuotaObservation{Available: available, At: now}
}

func standbyHasQuota(a *Auth, now time.Time) bool {
	var observation standbyQuotaObservation
	readStandbyMetadata(a, standbyQuotaKey, &observation)
	return a != nil && observation.Available && !observation.At.IsZero() &&
		now.Sub(observation.At) <= standbyWindow && !confirmedQuotaExhausted(a, now) &&
		!cyberPolicyCardStopped(a) && !DisposablePoolExpired(a, now)
}

func standbySwitches(state StandbyState, now time.Time) []time.Time {
	var times []time.Time
	for _, at := range state.Switches {
		if at.After(now.Add(-standbyWindow)) {
			times = append(times, at)
		}
	}
	return times
}

func standbyCompatible(primary, backup *Auth) bool {
	return primary != nil && backup != nil && primary.ID != backup.ID &&
		primary.Provider == backup.Provider && CredentialGroupForAuth(primary) == CredentialGroupForAuth(backup) &&
		RoutingChannelForAuth(primary) == RoutingChannelForAuth(backup)
}

// ConfigureStandby reserves a card without changing admission policy. A card
// may participate in only one pair; chains and cycles are deliberately refused.
func (m *Manager) ConfigureStandby(ctx context.Context, backupID, primaryID string, enabled bool) error {
	m.mu.Lock()
	backup := m.auths[backupID]
	if backup == nil || IsConfigAPIKeyAuth(backup) || IsPluginVirtualAuth(backup) {
		m.mu.Unlock()
		return errors.New("standby credential not found or not persistent")
	}
	state := StandbyForAuth(backup)
	primaryID = strings.TrimSpace(primaryID)
	enabled = enabled && primaryID != ""
	if !enabled {
		primaryID = ""
	}
	if state.Enabled == enabled && state.PrimaryID == primaryID {
		m.mu.Unlock()
		return nil
	}
	if enabled {
		primary := m.auths[primaryID]
		if TimedPoolMember(primary) || TimedPoolMember(backup) {
			m.mu.Unlock()
			return errors.New("timed pool cards cannot join standby pairs")
		}
		if !standbyCompatible(primary, backup) || IsConfigAPIKeyAuth(primary) || IsPluginVirtualAuth(primary) {
			m.mu.Unlock()
			return errors.New("standby requires a different card with the same provider, pool and scheduling channel")
		}
		for id, card := range m.auths {
			other := StandbyForAuth(card)
			if id == backupID || !other.Enabled {
				continue
			}
			if id == primaryID || other.PrimaryID == primaryID || other.PrimaryID == backupID {
				m.mu.Unlock()
				return errors.New("card already belongs to another standby pair")
			}
		}
	}
	copy := backup.Clone()
	state.Enabled, state.PrimaryID = enabled, primaryID
	state.Active, state.ManualEnabled, state.ManualDisabled = false, false, false
	state.RecoveryAllowed = false
	state.NextProbe = time.Time{}
	state.Reason, state.LastProbe = "", ""
	state.SOCKSFailures, state.Blocked = 0, ""
	if !enabled {
		state.PrimaryID = ""
	}
	putStandby(copy, state)
	// Detaching preserves both cards' current status. A new pair starts reserved.
	if enabled {
		setStandbyDisabled(copy, true)
	}
	if err := m.persist(ctx, copy); err != nil {
		m.mu.Unlock()
		return err
	}
	m.auths[backupID] = copy
	m.releaseStaleStandbyHoldsLocked()
	m.mu.Unlock()
	m.publishStandbyCards(backupID)
	m.reconcileStandby(ctx, time.Now())
	return nil
}

// SetStandbyManualStatus handles operator changes that must update the pair
// journal rather than fighting its recovery loop. Non-pair cards use Update.
func (m *Manager) SetStandbyManualStatus(ctx context.Context, id string, disabled bool) (bool, error) {
	m.mu.Lock()
	card := m.auths[id]
	if card == nil {
		m.mu.Unlock()
		return false, nil
	}
	if state := StandbyForAuth(card); state.Enabled {
		// An operator can enable a reserved card independently of its primary.
		// Only automatic pair swaps use quota evidence and the rolling limit.
		copy := card.Clone()
		state.ManualEnabled = !disabled && !state.Active
		state.ManualDisabled = disabled
		state.Blocked = ""
		putStandby(copy, state)
		setStandbyDisabled(copy, disabled)
		copy.UpdatedAt = time.Now()
		if err := m.persist(ctx, copy); err != nil {
			m.mu.Unlock()
			return true, err
		}
		m.auths[id] = copy
		m.mu.Unlock()
		m.publishStandbyCards(id)
		return true, nil
	}
	for _, backup := range m.auths {
		state := StandbyForAuth(backup)
		if !state.Enabled || !state.Active || state.PrimaryID != id {
			continue
		}
		if disabled {
			state.RecoveryAllowed = false
			state.Blocked = "manual_stop_requires_manual_enable"
			err := m.saveStandbyLocked(ctx, backup, state)
			m.mu.Unlock()
			return true, err
		}
		err := m.switchStandbyLocked(ctx, backup, card, state, false, "operator_restored", time.Now())
		m.mu.Unlock()
		if err == nil {
			m.publishStandbyCards(backup.ID, card.ID)
		}
		return true, err
	}
	m.mu.Unlock()
	return false, nil
}

// ReconcileStandby is also used after management status changes, so a manual
// primary stop does not have to wait for the periodic monitor.
func (m *Manager) ReconcileStandby(ctx context.Context) { m.reconcileStandby(ctx, time.Now()) }

func setStandbyDisabled(a *Auth, disabled bool) {
	a.Disabled = disabled
	if a.Metadata == nil {
		a.Metadata = map[string]any{}
	}
	a.Metadata["disabled"] = disabled
	if disabled {
		a.Status = StatusDisabled
	} else {
		a.Status = StatusActive
	}
}

// publishStandbyCards uses the same durable lease fence as an operator stop.
// In-flight bindings remain fenced until their original requests finish.
func (m *Manager) publishStandbyCards(ids ...string) {
	for _, id := range ids {
		// Evict only cached selections, not live execution sessions. The
		// scheduler's SetCardDisabled keeps in-flight admission leases fenced.
		m.mu.Lock()
		for sessionID, cards := range m.homeRuntimeAuths {
			delete(cards, id)
			if len(cards) == 0 {
				delete(m.homeRuntimeAuths, sessionID)
			}
		}
		m.mu.Unlock()
		m.RefreshSchedulerEntry(id)
	}
}

func (m *Manager) saveStandbyLocked(ctx context.Context, backup *Auth, state StandbyState) error {
	copy := backup.Clone()
	putStandby(copy, state)
	if err := m.persist(ctx, copy); err != nil {
		return err
	}
	m.auths[backup.ID] = copy
	return nil
}

// The journal is committed before flags are published. A failed secondary flag
// write is recoverable from this journal, which Load/Update always reapply.
func (m *Manager) switchStandbyLocked(ctx context.Context, backup, primary *Auth, state StandbyState, active bool, reason string, now time.Time) error {
	if !standbyCompatible(primary, backup) {
		return errors.New("pair_configuration_changed")
	}
	manual := !active && reason == "operator_restored"
	if !manual {
		state.Switches = standbySwitches(state, now)
	}
	if !manual && len(state.Switches) >= 2 {
		return errors.New("switch_limit_2_per_30_minutes")
	}
	target := primary
	if active {
		target = backup
	}
	if !manual && !standbyHasQuota(target, now) {
		return errors.New("target_quota_unknown_or_exhausted")
	}
	if active && (backup.SchedulerHealthCooldownUntil.After(now) || authHealthScore(backup) <= schedulerHealthCooldownThreshold) {
		return errors.New("standby_health_stopped")
	}
	state.Active, state.Reason, state.Blocked = active, reason, ""
	// A real pair transition returns the card to automatic standby operation.
	state.ManualEnabled = false
	if !manual {
		state.Switches = append(state.Switches, now)
	}
	state.SOCKSFailures = 0
	state.NextProbe = time.Time{}
	if active {
		state.NextProbe = now.Add(standbyProbeInterval)
		state.RecoveryAllowed = !primary.Disabled && primary.Status != StatusDisabled
	}
	copy := backup.Clone()
	putStandby(copy, state)
	setStandbyDisabled(copy, !active)
	if err := m.persist(ctx, copy); err != nil {
		return err
	}
	m.auths[backup.ID] = copy
	m.applyStandbyJournalLocked(copy, now)
	// Publish both records under one scheduler lock. No selector can observe
	// the old primary enabled together with the newly enabled backup.
	if m.scheduler != nil {
		s := m.scheduler
		s.mu.Lock()
		for _, card := range []*Auth{m.auths[primary.ID], copy} {
			s.upsertAuthLocked(card.Clone(), now)
			s.admission.SetCardDisabled(card.ID, card.Disabled, now)
			if card.Disabled && s.affinity != nil {
				s.affinity.InvalidateAuth(card.ID)
			}
		}
		s.mu.Unlock()
	}
	if err := m.persist(ctx, m.auths[primary.ID]); err != nil {
		log.WithField("primary_id", primary.ID).WithError(err).Error("standby_flag_write_deferred_to_journal")
	}
	log.WithFields(log.Fields{"primary_id": primary.ID, "backup_id": backup.ID, "active": active, "reason": reason, "switches_in_window": len(state.Switches)}).Info("standby_pair_switched")
	return nil
}

func (m *Manager) applyStandbyJournalLocked(backup *Auth, now time.Time) {
	state := StandbyForAuth(backup)
	if !state.Enabled {
		return
	}
	primary := m.auths[state.PrimaryID]
	setStandbyDisabled(backup, state.ManualDisabled || (!state.Active && !state.ManualEnabled))
	if primary == nil {
		setStandbyDisabled(backup, state.ManualDisabled || !state.ManualEnabled)
		return
	}
	if state.Active {
		if primary.Metadata == nil {
			primary.Metadata = map[string]any{}
		}
		primary.Metadata[standbyHeldKey] = backup.ID
		setStandbyDisabled(primary, true)
	} else if primary.Metadata[standbyHeldKey] == backup.ID {
		delete(primary.Metadata, standbyHeldKey)
		setStandbyDisabled(primary, false)
		// Only the stop owned by this pair is released. Quota and policy stops
		// remain authoritative and are checked before a recovery transition.
		primary.SchedulerHealthCooldownUntil = time.Time{}
		primary.SchedulerHealthCooldownSuppressed = false
		primary.SchedulerConsecutiveFailure = 0
		primary.SchedulerConsecutive429 = 0
		primary.SchedulerConsecutiveTimeout = 0
		primary.SchedulerConsecutiveTransient = 0
		primary.UpdatedAt = now
	}
}

func (m *Manager) restoreStandbyJournalsLocked(now time.Time) {
	m.releaseStaleStandbyHoldsLocked()
	for _, backup := range m.auths {
		m.applyStandbyJournalLocked(backup, now)
	}
}

// A detached pair no longer owns its old primary. Keep the primary's current
// status; only an explicit enable may restore it. This also repairs a restart
// after the new backup journal was saved before the old primary flag.
func (m *Manager) releaseStaleStandbyHoldsLocked() {
	for _, primary := range m.auths {
		owner, _ := primary.Metadata[standbyHeldKey].(string)
		if owner == "" {
			continue
		}
		state := StandbyForAuth(m.auths[owner])
		if !state.Enabled || state.PrimaryID != primary.ID {
			delete(primary.Metadata, standbyHeldKey)
		}
	}
}

func (m *Manager) effectiveStandbyProxy(a *Auth) string {
	if a != nil && strings.TrimSpace(a.ProxyURL) != "" {
		return a.ProxyURL
	}
	if cfg, ok := m.runtimeConfig.Load().(*internalconfig.Config); ok && cfg != nil {
		return cfg.ProxyURL
	}
	return ""
}

func socks5Result(result Result, proxyURL string) bool {
	if result.Success || result.Error == nil || isContextCanceledResult(result) {
		return false
	}
	u, err := url.Parse(proxyURL)
	if err != nil || (u.Scheme != "socks5" && u.Scheme != "socks5h") {
		return false
	}
	if result.Error.HTTPStatus != 0 {
		return false
	}
	text := strings.ToLower(result.Error.Code + " " + result.Error.Message)
	for _, marker := range []string{"socks", "err_proxy_", "err_tunnel_", "err_connection_", "err_socket_", "err_timed_out"} {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
}

func (m *Manager) recordStandbyResultLocked(ctx context.Context, a *Auth, result Result, now time.Time) {
	if result.Success {
		observeStandbyQuota(a, true, now)
	}
	if isConfirmedQuotaError(result.Error) {
		observeStandbyQuota(a, false, now)
	}
	for _, backup := range m.auths {
		state := StandbyForAuth(backup)
		if !state.Enabled || state.Active || state.PrimaryID != a.ID {
			continue
		}
		if socks5Result(result, m.effectiveStandbyProxy(a)) {
			state.SOCKSFailures++
		} else {
			state.SOCKSFailures = 0
		}
		if err := m.saveStandbyLocked(ctx, backup, state); err != nil {
			log.WithError(err).WithField("backup_id", backup.ID).Error("standby_failure_counter_write_failed")
		}
	}
}

func (m *Manager) reconcileStandby(ctx context.Context, now time.Time) {
	var changed []string
	m.mu.Lock()
	for _, backup := range m.auths {
		state := StandbyForAuth(backup)
		if !state.Enabled || state.Active || state.ManualDisabled {
			continue
		}
		primary := m.auths[state.PrimaryID]
		if primary == nil {
			continue
		}
		work := SchedulerWorkStateForAuth(primary, now)
		reason := ""
		if primary.Disabled || primary.Status == StatusDisabled {
			reason = "operator_disabled"
		} else if state.SOCKSFailures >= 10 {
			reason = "socks5_failures"
		} else if work.Status == "stopped" {
			reason = work.Reason
		} else if schedulerHealthControlEnabled.Load() && primary.SchedulerHealthCooldownSuppressed && authHealthScore(primary) <= schedulerHealthCooldownThreshold {
			// A usable replacement can override the ordinary-card floor, but
			// only as part of the journaled pair swap. Never stop the primary
			// first and then discover that the replacement could not be saved.
			reason = "health_score_zero"
		}
		if reason == "" {
			continue
		}
		if err := m.switchStandbyLocked(ctx, backup, primary, state, true, reason, now); err != nil {
			if state.Blocked != err.Error() {
				state.Blocked = err.Error()
				_ = m.saveStandbyLocked(ctx, backup, state)
			}
			continue
		}
		changed = append(changed, primary.ID, backup.ID)
	}
	m.mu.Unlock()
	m.publishStandbyCards(changed...)
}

// A recovery probe performs an actual SOCKS CONNECT to the provider, with the
// configured proxy authentication and remote DNS. It sends no model request.
func probeStandbySOCKS(ctx context.Context, a *Auth, rawProxy string) error {
	u, err := url.Parse(rawProxy)
	if err != nil || u.Host == "" || (u.Scheme != "socks5" && u.Scheme != "socks5h") {
		return errors.New("socks5_proxy_required")
	}
	var credentials *proxy.Auth
	if u.User != nil {
		password, _ := u.User.Password()
		credentials = &proxy.Auth{User: u.User.Username(), Password: password}
	}
	target := ""
	if a.Attributes != nil {
		target = a.Attributes["base_url"]
	}
	if target == "" {
		target, _ = a.Metadata["base_url"].(string)
	}
	if target != "" {
		parsed, err := url.Parse(target)
		if err != nil || parsed.Hostname() == "" {
			return errors.New("invalid_provider_target")
		}
		port := parsed.Port()
		if port == "" {
			port = "443"
		}
		target = net.JoinHostPort(parsed.Hostname(), port)
	} else {
		switch a.Provider {
		case "codex":
			target = "chatgpt.com:443"
		case "xai":
			target = "api.x.ai:443"
		case "gemini", "gemini-cli":
			target = "generativelanguage.googleapis.com:443"
		case "claude":
			target = "api.anthropic.com:443"
		default:
			return errors.New("provider_probe_target_missing")
		}
	}
	dialer, err := proxy.SOCKS5("tcp", u.Host, credentials, &net.Dialer{Timeout: 10 * time.Second})
	if err != nil {
		return errors.New("socks5_dialer_failed")
	}
	bounded, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	connection, err := dialer.(proxy.ContextDialer).DialContext(bounded, "tcp", target)
	if err != nil {
		return errors.New("socks5_probe_failed")
	}
	return connection.Close()
}

func (m *Manager) probeStandbyPairs(ctx context.Context, now time.Time, probe func(context.Context, *Auth, string) error) {
	for _, card := range m.List() {
		state := StandbyForAuth(card)
		if !state.Enabled || !state.Active || state.ManualDisabled || state.NextProbe.After(now) {
			continue
		}
		m.mu.Lock()
		backup := m.auths[card.ID]
		state = StandbyForAuth(backup)
		primary := m.auths[state.PrimaryID]
		if primary == nil || !state.Enabled || !state.Active || state.ManualDisabled || state.NextProbe.After(now) {
			m.mu.Unlock()
			continue
		}
		state.NextProbe = now.Add(standbyProbeInterval)
		if err := m.saveStandbyLocked(ctx, backup, state); err != nil {
			m.mu.Unlock()
			continue
		}
		candidate := primary.Clone()
		proxyURL := m.effectiveStandbyProxy(candidate)
		m.mu.Unlock()
		errProbe := probe(ctx, candidate, proxyURL)
		m.mu.Lock()
		backup = m.auths[card.ID]
		state = StandbyForAuth(backup)
		primary = m.auths[state.PrimaryID]
		changed := false
		if state.Enabled && state.Active && !state.ManualDisabled && primary != nil && primary.ID == candidate.ID && m.effectiveStandbyProxy(primary) == proxyURL {
			state.LastProbe = "failed"
			if errProbe == nil {
				state.LastProbe = "connected"
			}
			if errProbe == nil && state.RecoveryAllowed {
				if err := m.switchStandbyLocked(ctx, backup, primary, state, false, "socks5_recovered", now); err != nil {
					state.Blocked = err.Error()
				} else {
					changed = true
				}
			} else if !state.RecoveryAllowed {
				state.Blocked = "manual_stop_requires_manual_enable"
			}
			if !changed {
				_ = m.saveStandbyLocked(ctx, backup, state)
			}
		}
		m.mu.Unlock()
		if changed {
			m.publishStandbyCards(card.ID, candidate.ID)
		}
	}
}

func (m *Manager) runStandbyMonitor(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			m.reconcileStandby(ctx, now)
			m.probeStandbyPairs(ctx, now, probeStandbySOCKS)
		}
	}
}
