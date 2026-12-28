package auth

import (
	"errors"
	"strings"
	"time"
)

// ClearCardSessionBindings removes both durable admission leases and the
// process-local session-affinity cache for one card. It is intentionally
// operator-only; request-time callers must continue using normal admission
// release rules.
func (m *Manager) ClearCardSessionBindings(authID string) (releasedLeases, removedAffinity int, err error) {
	if m == nil || m.scheduler == nil {
		return 0, 0, errors.New("scheduler unavailable")
	}
	authID = strings.TrimSpace(authID)
	if authID == "" {
		return 0, 0, errors.New("auth id is required")
	}
	if auth, ok := m.GetByID(authID); !ok || auth == nil {
		return 0, 0, errors.New("auth not found")
	}
	// Home/WebSocket execution sessions cache the selected auth separately from
	// the scheduler. Clear that cache before releasing routing leases so an
	// existing conversation cannot continue to reuse the disabled card.
	m.clearCardHomeRuntimeAuths(authID)

	m.scheduler.mu.Lock()
	store := m.scheduler.admission
	schedulerAffinity := m.scheduler.affinity
	m.scheduler.mu.Unlock()
	if store == nil {
		return 0, 0, errors.New("admission unavailable")
	}

	releasedLeases, err = store.ReleaseCardBindings(authID, "manual_card_binding_clear", time.Now().UTC())
	if err != nil {
		return 0, 0, err
	}

	// The built-in scheduler affinity and Manager selector normally point at
	// the same object. Keep this deduplicated so the result is deterministic
	// for custom hosts that wire them separately.
	seen := map[*SessionAffinitySelector]bool{}
	clearAffinity := func(selector *SessionAffinitySelector) {
		if selector == nil || seen[selector] {
			return
		}
		seen[selector] = true
		removedAffinity += selector.ClearAuthBindings(authID)
	}
	clearAffinity(schedulerAffinity)
	if selector, ok := m.selector.(*SessionAffinitySelector); ok {
		clearAffinity(selector)
	} else if selector, ok := m.selector.(interface{ ClearAuthBindings(string) int }); ok {
		// Selector implementations may expose a second cache for legacy
		// model routing; clear it alongside the v2 scheduler cache.
		removedAffinity += selector.ClearAuthBindings(authID)
	}
	return releasedLeases, removedAffinity, nil
}
