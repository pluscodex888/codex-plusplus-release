package auth

import (
	"context"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/executor"
	"time"
)

func (m *Manager) pickNextLegacy(ctx context.Context, provider, model string, opts cliproxyexecutor.Options, tried map[string]struct{}) (*Auth, ProviderExecutor, error) {
	var executor ProviderExecutor
	selected, _, err := m.scheduler.pickWithModelPools(ctx, provider, []string{provider}, model, opts, tried, func(o cliproxyexecutor.Options, x map[string]struct{}) (*Auth, string, error) {
		a, e, err := m.pickNextLegacyRaw(ctx, provider, model, o, x)
		executor = e
		return a, provider, err
	})
	return selected, executor, err
}
func (m *Manager) pickNextMixedLegacy(ctx context.Context, providers []string, model string, opts cliproxyexecutor.Options, tried map[string]struct{}) (*Auth, ProviderExecutor, string, error) {
	var executor ProviderExecutor
	selected, provider, err := m.scheduler.pickWithModelPools(ctx, "mixed", providers, model, opts, tried, func(o cliproxyexecutor.Options, x map[string]struct{}) (*Auth, string, error) {
		a, e, p, err := m.pickNextMixedLegacyRaw(ctx, providers, model, o, x)
		executor = e
		return a, p, err
	})
	return selected, executor, provider, err
}
func (m *Manager) pickNextViaHome(ctx context.Context, model string, opts cliproxyexecutor.Options, tried map[string]struct{}) (*Auth, ProviderExecutor, string, error) {
	var executor ProviderExecutor
	selected, provider, err := m.scheduler.pickWithModelPools(ctx, "home", nil, model, opts, tried, func(o cliproxyexecutor.Options, x map[string]struct{}) (*Auth, string, error) {
		a, e, p, err := m.pickNextViaHomeRaw(ctx, model, o, x)
		executor = e
		return a, p, err
	})
	return selected, executor, provider, err
}
func (m *Manager) finishRejectedAdmission(selected *Auth) {
	if selected == nil {
		return
	}
	if selected.admissionRef != nil {
		m.scheduler.admission.RejectRequest(*selected.admissionRef, time.Now())
	}
	if selected.schedulerLease {
		m.releaseSchedulerAuth(selected.ID)
	}
}

// ReleaseUserRoutingSession is for explicitly authenticated manual termination.
// Socket disconnect is intentionally not a manual lease cancellation.
func (m *Manager) ReleaseUserRoutingSession(userID, sessionID string) {
	if m == nil || m.scheduler == nil || userID == "" || sessionID == "" {
		return
	}
	m.scheduler.admission.mutateEvents(func(s *MemoryAdmissionStore) {
		s.mu.Lock()
		defer s.mu.Unlock()
		for i := range s.events {
			e := &s.events[i]
			if e.Active && e.UserID == userID && e.SessionID == sessionID {
				e.Active = false
				e.ReleaseReason = "manual_release"
				e.ReleasedAt = time.Now()
			}
		}
	})
}
