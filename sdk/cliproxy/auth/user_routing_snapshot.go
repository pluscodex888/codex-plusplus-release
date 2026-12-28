package auth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"strings"
	"time"
)

// RoutingPrincipal is supplied by the authenticated service boundary, never by
// desktop JSON. Account quotas span devices and managed sources.
type RoutingPrincipal struct {
	UserID, Level, SourceID, Group string
	// Email is the authenticated Answer registration email. It is supplied by
	// the service boundary (never by desktop JSON) and is retained on durable
	// admission leases so pre-bound sessions remain attributable before their
	// first model request.
	Email         string
	SnapshotFresh bool
	poolPolicy    *routingPoolPolicy
}

type routingPoolPolicy struct {
	config   AdmissionConfig
	matching bool
}

func (m *Manager) resolveRoutingPoolPolicy(p RoutingPrincipal) (RoutingPrincipal, error) {
	return m.resolveRoutingPoolPolicyContext(context.Background(), p)
}

func (m *Manager) resolveRoutingPoolPolicyContext(ctx context.Context, p RoutingPrincipal) (RoutingPrincipal, error) {
	config, matching, err := m.AdmissionPolicyForPoolContext(ctx, p.Group)
	if err != nil {
		return p, err
	}
	p.poolPolicy = &routingPoolPolicy{config: config, matching: matching}
	return p, nil
}

// readOnlyRoutingState builds a request-local view. Expiry is evaluated in
// memory so status reads remain accurate, but no cleanup event, revision, or
// durable state is written by the read path.
func (snapshot *admissionReadSnapshot) readOnlyRoutingState(pool string, now time.Time) *admissionState {
	state := snapshot.readState(copyAdmissionEvents(snapshot.poolEvents(pool)))
	local := &MemoryAdmissionStore{events: state.Events, disabledCards: state.DisabledCards}
	local.expireAndPruneLocked(now)
	state.Events = local.events
	return state
}

func effectiveRoutingPoolPolicy(state *admissionState, p RoutingPrincipal) routingPoolPolicy {
	if p.poolPolicy != nil {
		return *p.poolPolicy
	}
	return routingPoolPolicy{config: state.Policy, matching: state.Matching || state.Routing.Managed && state.Routing.Policy.Enabled}
}

type RoutingAssignment struct {
	State                string     `json:"state"`
	ActualChannel        *string    `json:"actual_channel"`
	LeaseVersion         *string    `json:"lease_version"`
	BoundAt              *time.Time `json:"bound_at"`
	LastMessageAt        *time.Time `json:"last_message_at"`
	RequestStatus        *string    `json:"request_status"`
	IdleRemainingSeconds *int64     `json:"idle_remaining_seconds"`
	ReasonCode           string     `json:"reason_code,omitempty"`
}

type RoutingOption struct {
	ReturningReservedEligible bool     `json:"returning_reserved_eligible"`
	Channel                   string   `json:"channel"`
	Eligible                  bool     `json:"eligible"`
	Selectable                bool     `json:"selectable"`
	ReasonCodes               []string `json:"reason_codes"`
	UserActiveSessions        int      `json:"user_active_sessions"`
	UserConcurrentLimit       *int     `json:"user_concurrent_limit"`
	UserRemainingSessions     *int     `json:"user_remaining_sessions"`
	NewSessionAdmissibleCount *int     `json:"new_session_admissible_count"`
	AdmissionKindPreview      *string  `json:"admission_kind_preview"`
}

type RoutingChannelCapacity struct {
	ActiveUsers               int       `json:"active_users"`
	ActiveSessions            int       `json:"active_sessions"`
	CapacityOccupiedSessions  *int      `json:"capacity_occupied_sessions"`
	CapacitySessions          *int      `json:"capacity_sessions"`
	BaseCapacitySessions      *int      `json:"base_capacity_sessions"`
	ReturningReservedSessions *int      `json:"returning_reserved_sessions"`
	RemainingSessions         *int      `json:"remaining_sessions"`
	Utilization               *float64  `json:"utilization"`
	Congestion                string    `json:"congestion"`
	SampledAt                 time.Time `json:"sampled_at"`
}

