package auth

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
)

const routingSchemaVersion = 2

// UserRoutingPolicy controls account quotas independently of per-card limits.
type UserRoutingPolicy struct {
	Enabled       bool `json:"enable_user_level_rate_limit"`
	WindowSeconds int  `json:"user_session_window_seconds"`
	WindowLimit   int  `json:"user_max_vip_sessions_per_window"`
	Vip2Limit     int  `json:"user_vip2_max_concurrent_sessions"`
	Vip1Limit     int  `json:"user_vip1_max_concurrent_sessions"`
}

func DefaultUserRoutingPolicy() UserRoutingPolicy {
	return UserRoutingPolicy{WindowSeconds: 7200, WindowLimit: 4, Vip2Limit: 3, Vip1Limit: 2}
}

// normalizeUserRoutingPolicy repairs zero-valued fields from pre-policy
// snapshots. A zero limit is not a valid configured value (Validate rejects
// it), but older persisted JSON may omit newly introduced fields. Treating
// those omitted fields as zero silently disables the VIP ladder, which makes
// otherwise eligible C users look as if VIP1 never admits anyone. Explicit
// non-zero administrator values are preserved.
func normalizeUserRoutingPolicy(policy UserRoutingPolicy) UserRoutingPolicy {
	defaults := DefaultUserRoutingPolicy()
	if policy.WindowSeconds == 0 {
		policy.WindowSeconds = defaults.WindowSeconds
	}
	if policy.WindowLimit == 0 {
		policy.WindowLimit = defaults.WindowLimit
	}
	if policy.Vip2Limit == 0 {
		policy.Vip2Limit = defaults.Vip2Limit
	}
	if policy.Vip1Limit == 0 {
		policy.Vip1Limit = defaults.Vip1Limit
	}
	return policy
}

// Personal quotas are evaluated within the selected card pool. Configuration
// can tighten a grade's entitlement, but cannot enlarge it by adding cards or
// return slots in that pool.
// A negative limit denotes the unlimited ordinary channel.
func userChannelConcurrentLimit(level, channel string, policy UserRoutingPolicy) int {
	level = strings.ToUpper(strings.TrimSpace(level))
	switch channel {
	case "short":
		return -1
	case "vip2":
		switch level {
		case "C":
			return min(1, policy.Vip2Limit)
		case "D":
			return min(3, policy.Vip2Limit)
		default:
			return 0
		}
	case "vip1":
		if level == "D" {
			return 0
		}
		return min(2, policy.Vip1Limit)
	}
	return 0
}

// Reconcile pre-fix over-allocation without interrupting an upstream request.
// Occupied leases take priority; excess idle leases stop holding VIP capacity.
// Excess in-flight leases stay accounted for until they drain, and cannot
// accept another request or be silently released by a fallback selector.
func reconcileUserChannelQuotas(events []admissionEvent, userID, sessionID, level string, now time.Time) bool {
	return reconcileUserChannelQuotasForPool(events, userID, sessionID, level, "", now)
}

func reconcileUserChannelQuotasForPool(events []admissionEvent, userID, sessionID, level, pool string, now time.Time) bool {
	pool = normalizeAdmissionPool(pool)
	draining := false
	for _, channel := range []string{"vip2", "vip1"} {
		// Repair only the hard grade entitlement. Lowering an administrator's
		// soft cap continues to block new leases without evicting valid ones.
		limit := userChannelConcurrentLimit(level, channel, DefaultUserRoutingPolicy())
		if limit <= 0 {
			continue
		} // Eligibility transitions have their own contract.
		indices := make([]int, 0)
		for i, event := range events {
			if !event.SessionLimitsExempt && event.Active && normalizeAdmissionPool(event.Pool) == pool && event.UserID == userID && event.Channel == channel {
				indices = append(indices, i)
			}
		}
		sort.SliceStable(indices, func(i, j int) bool {
			a, b := events[indices[i]], events[indices[j]]
			if (len(a.Requests) > 0) != (len(b.Requests) > 0) {
				return len(a.Requests) > 0
			}
			if !a.At.Equal(b.At) {
				return a.At.Before(b.At)
			}
			return a.SessionID < b.SessionID
		})
		for position, index := range indices {
			if position < limit {
				continue
			}
			event := &events[index]
			if len(event.Requests) > 0 {
				draining = draining || event.SessionID == sessionID
				continue
			}
			event.Active, event.ReleaseReason, event.ReleasedAt = false, "user_concurrency_limit", now.UTC()
		}
	}
	return draining
}

