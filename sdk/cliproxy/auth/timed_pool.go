package auth

import (
	"context"
	"errors"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/registry"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/executor"
)

const timedPoolKey = "__cliproxy_timed_pool"
const timedPoolShareOrdinaryKey = "__cliproxy_timed_pool_share_ordinary"

func TimedPoolMember(a *Auth) bool { return a != nil && a.Metadata[timedPoolKey] == true }

// Sharing changes ordinary paid admission only; it never grants timed entitlement.
func TimedPoolShareOrdinary(a *Auth) bool {
	return a != nil && a.Metadata[timedPoolShareOrdinaryKey] == true
}

// The existing HMAC covers CredentialGroup together with user, session, target,
// timestamp and nonce. Merely supplying this header never grants admission.
func timedPoolRequested(opts cliproxyexecutor.Options) bool {
	value, _ := opts.Metadata[cliproxyexecutor.CredentialGroupMetadataKey].(string)
	return strings.HasPrefix(value, "timed:")
}

func timedPoolGrantValid(opts cliproxyexecutor.Options, now time.Time) bool {
	verified, _ := opts.Metadata[cliproxyexecutor.RoutingIdentityVerifiedMetadataKey].(bool)
	value, _ := opts.Metadata[cliproxyexecutor.CredentialGroupMetadataKey].(string)
	parts := strings.Split(value, ":")
	if !verified || len(parts) != 3 || parts[0] != "timed" {
		return false
	}
	start, err1 := strconv.ParseInt(parts[1], 10, 64)
	end, err2 := strconv.ParseInt(parts[2], 10, 64)
	return err1 == nil && err2 == nil && start > 0 && end > start && end-start <= 86400 && now.Unix() >= start && now.Unix() < end
}

func timedPoolAllowed(a *Auth, opts cliproxyexecutor.Options, now time.Time) bool {
	if timedPoolRequested(opts) {
		return TimedPoolMember(a) && timedPoolGrantValid(opts, now)
	}
	return !TimedPoolMember(a) || TimedPoolShareOrdinary(a)
}

// A home dispatch or pinned session may carry an older card snapshot. Locally
// owned pool membership remains authoritative after an administrator changes it.
func (m *Manager) homeTimedPoolAllowed(a *Auth, opts cliproxyexecutor.Options) bool {
	if a == nil {
		return false
	}
	if current, exists := m.GetByID(a.ID); exists {
		return timedPoolAllowed(current, opts, time.Now())
	}
	return timedPoolAllowed(a, opts, time.Now())
}

func (m *Manager) ConfigureTimedPool(ctx context.Context, id string, enabled bool) error {
	return m.ConfigureTimedPoolSharing(ctx, id, &enabled, nil)
}

// Nil fields preserve existing settings so independent controls cannot overwrite
// each other with an older management snapshot.
func (m *Manager) ConfigureTimedPoolSharing(ctx context.Context, id string, enabled, shareOrdinary *bool) error {
	m.mu.Lock()
	a := m.auths[id]
	if a == nil || IsConfigAPIKeyAuth(a) || IsPluginVirtualAuth(a) {
		m.mu.Unlock()
		return errors.New("persistent card not found")
	}
	if enabled != nil && *enabled {
		if EvaluationEnabled(a) || SchedulingLocked(a) || StandbyForAuth(a).Enabled {
			m.mu.Unlock()
			return errors.New("stop evaluation, unlock and remove standby pairing before adding to timed pool")
		}
		for _, other := range m.auths {
			if state := StandbyForAuth(other); state.Enabled && state.PrimaryID == id {
				m.mu.Unlock()
				return errors.New("remove the primary card's standby pairing before adding to timed pool")
			}
		}
	}
	copy := a.Clone()
	if copy.Metadata == nil {
		copy.Metadata = map[string]any{}
	}
	if enabled != nil {
		copy.Metadata[timedPoolKey] = *enabled
	}
	if shareOrdinary != nil {
		copy.Metadata[timedPoolShareOrdinaryKey] = *shareOrdinary
	}
	if err := m.persist(ctx, copy); err != nil {
		m.mu.Unlock()
		return err
	}
	m.auths[id] = copy
	m.mu.Unlock()
	m.publishStandbyCards(id)
	return nil
}

// Timed buyers share one rotation across sessions. Ordinary affinity, premium
// user ranks and card weights cannot pin a buyer outside this dedicated pool.
func (m *Manager) pickTimedPool(ctx context.Context, providers []string, model string, opts cliproxyexecutor.Options, tried map[string]struct{}) (*Auth, ProviderExecutor, string, error) {
	if !timedPoolGrantValid(opts, time.Now()) {
		return nil, nil, "", &Error{Code: "timed_pool_closed", Message: "timed pool entitlement is missing or expired", HTTPStatus: 403}
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, "", err
	}
	wanted := map[string]bool{}
	for _, provider := range providers {
		wanted[provider] = true
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	available := []*Auth{}
	for _, card := range m.auths {
		if !poolLeafCandidateAllowed(ctx, card) {
			continue
		}
		provider := executorKeyFromAuth(card)
		if !wanted[provider] || m.executors[provider] == nil || !TimedPoolMember(card) || card.Disabled || SchedulingLocked(card) || EvaluationEnabled(card) || DisposablePoolExpired(card, time.Now()) {
			continue
		}
		if _, used := tried[card.ID]; used {
			continue
		}
		if !m.authSupportsRouteModel(registry.GetGlobalRegistry(), card, model) {
			continue
		}
		ready, err := m.availableAuthsForRouteModel([]*Auth{card}, provider, model, time.Now())
		if err != nil || len(ready) == 0 {
			continue
		}
		available = append(available, card)
	}
	if len(available) == 0 {
		return nil, nil, "", &Error{Code: "timed_pool_unavailable", Message: "no available card in today's timed pool", HTTPStatus: 503}
	}
	sort.Slice(available, func(i, j int) bool { return available[i].ID < available[j].ID })
	selected := available[m.timedPoolCursor%uint64(len(available))]
	m.timedPoolCursor++
	selected.EnsureIndex()
	provider := executorKeyFromAuth(selected)
	return selected.Clone(), m.executors[provider], provider, nil
}