type RoutingSessionSnapshot struct {
	CredentialGroup    string                             `json:"credential_group"`
	VIPUsage           map[string]*VIPChannelUsage        `json:"vip_usage"`
	SelectionMode      string                             `json:"selection_mode,omitempty"`
	SessionID          string                             `json:"session_id"`
	SessionRevision    string                             `json:"session_revision"`
	SnapshotRevision   string                             `json:"snapshot_revision"`
	Enabled            bool                               `json:"enabled"`
	Mode               string                             `json:"mode"`
	MatchingEnabled    bool                               `json:"matching_enabled"`
	PolicyVersion      string                             `json:"policy_version"`
	CatalogVersion     string                             `json:"catalog_version"`
	ServerTime         time.Time                          `json:"server_time"`
	Level              string                             `json:"level"`
	ReasonCode         string                             `json:"reason_code,omitempty"`
	Assignment         RoutingAssignment                  `json:"assignment"`
	WindowBudget       UserWindowBudget                   `json:"window_budget"`
	RecommendedChannel *string                            `json:"recommended_channel"`
	Options            []RoutingOption                    `json:"options"`
	CapacityRevision   string                             `json:"capacity_revision"`
	Channels           map[string]*RoutingChannelCapacity `json:"channels"`
}

func (r *userRoutingState) routingMode(p RoutingPrincipal, now time.Time) (string, string) {
	if !r.Managed || !r.Policy.Enabled {
		return "disabled", "FEATURE_DISABLED"
	}
	if !p.SnapshotFresh {
		return "degraded", "USER_LEVEL_SNAPSHOT_EXPIRED"
	}
	// New API owns the user creation window. CPA's legacy history coverage
	// must not disable channel selection after a restart or policy change.
	return "enabled", ""
}

func routingAssignment(event admissionEvent, now time.Time) RoutingAssignment {
	result := RoutingAssignment{State: "unassigned", ReasonCode: "SESSION_NOT_ASSIGNED"}
	if !event.Active {
		if event.ReleaseReason != "" {
			result.ReasonCode = event.ReleaseReason
		}
		return result
	}
	idle := admissionIdleTimeout(event.Channel)
	remaining := max(int64(0), int64(event.LastRequestAt.Add(idle).Sub(now).Seconds()))
	status := "idle"
	if len(event.Requests) > 0 {
		status = "in_flight"
	}
	for _, request := range event.Requests {
		if request.Streaming {
			status = "streaming"
		}
	}
	result.State, result.ReasonCode = "assigned", ""
	result.ActualChannel, result.LeaseVersion = &event.Channel, &event.Version
	result.BoundAt = &event.At
	if event.RequestCount > 0 {
		result.LastMessageAt = &event.LastRequestAt
	}
	result.RequestStatus, result.IdleRemainingSeconds = &status, &remaining
	return result
}

func routingCards(cards []*Auth, p RoutingPrincipal, now time.Time) []*Auth {
	result := make([]*Auth, 0, len(cards))
	for _, card := range cards {
		if card == nil || card.Disabled || card.Status == StatusDisabled || !authMatchesCredentialGroup(card, p.Group) || SchedulerWorkStatus(card, now) != "schedulable" {
			continue
		}
		result = append(result, card)
	}
	return result
}

func buildRoutingSnapshot(state *admissionState, cards []*Auth, p RoutingPrincipal, sessionID string, now time.Time) RoutingSessionSnapshot {
	return buildRoutingSnapshotMode(state, cards, p, sessionID, now, true)
}