func (p UserRoutingPolicy) Validate() error {
	if p.WindowSeconds < 60 || p.WindowSeconds > 86400 {
		return errors.New("user_session_window_seconds must be between 60 and 86400")
	}
	for _, n := range []int{p.WindowLimit, p.Vip2Limit, p.Vip1Limit} {
		if n < 1 || n > 100 {
			return errors.New("user session limits must be between 1 and 100")
		}
	}
	return nil
}

type userRoutingState struct {
	Managed              bool                           `json:"managed"`
	Policy               UserRoutingPolicy              `json:"policy"`
	PolicyVersion        string                         `json:"policy_version"`
	HistoryCompleteSince time.Time                      `json:"history_complete_since"`
	Sessions             map[string]routingRegistration `json:"sessions"`
	SessionRevisions     map[string]uint64              `json:"session_revisions"`
	UserRevisions        map[string]uint64              `json:"user_revisions"`
	Nonces               map[string]routingNonce        `json:"nonces"`
	CursorKey            string                         `json:"cursor_key"`
	Events               []routingStoredEvent           `json:"events"`
	EventSequence        uint64                         `json:"event_sequence"`
	ExpiredThrough       uint64                         `json:"expired_through"`
	CapacityRevision     uint64                         `json:"capacity_revision"`
	CapacityInputDigest  string                         `json:"capacity_input_digest"`
	CatalogVersion       string                         `json:"catalog_version"`
	Catalog              *RoutingCatalog                `json:"catalog"`
	Decisions            map[string]routingDecision     `json:"decisions"`
	AdminAudit           []routingAdminAudit            `json:"admin_audit"`
}

type UserRoutingPolicyStatus struct {
	Managed              bool              `json:"managed"`
	ConfiguredPolicy     UserRoutingPolicy `json:"configured_policy"`
	EffectivePolicy      UserRoutingPolicy `json:"effective_policy"`
	ConfiguredVersion    string            `json:"configured_version"`
	EffectiveVersion     string            `json:"effective_version"`
	ApplyStatus          string            `json:"apply_status"`
	HistoryCompleteSince time.Time         `json:"history_complete_since"`
	Defaults             UserRoutingPolicy `json:"defaults"`
	LastError            *string           `json:"last_error"`
}

func newUserRoutingState(now time.Time) *userRoutingState {
	return &userRoutingState{Policy: DefaultUserRoutingPolicy(), PolicyVersion: "policy_" + uuid.NewString(), HistoryCompleteSince: now.UTC()}
}

func (r *userRoutingState) status() UserRoutingPolicyStatus {
	return UserRoutingPolicyStatus{Managed: r.Managed, ConfiguredPolicy: r.Policy, EffectivePolicy: r.Policy,
		ConfiguredVersion: r.PolicyVersion, EffectiveVersion: r.PolicyVersion, ApplyStatus: "applied", HistoryCompleteSince: r.HistoryCompleteSince, Defaults: DefaultUserRoutingPolicy()}
}

