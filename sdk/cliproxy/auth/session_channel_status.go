package auth

import (
	"context"
	"strings"
	"time"
)

func sessionChannelEligible(level string, fresh bool, channel string) bool {
	if channel == "short" {
		return true
	}
	if !fresh {
		return false
	}
	switch strings.ToUpper(strings.TrimSpace(level)) {
	case "C":
		return channel == "vip1" || channel == "vip2"
	case "D":
		return channel == "vip2"
	default:
		return false
	}
}

// SessionChannelStatus observes the same durable leases used by model requests.
// Expired leases remain explicit unassigned snapshots; reads never renew them.
func (m *Manager) SessionChannelStatus(p RoutingPrincipal, sessionID string, now time.Time) (RoutingSessionSnapshot, error) {
	return m.SessionChannelStatusContext(context.Background(), p, sessionID, now)
}

// SessionChannelStatusContext is the cancellable read-only status path. It
// evaluates lease expiry in a local view and never enters a writer transaction.
func (m *Manager) SessionChannelStatusContext(ctx context.Context, p RoutingPrincipal, sessionID string, now time.Time) (RoutingSessionSnapshot, error) {
	var result RoutingSessionSnapshot
	if err := validateRoutingPrincipal(p); err != nil {
		return result, err
	}
	p, err := m.resolveRoutingPoolPolicyContext(ctx, p)
	if err != nil {
		return result, err
	}
	store, _, err := m.routingAuthority()
	if err != nil {
		return result, err
	}
	cards := m.List()
	snapshot, err := store.readSnapshot(ctx, now, false)
	if err != nil {
		return result, err
	}
	state := snapshot.readOnlyRoutingState(p.Group, now)
	if err := requireRoutingSession(state, p, sessionID); err != nil {
		return result, err
	}
	if state.Routing.Managed {
		result = buildRoutingSnapshotReadOnly(state, cards, p, sessionID, now)
	} else {
		result = buildSessionChannelSnapshotReadOnly(state, cards, p, sessionID, now)
	}
	return result, nil
}

func buildSessionChannelSnapshot(state *admissionState, cards []*Auth, p RoutingPrincipal, sessionID string, now time.Time) RoutingSessionSnapshot {
	return buildSessionChannelSnapshotMode(state, cards, p, sessionID, now, true)
}

func buildSessionChannelSnapshotReadOnly(state *admissionState, cards []*Auth, p RoutingPrincipal, sessionID string, now time.Time) RoutingSessionSnapshot {
	return buildSessionChannelSnapshotMode(state, cards, p, sessionID, now, false)
}

func buildSessionChannelSnapshotMode(state *admissionState, cards []*Auth, p RoutingPrincipal, sessionID string, now time.Time, recordCapacity bool) RoutingSessionSnapshot {
	result := buildRoutingSnapshotMode(state, cards, p, sessionID, now, recordCapacity)
	poolPolicy := effectiveRoutingPoolPolicy(state, p)
	result.VIPUsage = accountVIPUsageForPool(state, p.UserID, p.Level, p.Group)
	result.SelectionMode = "existing_matching"
	result.Enabled = poolPolicy.matching && !state.Routing.Managed
	result.MatchingEnabled = result.Enabled
	result.Mode, result.ReasonCode = "enabled", ""
	if !result.Enabled {
		result.Mode, result.ReasonCode = "disabled", "FEATURE_DISABLED"
	} else if !p.SnapshotFresh {
		result.Mode, result.ReasonCode = "degraded", "USER_LEVEL_SNAPSHOT_EXPIRED"
	}
	result.PolicyVersion = AdmissionPolicyVersion(poolPolicy.config, poolPolicy.matching)
	// Existing matching has no v2 rolling-window quota. Do not imply one.
	result.WindowBudget = UserWindowBudget{CountingMode: "not_applicable"}
	result.RecommendedChannel = nil
	if !poolPolicy.matching {
		result.VIPUsage = map[string]*VIPChannelUsage{}
		return result
	}
	available := routingCards(cards, p, now)
	for i := range result.Options {
		option := &result.Options[i]
		option.Eligible = sessionChannelEligible(p.Level, p.SnapshotFresh, option.Channel)
		option.Selectable, option.ReasonCodes = false, []string{}
		option.UserConcurrentLimit, option.UserRemainingSessions, option.NewSessionAdmissibleCount = nil, nil, nil
		if usage := result.VIPUsage[option.Channel]; usage != nil {
			option.UserActiveSessions = usage.Active
			option.UserConcurrentLimit, option.UserRemainingSessions = &usage.Max, &usage.Remaining
		}
		if !option.Eligible {
			option.ReasonCodes = append(option.ReasonCodes, "LEVEL_NOT_ELIGIBLE")
			continue
		}
		if !result.Enabled {
			option.ReasonCodes = append(option.ReasonCodes, "FEATURE_DISABLED")
			continue
		}
		if result.Assignment.State == "assigned" {
			continue
		}
		lastReason := "NO_ROUTING_CAPACITY"
		for _, card := range available {
			if RoutingChannelForAuth(card) != option.Channel {
				continue
			}
			probeEvents := state.Events
			preview := !recordCapacity
			if !preview {
				probeEvents = copyAdmissionEvents(state.Events)
			}
			probe := &MemoryAdmissionStore{events: probeEvents, routing: state.Routing, disabledCards: state.DisabledCards}
			decision := probe.admitLocal(AdmissionRequest{Now: now, CardID: card.ID, SessionLimitsExempt: SchedulingLocked(card), UserID: p.UserID, UserEmail: p.Email, SessionID: sessionID,
				Pool: normalizeAdmissionPool(p.Group), UserLevel: p.Level, Channel: option.Channel, TrustedIdentity: true, LevelSnapshotFresh: p.SnapshotFresh,
				ReserveOnly: true, previewOnly: preview}, poolPolicy.config)
			if decision.Allowed {
				option.Selectable = true
				break
			}
			lastReason = decision.Reason
		}
		if !option.Selectable {
			option.ReasonCodes = append(option.ReasonCodes, lastReason)
		} else if result.RecommendedChannel == nil {
			channel := option.Channel
			result.RecommendedChannel = &channel
		}
	}
	return result
}

func (m *Manager) EnterSessionChannel(p RoutingPrincipal, sessionID, idempotencyKey string, request RoutingAdmissionRequest, now time.Time) (RoutingAdmissionResponse, error) {
	return m.admitRoutingSession(p, sessionID, idempotencyKey, request, now, true)
}