func buildRoutingSnapshotReadOnly(state *admissionState, cards []*Auth, p RoutingPrincipal, sessionID string, now time.Time) RoutingSessionSnapshot {
	return buildRoutingSnapshotMode(state, cards, p, sessionID, now, false)
}

func buildRoutingSnapshotMode(state *admissionState, cards []*Auth, p RoutingPrincipal, sessionID string, now time.Time, recordCapacity bool) RoutingSessionSnapshot {
	if recordCapacity {
		recordRoutingCapacityInputs(state, cards, now)
	}
	r := state.Routing
	key := routingSessionKey(p.UserID, sessionID)
	mode, reason := r.routingMode(p, now)
	poolPolicy := effectiveRoutingPoolPolicy(state, p)
	// Preserve historical usage diagnostics, but advertise no local user-window
	// quota: the authenticated New API admission layer owns that decision.
	window := userWindowBudgetForPool(state.Events, p.UserID, sessionID, p.Group, now, r.Policy)
	window.CountingMode, window.Limit, window.Remaining, window.NextSlotAt = "not_applicable", 0, 0, nil
	if !poolPolicy.matching {
		mode, reason = "disabled", "FEATURE_DISABLED"
	}
	level := strings.ToUpper(p.Level)
	if !p.SnapshotFresh || (level != "C" && level != "D") {
		level = "A"
	}
	result := RoutingSessionSnapshot{VIPUsage: accountVIPUsageForPool(state, p.UserID, p.Level, p.Group), SessionID: sessionID, SessionRevision: strconv.FormatUint(r.SessionRevisions[key], 10),
		SnapshotRevision: strconv.FormatUint(r.UserRevisions[p.UserID], 10), Enabled: r.Managed && r.Policy.Enabled && poolPolicy.matching,
		Mode: mode, MatchingEnabled: mode == "enabled", PolicyVersion: r.PolicyVersion, CatalogVersion: r.CatalogVersion,
		ServerTime: now.UTC(), Level: level, ReasonCode: reason, Assignment: RoutingAssignment{State: "unassigned", ReasonCode: "SESSION_NOT_ASSIGNED"},
		WindowBudget: window, Options: []RoutingOption{},
		CapacityRevision: strconv.FormatUint(r.CapacityRevision, 10), Channels: make(map[string]*RoutingChannelCapacity)}
	result.CredentialGroup = normalizeAdmissionPool(p.Group)
	if !poolPolicy.matching {
		// Round-robin request observations are not selectable session leases.
		result.Assignment.ReasonCode = "FEATURE_DISABLED"
		result.VIPUsage = map[string]*VIPChannelUsage{}
		result.WindowBudget = UserWindowBudget{CountingMode: "not_applicable"}
		return result
	}
	activeByCard, activeByUser := map[string]int{}, map[string]int{}
	users := map[string]map[string]bool{"vip2": {}, "vip1": {}, "short": {}}
	for _, channel := range []string{"vip2", "vip1", "short"} {
		capacity := &RoutingChannelCapacity{SampledAt: now.UTC(), Congestion: "not_metered"}
		if channel != "short" {
			capacity.CapacitySessions, capacity.CapacityOccupiedSessions, capacity.RemainingSessions = new(int), new(int), new(int)
			capacity.BaseCapacitySessions, capacity.ReturningReservedSessions = new(int), new(int)
		}
		result.Channels[channel] = capacity
	}
	// Pool display and account concurrency are scoped by the authenticated
	// credential group. A session or request in another card pool must not make
	// this pool appear occupied or alter its user-level limits.
	pool := normalizeAdmissionPool(p.Group)
	poolCards := make(map[string]bool)
	for _, card := range cards {
		if card != nil && authMatchesCredentialGroup(card, p.Group) {
			poolCards[card.ID] = true
		}
	}
	for _, event := range state.Events {
		if event.UserID == p.UserID && event.SessionID == sessionID && normalizeAdmissionPool(event.Pool) == pool {
			result.Assignment = routingAssignment(event, now)
		}
		if !event.Active {
			continue
		}
		activeByCard[event.CardID]++
		if !event.SessionLimitsExempt && event.UserID == p.UserID && normalizeAdmissionPool(event.Pool) == pool {
			activeByUser[event.Channel]++
		}
		if poolCards[event.CardID] && result.Channels[event.Channel] != nil {
			result.Channels[event.Channel].ActiveSessions++
			users[event.Channel][event.UserID] = true
		}
	}
	availableCards := routingCards(cards, p, now)
	newCapacity := map[string]int{}
	for _, card := range availableCards {
		if state.DisabledCards[card.ID] {
			continue
		}
		channel := RoutingChannelForAuth(card)
		metric := result.Channels[channel]
		if metric == nil || channel == "short" {
			continue
		}
		hourLimit, concurrent := channelLimits(channel, poolPolicy.config)
		occupied := activeByCard[card.ID]
		*metric.BaseCapacitySessions += concurrent
		physicalLimit := concurrent
		if channel == "vip2" {
			physicalLimit += vip2ReturningSlots
			*metric.ReturningReservedSessions += vip2ReturningSlots
		}
		*metric.CapacitySessions += physicalLimit
		*metric.CapacityOccupiedSessions += occupied
		*metric.RemainingSessions += max(0, physicalLimit-occupied)
		personalLimit := returningConcurrentLimit(state.Events, AdmissionRequest{UserID: p.UserID, CardID: card.ID, Channel: channel, TrustedIdentity: true}, concurrent, now)
		remaining := max(0, personalLimit-occupied)
		hourUsed := 0
		for _, event := range state.Events {
			if event.CardID == card.ID && event.Counted && event.At.After(now.Add(-time.Hour)) {
				hourUsed++
			}
		}
		newCapacity[channel] += min(remaining, max(0, hourLimit-hourUsed))
	}
	for _, channel := range []string{"vip2", "vip1", "short"} {
		metric := result.Channels[channel]
		metric.ActiveUsers = len(users[channel])
		unmeteredVIP2 := channel == "vip2" && mode == "enabled"
		if unmeteredVIP2 {
			// Configured legacy card caps do not describe smart scheduling.
			// Keep actual occupancy, but do not advertise a false full pool.
			metric.CapacitySessions, metric.RemainingSessions = nil, nil
			metric.BaseCapacitySessions, metric.ReturningReservedSessions = nil, nil
			metric.Congestion = "not_metered"
		} else if channel != "short" {
			metric.Congestion = "unavailable"
			if *metric.CapacitySessions > 0 {
				ratio := float64(*metric.CapacityOccupiedSessions) / float64(*metric.CapacitySessions)
				metric.Utilization = &ratio
				switch {
				case ratio < .5:
					metric.Congestion = "relaxed"
				case ratio < .85:
					metric.Congestion = "busy"
				case ratio < 1:
					metric.Congestion = "crowded"
				default:
					metric.Congestion = "full"
				}
			}
		}
		option := RoutingOption{Channel: channel, Eligible: userLevelAllowsChannel(level, channel), ReasonCodes: []string{}, UserActiveSessions: activeByUser[channel]}
		if channel != "short" {
			limit := userChannelConcurrentLimit(level, channel, r.Policy)
			remaining := max(0, limit-option.UserActiveSessions)
			count := min(remaining, newCapacity[channel])
			if unmeteredVIP2 {
				count = remaining
			}
			if !option.Eligible || mode != "enabled" {
				count = 0
			}
			option.UserConcurrentLimit, option.UserRemainingSessions, option.NewSessionAdmissibleCount = &limit, &remaining, &count
		}
		if !option.Eligible {
			option.ReasonCodes = append(option.ReasonCodes, "LEVEL_NOT_ELIGIBLE")
		} else if mode == "disabled" || mode == "degraded" && channel != "short" {
			option.ReasonCodes = append(option.ReasonCodes, reason)
		} else if result.Assignment.State != "assigned" {
			lastReason := "NO_ROUTING_CAPACITY"
			for _, card := range availableCards {
				if RoutingChannelForAuth(card) != channel {
					continue
				}
				// Read-only status previews use the already-expired pool view. They
				// must not copy or mutate the full lease slice for every card.
				probeEvents := state.Events
				preview := !recordCapacity
				if !preview {
					probeEvents = copyAdmissionEvents(state.Events)
				}
				probe := &MemoryAdmissionStore{events: probeEvents, routing: r, disabledCards: state.DisabledCards}
				admission := probe.admitLocal(AdmissionRequest{Now: now, CardID: card.ID, SessionLimitsExempt: SchedulingLocked(card), SmartScheduling: mode == "enabled", UserID: p.UserID, SessionID: sessionID,
					Pool: normalizeAdmissionPool(p.Group), UserLevel: level, Channel: channel, TrustedIdentity: true, LevelSnapshotFresh: p.SnapshotFresh,
					ReserveOnly: preview, previewOnly: preview}, poolPolicy.config)
				if admission.Allowed {
					option.Selectable = true
					kind := admission.Kind
					option.AdmissionKindPreview = &kind
					break
				}
				lastReason = admission.Reason
			}
			if !option.Selectable {
				option.ReasonCodes = append(option.ReasonCodes, lastReason)
			}
		}
		if option.Selectable && result.RecommendedChannel == nil {
			recommended := channel
			result.RecommendedChannel = &recommended
		}
		if !option.Selectable && unmeteredVIP2 && option.NewSessionAdmissibleCount != nil {
			*option.NewSessionAdmissibleCount = 0
		}
		result.Options = append(result.Options, option)
	}
	return result
}