// Read the latest committed policy without joining the full-state writer queue.
// Admissions still apply the authoritative policy in their CAS transaction.
func (s *MemoryAdmissionStore) UserRoutingPolicy() (UserRoutingPolicyStatus, error) {
	if s.backend != nil {
		snapshot, err := s.backend.readSnapshot(context.Background())
		if err != nil {
			return UserRoutingPolicyStatus{}, err
		}
		routing := snapshot.data.Routing
		return (&userRoutingState{Managed: routing.Managed, Policy: routing.Policy,
			PolicyVersion: routing.PolicyVersion, HistoryCompleteSince: routing.HistoryCompleteSince}).status(), nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.routing == nil {
		s.routing = newUserRoutingState(time.Now())
	}
	return s.routing.status(), nil
}

func (s *MemoryAdmissionStore) SetUserRoutingPolicy(policy UserRoutingPolicy, expectedVersion string, actor ...string) (UserRoutingPolicyStatus, error) {
	if err := policy.Validate(); err != nil {
		return UserRoutingPolicyStatus{}, err
	}
	var result UserRoutingPolicyStatus
	apply := func(r *userRoutingState) error {
		if expectedVersion == "" || expectedVersion != r.PolicyVersion {
			return errors.New("POLICY_VERSION_CONFLICT")
		}
		if !r.Managed || r.Policy != policy {
			previous, version := r.Policy, r.PolicyVersion
			r.Managed = true
			r.Policy = policy
			r.PolicyVersion = "policy_" + uuid.NewString()
			r.auditConfiguration("policy", version, r.PolicyVersion, previous, policy, actor)
		}
		result = r.status()
		return nil
	}
	err := s.routingTransaction(time.Now(), AdmissionConfig{}, func(state *admissionState) error {
		previous := state.Matching
		if state.Routing.Managed {
			previous = state.Routing.Policy.Enabled
		}
		if err := apply(state.Routing); err != nil {
			return err
		}
		if previous != policy.Enabled {
			state.resetAssignments(time.Now())
		}
		state.Matching = policy.Enabled
		return nil
	})
	return result, err
}

type UserWindowBudget struct {
	CountingMode       string     `json:"counting_mode"`
	WindowSeconds      int        `json:"window_seconds"`
	Limit              int        `json:"limit"`
	Used               int        `json:"used"`
	Remaining          int        `json:"remaining"`
	NextSlotAt         *time.Time `json:"next_slot_at"`
	ThisSessionCounted bool       `json:"this_session_counted"`
}

// Rejoins are raw admission events even when they do not add a distinct session.
// A live binding or ordinary message does not move its admission timestamp.
func userWindowBudget(events []admissionEvent, userID, sessionID string, now time.Time, policy UserRoutingPolicy) UserWindowBudget {
	return userWindowBudgetForPool(events, userID, sessionID, "", now, policy)
}

func userWindowBudgetForPool(events []admissionEvent, userID, sessionID, pool string, now time.Time, policy UserRoutingPolicy) UserWindowBudget {
	pool = normalizeAdmissionPool(pool)
	latest := make(map[string]time.Time)
	cut := now.Add(-time.Duration(policy.WindowSeconds) * time.Second)
	for _, event := range events {
		if event.SessionLimitsExempt || normalizeAdmissionPool(event.Pool) != pool || event.UserID != userID || (event.Channel != "vip1" && event.Channel != "vip2") ||
			event.ReleaseReason == "admission_rejected" || !event.At.After(cut) || event.At.After(now) {
			continue
		}
		if event.At.After(latest[event.SessionID]) {
			latest[event.SessionID] = event.At
		}
	}
	_, counted := latest[sessionID]
	budget := UserWindowBudget{CountingMode: "distinct_vip_session", WindowSeconds: policy.WindowSeconds,
		Limit: policy.WindowLimit, Used: len(latest), Remaining: max(0, policy.WindowLimit-len(latest)), ThisSessionCounted: counted}
	exits := make([]time.Time, 0, len(latest))
	for _, at := range latest {
		exits = append(exits, at.Add(time.Duration(policy.WindowSeconds)*time.Second))
	}
	sort.Slice(exits, func(i, j int) bool { return exits[i].Before(exits[j]) })
	index := max(0, budget.Used-budget.Limit)
	if index < len(exits) {
		budget.NextSlotAt = &exits[index]
	}
	return budget
}

func (s *MemoryAdmissionStore) userAdmissionReasonLocked(req AdmissionRequest, now time.Time) (string, bool) {
	if s.routing == nil || !s.routing.Managed || !s.routing.Policy.Enabled || req.Channel == "short" {
		return "", false
	}
	if !req.TrustedIdentity || strings.TrimSpace(req.UserID) == "" || strings.TrimSpace(req.SessionID) == "" {
		return "ROUTING_IDENTITY_REQUIRED", false
	}
	if !req.LevelSnapshotFresh {
		return "USER_LEVEL_SNAPSHOT_EXPIRED", false
	}
	if req.SessionLimitsExempt {
		if !userLevelAllowsChannel(strings.ToUpper(strings.TrimSpace(req.UserLevel)), req.Channel) {
			return "LEVEL_NOT_ELIGIBLE", false
		}
		return "", false
	}
	policy := s.routing.Policy
	level := strings.ToUpper(strings.TrimSpace(req.UserLevel))
	if !userLevelAllowsChannel(level, req.Channel) {
		return "LEVEL_NOT_ELIGIBLE", false
	}
	active := 0
	for _, event := range s.events {
		if !event.SessionLimitsExempt && event.Active && normalizeAdmissionPool(event.Pool) == normalizeAdmissionPool(req.Pool) && event.UserID == req.UserID && event.Channel == req.Channel {
			active++
		}
	}
	limit := userChannelConcurrentLimit(level, req.Channel, policy)
	if active >= limit {
		return strings.ToUpper(req.Channel) + "_USER_CONCURRENCY_LIMIT", false
	}
	budget := userWindowBudgetForPool(s.events, req.UserID, req.SessionID, req.Pool, now, policy)
	// User creation rate and cooldown are enforced by New API before dispatch.
	// Retain this legacy window only for reporting, not as a second admission gate.
	return "", !budget.ThisSessionCounted
}