// Card configuration can change pool capacity without changing any lease.
// Record its stable input identity so event-only consumers also refresh.
func recordRoutingCapacityInputs(state *admissionState, cards []*Auth, now time.Time) {
	type cardInput struct {
		ID, Channel, Group string
		Available          bool
	}
	inputs := make([]cardInput, 0, len(cards))
	for _, card := range cards {
		if card == nil {
			continue
		}
		inputs = append(inputs, cardInput{card.ID, RoutingChannelForAuth(card), normalizeCredentialGroup(card.Attributes[AttributeCredentialGroup]), !card.Disabled && card.Status != StatusDisabled && !state.DisabledCards[card.ID] && SchedulerWorkStatus(card, now) == "schedulable"})
	}
	sort.Slice(inputs, func(i, j int) bool { return inputs[i].ID < inputs[j].ID })
	raw, _ := json.Marshal(struct {
		Policy AdmissionConfig
		Cards  []cardInput
	}{state.Policy.normalized(), inputs})
	digest := sha256.Sum256(raw)
	identity := hex.EncodeToString(digest[:])
	if state.Routing.CapacityInputDigest == identity {
		return
	}
	state.Routing.CapacityInputDigest = identity
	state.Routing.CapacityRevision++
	state.Routing.appendEvent("", RoutingEvent{Type: "capacity_changed", OccurredAt: now.UTC(), CapacityRevision: strconv.FormatUint(state.Routing.CapacityRevision, 10)})
}

func (m *Manager) routingAuthority() (*MemoryAdmissionStore, AdmissionConfig, error) {
	if m == nil || m.scheduler == nil {
		return nil, AdmissionConfig{}, errors.New("ADMISSION_STORE_UNAVAILABLE")
	}
	m.scheduler.mu.Lock()
	defer m.scheduler.mu.Unlock()
	if m.scheduler.admissionErr != nil || m.scheduler.admission == nil {
		return nil, AdmissionConfig{}, errors.New("ADMISSION_STORE_UNAVAILABLE")
	}
	return m.scheduler.admission, m.scheduler.admissionCfg, nil
}
