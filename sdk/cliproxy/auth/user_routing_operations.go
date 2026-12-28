package auth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

type RoutingError struct {
	Code              string `json:"code"`
	Message           string `json:"message"`
	Retryable         bool   `json:"retryable"`
	RetryAfterSeconds *int   `json:"retry_after_seconds"`
	Status            int    `json:"-"`
}

func (e *RoutingError) Error() string { return e.Code }

func routingError(status int, code string) *RoutingError {
	return &RoutingError{Code: code, Message: code, Retryable: status == http.StatusServiceUnavailable, Status: status}
}

func validRoutingID(value string) bool {
	return len(value) > 0 && len(value) <= 128 && utf8.ValidString(value) && !strings.ContainsAny(value, "\x00\r\n/\\?#") && strings.TrimSpace(value) == value
}

func validateRoutingPrincipal(p RoutingPrincipal) error {
	if !validRoutingID(p.UserID) {
		return routingError(401, "AUTH_REQUIRED")
	}
	if !validRoutingID(p.SourceID) {
		return routingError(403, "SOURCE_NOT_MANAGED")
	}
	return nil
}

func sweepRoutingState(state *admissionState, now time.Time) {
	local := &MemoryAdmissionStore{events: state.Events, routing: state.Routing, disabledCards: state.DisabledCards}
	local.expireAndPruneLocked(now)
	state.Events = local.events
	state.flushRoutingChanges(now)
}

type RoutingRegistrationRequest struct {
	SessionID    string `json:"session_id"`
	SourceID     string `json:"source_id"`
	RuntimeClaim struct {
		Schema     string    `json:"schema"`
		ThreadID   string    `json:"thread_id"`
		SourceID   string    `json:"source_id"`
		ObservedAt time.Time `json:"observed_at"`
		Nonce      string    `json:"nonce"`
	} `json:"runtime_claim"`
}

type RoutingRegistrationResult struct {
	SessionID       string `json:"session_id"`
	Registered      bool   `json:"registered"`
	SessionRevision string `json:"session_revision"`
}

func (m *Manager) RegisterRoutingSession(p RoutingPrincipal, request RoutingRegistrationRequest, now time.Time) (RoutingRegistrationResult, bool, error) {
	var result RoutingRegistrationResult
	if err := validateRoutingPrincipal(p); err != nil {
		return result, false, err
	}
	claim := request.RuntimeClaim
	if !validRoutingID(request.SessionID) || request.SourceID != p.SourceID || claim.Schema != "desktop-thread/v1" ||
		claim.ThreadID != request.SessionID || claim.SourceID != request.SourceID || !validRoutingID(claim.Nonce) ||
		claim.ObservedAt.Before(now.Add(-5*time.Minute)) || claim.ObservedAt.After(now.Add(5*time.Minute)) {
		return result, false, routingError(403, "SESSION_REGISTRATION_REQUIRED")
	}
	store, cfg, err := m.routingAuthority()
	if err != nil {
		return result, false, err
	}
	created := false
	err = store.routingTransaction(now, cfg, func(state *admissionState) error {
		created = false
		adoptRoutingThreadIdentity(state, p.UserID, request.SessionID)
		r := state.Routing
		key := routingSessionKey(p.UserID, request.SessionID)
		if registered, exists := r.Sessions[key]; exists && registered.SourceID != request.SourceID {
			return routingError(409, "SESSION_SOURCE_CONFLICT")
		}
		raw, marshalErr := json.Marshal(request)
		if marshalErr != nil {
			return marshalErr
		}
		digest := sha256.Sum256(raw)
		digestText := hex.EncodeToString(digest[:])
		nonceKey := routingSessionKey(p.UserID, claim.Nonce)
		if previous, exists := r.Nonces[nonceKey]; exists && previous.ExpiresAt.After(now) && previous.Digest != digestText {
			return routingError(409, "SESSION_CLAIM_CONFLICT")
		}
		r.Nonces[nonceKey] = routingNonce{Digest: digestText, ExpiresAt: claim.ObservedAt.Add(5 * time.Minute)}
		if _, exists := r.Sessions[key]; !exists {
			r.Sessions[key] = routingRegistration{SourceID: request.SourceID}
			created = true
		}
		result = RoutingRegistrationResult{SessionID: request.SessionID, Registered: true, SessionRevision: strconv.FormatUint(r.SessionRevisions[key], 10)}
		return nil
	})
	return result, created, err
}

func requireRoutingSession(state *admissionState, p RoutingPrincipal, sessionID string) error {
	if !validRoutingID(sessionID) {
		return routingError(404, "SESSION_NOT_FOUND")
	}
	registered, exists := state.Routing.Sessions[routingSessionKey(p.UserID, sessionID)]
	if !exists {
		return routingError(404, "SESSION_NOT_FOUND")
	}
	if registered.SourceID != p.SourceID {
		return routingError(409, "SESSION_SOURCE_CONFLICT")
	}
	return nil
}

func (m *Manager) RoutingSessionOptions(p RoutingPrincipal, sessionID string, now time.Time) (RoutingSessionSnapshot, error) {
	return m.RoutingSessionOptionsContext(context.Background(), p, sessionID, now)
}

// RoutingSessionOptionsContext reads a request-local immutable snapshot. The
// old method remains as an SDK compatibility wrapper for non-HTTP callers.
func (m *Manager) RoutingSessionOptionsContext(ctx context.Context, p RoutingPrincipal, sessionID string, now time.Time) (RoutingSessionSnapshot, error) {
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
	result = buildRoutingSnapshotReadOnly(state, cards, p, sessionID, now)
	return result, nil
}

type RoutingAdmissionRequest struct {
	RequestedChannel        string `json:"requested_channel"`
	AllowFallback           *bool  `json:"allow_fallback"`
	ExpectedPolicyVersion   string `json:"expected_policy_version"`
	ExpectedSessionRevision string `json:"expected_session_revision"`
}

type RoutingReceipt struct {
	DecisionID       string  `json:"decision_id"`
	SessionID        string  `json:"session_id"`
	Outcome          string  `json:"outcome"`
	RequestedChannel string  `json:"requested_channel"`
	ActualChannel    *string `json:"actual_channel"`
	Fallback         bool    `json:"fallback"`
	ReasonCode       string  `json:"reason_code"`
	AdmissionKind    string  `json:"admission_kind"`
	// LeaseCommitted is false for an advisory channel decision. Control-plane
	// probes must not occupy a card; the model request commits the lease when it
	// arrives with the same Session_id.
	LeaseCommitted  bool      `json:"lease_committed"`
	WindowCounted   bool      `json:"window_counted"`
	SessionRevision string    `json:"session_revision"`
	LeaseVersion    *string   `json:"lease_version"`
	PolicyVersion   string    `json:"policy_version"`
	CommittedAt     time.Time `json:"committed_at"`
	ExpiresAt       time.Time `json:"expires_at"`
	IsReplay        bool      `json:"is_replay"`
}

type RoutingAdmissionResponse struct {
	Receipt  *RoutingReceipt         `json:"receipt"`
	Snapshot *RoutingSessionSnapshot `json:"snapshot"`
}

type routingDecision struct {
	Digest      string         `json:"digest"`
	Receipt     RoutingReceipt `json:"receipt"`
	RetainUntil time.Time      `json:"retain_until"`
	Status      int            `json:"status"`
	ErrorCode   string         `json:"error_code,omitempty"`
}

func routingIdempotencyExpiry(key string, now time.Time) (time.Time, error) {
	id, err := uuid.Parse(key)
	if err != nil || id.Version() != 7 || id.String() != key {
		return time.Time{}, routingError(400, "INVALID_IDEMPOTENCY_KEY")
	}
	seconds, nanos := id.Time().UnixTime()
	created := time.Unix(seconds, nanos)
	if created.After(now.Add(5 * time.Minute)) {
		return time.Time{}, routingError(400, "INVALID_IDEMPOTENCY_KEY")
	}
	expires := created.Add(24 * time.Hour)
	if !expires.After(now) {
		return expires, routingError(410, "IDEMPOTENCY_KEY_EXPIRED")
	}
	return expires.UTC(), nil
}

func (m *Manager) AdmitRoutingSession(p RoutingPrincipal, sessionID, idempotencyKey string, request RoutingAdmissionRequest, now time.Time) (RoutingAdmissionResponse, error) {
	return m.admitRoutingSession(p, sessionID, idempotencyKey, request, now, false)
}

func (m *Manager) admitRoutingSession(p RoutingPrincipal, sessionID, idempotencyKey string, request RoutingAdmissionRequest, now time.Time, existingMatching bool) (RoutingAdmissionResponse, error) {
	var result RoutingAdmissionResponse
	if err := validateRoutingPrincipal(p); err != nil {
		return result, err
	}
	p, err := m.resolveRoutingPoolPolicy(p)
	if err != nil {
		return result, err
	}
	expires, err := routingIdempotencyExpiry(idempotencyKey, now)
	if err != nil {
		return result, err
	}
	if request.RequestedChannel != "vip2" && request.RequestedChannel != "vip1" && request.RequestedChannel != "short" {
		return result, routingError(400, "INVALID_CHANNEL")
	}
	allowFallback := request.AllowFallback == nil || *request.AllowFallback
	canonical := request
	canonical.AllowFallback = &allowFallback
	raw, err := json.Marshal(struct {
		RoutingAdmissionRequest
		ExistingMatching bool `json:"existing_matching,omitempty"`
	}{canonical, existingMatching})
	if err != nil {
		return result, err
	}
	digest := sha256.Sum256(raw)
	digestText := hex.EncodeToString(digest[:])
	store, cfg, err := m.routingAuthority()
	if err != nil {
		return result, err
	}
	cards := m.List()
	var decisionError error
	err = store.routingTransaction(now, cfg, func(state *admissionState) error {
		result, decisionError = RoutingAdmissionResponse{}, nil
		if err := requireRoutingSession(state, p, sessionID); err != nil {
			return err
		}
		sweepRoutingState(state, now)
		r := state.Routing
		key := routingSessionKey(p.UserID, sessionID)
		decisionKey := key + "\x00" + idempotencyKey
		pool := normalizeAdmissionPool(p.Group)
		if pool != "default" {
			decisionKey += "\x00" + pool
		}
		attachSnapshot := func() {
			state.flushRoutingChanges(now)
			var snapshot RoutingSessionSnapshot
			if existingMatching {
				snapshot = buildSessionChannelSnapshot(state, cards, p, sessionID, now)
			} else {
				snapshot = buildRoutingSnapshot(state, cards, p, sessionID, now)
			}
			result.Snapshot = &snapshot
		}
		poolPolicy := effectiveRoutingPoolPolicy(state, p)
		if !poolPolicy.matching {
			attachSnapshot()
			decisionError = routingError(409, "FEATURE_DISABLED")
			return nil
		}
		if previous, exists := r.Decisions[decisionKey]; exists {
			if previous.Digest != digestText {
				return routingError(409, "IDEMPOTENCY_KEY_CONFLICT")
			}
			receipt := previous.Receipt
			receipt.IsReplay = true
			result.Receipt = &receipt
			attachSnapshot()
			if receipt.Outcome == "assigned" && receipt.ActualChannel != nil && !receipt.LeaseCommitted && result.Snapshot != nil {
				result.Snapshot.Assignment.State = "advisory"
				result.Snapshot.Assignment.ActualChannel = receipt.ActualChannel
				result.Snapshot.Assignment.LeaseVersion = nil
				result.Snapshot.Assignment.ReasonCode = "advisory_selection"
			}
			if previous.ErrorCode != "" {
				decisionError = routingError(previous.Status, previous.ErrorCode)
			}
			return nil
		}
		enabled, policyVersion := r.Managed && r.Policy.Enabled, r.PolicyVersion
		if existingMatching {
			enabled = poolPolicy.matching && !r.Managed
			policyVersion = AdmissionPolicyVersion(poolPolicy.config, poolPolicy.matching)
		}
		if !enabled {
			attachSnapshot()
			decisionError = routingError(409, "FEATURE_DISABLED")
			return nil
		}
		if request.ExpectedPolicyVersion != policyVersion {
			attachSnapshot()
			decisionError = routingError(409, "POLICY_VERSION_CONFLICT")
			return nil
		}
		if request.ExpectedSessionRevision != strconv.FormatUint(r.SessionRevisions[key], 10) {
			attachSnapshot()
			decisionError = routingError(409, "SESSION_VERSION_CONFLICT")
			return nil
		}
		eligible := userLevelAllowsChannel(p.Level, request.RequestedChannel)
		if existingMatching {
			eligible = sessionChannelEligible(p.Level, p.SnapshotFresh, request.RequestedChannel)
		}
		if !eligible {
			attachSnapshot()
			decisionError = routingError(403, "LEVEL_NOT_ELIGIBLE")
			return nil
		}
		probePolicy := poolPolicy.config
		receipt := RoutingReceipt{DecisionID: "dec_" + uuid.NewString(), SessionID: sessionID, Outcome: "unassigned",
			RequestedChannel: request.RequestedChannel, ReasonCode: "NO_ROUTING_CAPACITY", PolicyVersion: policyVersion,
			CommittedAt: now.UTC(), ExpiresAt: expires}
		// Quota reconciliation and grade transitions are evaluated on a copy.
		// They become durable only when the actual model request enters the
		// scheduler; probing must not release or reserve a card lease.
		probeState := &admissionState{Events: copyAdmissionEvents(state.Events), Routing: state.Routing, Policies: state.Policies, Policy: probePolicy}
		if strings.EqualFold(p.Level, "D") {
			if err := releaseHeavyUserVip1ForPool(probeState, p.UserID, sessionID, pool, now); err != nil {
				attachSnapshot()
				decisionError = err
				return nil
			}
		}
		if reconcileUserChannelQuotasForPool(probeState.Events, p.UserID, sessionID, p.Level, pool, now) {
			attachSnapshot()
			decisionError = routingError(409, "USER_CONCURRENCY_DRAINING")
			return nil
		}
		for _, event := range probeState.Events {
			if event.Active && event.UserID == p.UserID && event.SessionID == sessionID && normalizeAdmissionPool(event.Pool) == pool {
				channel, version := event.Channel, event.Version
				receipt.Outcome, receipt.ActualChannel, receipt.LeaseVersion, receipt.ReasonCode = "reused", &channel, &version, "existing_binding"
				receipt.LeaseCommitted = true
				break
			}
		}
		channels := []string{request.RequestedChannel}
		if allowFallback {
			if request.RequestedChannel == "vip2" {
				// VIP2 exhaustion may fall back only to ordinary cards. VIP1 is
				// a distinct tier and is never a downgrade target for VIP2.
				channels = append(channels, "short")
			}
			if request.RequestedChannel == "vip1" {
				channels = append(channels, "short")
			}
		}
		available := routingCards(cards, p, now)
		// Stable least-occupied ordering avoids concentrating a user's VIP2 leases
		// on one card. Actual capacity is still checked atomically in admitLocal.
		userCards, loads := map[string]bool{}, map[string]int{}
		for _, event := range state.Events {
			if event.Active {
				loads[event.CardID]++
				if event.UserID == p.UserID {
					userCards[event.CardID] = true
				}
			}
		}
		sort.Slice(available, func(i, j int) bool {
			a, b := available[i].ID, available[j].ID
			if userCards[a] != userCards[b] {
				return !userCards[a]
			}
			if loads[a] != loads[b] {
				return loads[a] < loads[b]
			}
			return a < b
		})
		fallbackReason := "NO_ROUTING_CAPACITY"
		if receipt.Outcome != "reused" {
			for _, channel := range channels {
				for _, card := range available {
					if RoutingChannelForAuth(card) != channel {
						continue
					}
					local := &MemoryAdmissionStore{events: copyAdmissionEvents(probeState.Events), routing: r, disabledCards: state.DisabledCards}
					decision := local.admitLocal(AdmissionRequest{Now: now, CardID: card.ID, SessionLimitsExempt: SchedulingLocked(card), SmartScheduling: enabled, Pool: pool, UserID: p.UserID, UserEmail: p.Email, SessionID: sessionID, UserLevel: p.Level,
						Channel: channel, TrustedIdentity: true, LevelSnapshotFresh: p.SnapshotFresh, ReserveOnly: true, DecisionReason: "client_channel_probe"}, probePolicy)
					if !decision.Allowed {
						fallbackReason = decision.Reason
						continue
					}
					receipt.Outcome, receipt.ActualChannel, receipt.LeaseVersion = "assigned", &decision.Channel, nil
					receipt.Fallback, receipt.WindowCounted, receipt.AdmissionKind = channel != request.RequestedChannel, false, "advisory_selection"
					receipt.LeaseCommitted = false
					receipt.ReasonCode = "selected_channel"
					if receipt.Fallback {
						receipt.ReasonCode = fallbackReason
					}
					break
				}
				if receipt.Outcome == "assigned" {
					break
				}
			}
		}
		if receipt.Outcome == "unassigned" {
			if !allowFallback {
				receipt.ReasonCode = "REQUESTED_CHANNEL_UNAVAILABLE"
			}
			r.SessionRevisions[key]++
			r.UserRevisions[p.UserID]++
			r.appendEvent(p.UserID, RoutingEvent{Type: "session_assignment_changed", OccurredAt: now.UTC(), SessionID: sessionID,
				SessionRevision: strconv.FormatUint(r.SessionRevisions[key], 10), SnapshotRevision: strconv.FormatUint(r.UserRevisions[p.UserID], 10),
				DecisionID: receipt.DecisionID, AssignmentState: "unassigned", ReasonCode: receipt.ReasonCode, PolicyVersion: r.PolicyVersion})
			decisionError = routingError(409, receipt.ReasonCode)
		}
		attachSnapshot()
		if receipt.Outcome == "assigned" && receipt.ActualChannel != nil && !receipt.LeaseCommitted && result.Snapshot != nil {
			// Expose the current channel recommendation without pretending a
			// durable card lease exists. The subsequent model request is the commit.
			result.Snapshot.Assignment.State = "advisory"
			result.Snapshot.Assignment.ActualChannel = receipt.ActualChannel
			result.Snapshot.Assignment.LeaseVersion = nil
			result.Snapshot.Assignment.ReasonCode = "advisory_selection"
		}
		receipt.SessionRevision = result.Snapshot.SessionRevision
		result.Receipt = &receipt
		retention := now.Add(24 * time.Hour)
		if expires.After(retention) {
			retention = expires
		}
		stored := routingDecision{Digest: digestText, Receipt: receipt, RetainUntil: retention, Status: http.StatusOK}
		if decisionError != nil {
			stored.Status, stored.ErrorCode = 409, receipt.ReasonCode
		}
		r.Decisions[decisionKey] = stored
		return nil
	})
	if err != nil {
		return RoutingAdmissionResponse{}, err
	}
	return result, decisionError
}

type RoutingRestoreItem struct {
	SessionID string                  `json:"session_id"`
	Snapshot  *RoutingSessionSnapshot `json:"snapshot"`
	Error     *RoutingError           `json:"error"`
}

type RoutingRestoreResponse struct {
	Enabled          bool                 `json:"enabled"`
	Mode             string               `json:"mode"`
	PolicyVersion    string               `json:"policy_version"`
	CatalogVersion   string               `json:"catalog_version"`
	ServerTime       time.Time            `json:"server_time"`
	SnapshotRevision string               `json:"snapshot_revision"`
	Cursor           string               `json:"cursor"`
	Items            []RoutingRestoreItem `json:"items"`
}

func (m *Manager) RestoreRoutingSessions(p RoutingPrincipal, sessionIDs []string, now time.Time) (RoutingRestoreResponse, error) {
	var result RoutingRestoreResponse
	if err := validateRoutingPrincipal(p); err != nil {
		return result, err
	}
	if len(sessionIDs) > 100 {
		return result, routingError(400, "RESTORE_LIMIT_EXCEEDED")
	}
	p, err := m.resolveRoutingPoolPolicy(p)
	if err != nil {
		return result, err
	}
	store, cfg, err := m.routingAuthority()
	if err != nil {
		return result, err
	}
	cards := m.List()
	err = store.routingTransaction(now, cfg, func(state *admissionState) error {
		sweepRoutingState(state, now)
		r := state.Routing
		mode, _ := r.routingMode(p, now)
		poolPolicy := effectiveRoutingPoolPolicy(state, p)
		if !poolPolicy.matching {
			mode = "disabled"
		}
		recordRoutingCapacityInputs(state, cards, now)
		result = RoutingRestoreResponse{Enabled: r.Managed && r.Policy.Enabled && poolPolicy.matching, Mode: mode, PolicyVersion: r.PolicyVersion, CatalogVersion: r.CatalogVersion,
			ServerTime: now.UTC(), SnapshotRevision: strconv.FormatUint(r.UserRevisions[p.UserID], 10), Cursor: r.cursor(p.UserID, r.EventSequence), Items: []RoutingRestoreItem{}}
		seen := map[string]bool{}
		for _, id := range sessionIDs {
			if seen[id] {
				continue
			}
			seen[id] = true
			item := RoutingRestoreItem{SessionID: id}
			if err := requireRoutingSession(state, p, id); err != nil {
				item.Error = routingError(404, "SESSION_NOT_FOUND")
			} else {
				snapshot := buildRoutingSnapshot(state, cards, p, id, now)
				item.Snapshot = &snapshot
			}
			result.Items = append(result.Items, item)
		}
		return nil
	})
	return result, err
}

func (m *Manager) RoutingEvents(p RoutingPrincipal, cursor string, limit int, now time.Time) (RoutingEvents, error) {
	var result RoutingEvents
	if err := validateRoutingPrincipal(p); err != nil {
		return result, err
	}
	if limit < 1 || limit > 200 {
		return result, routingError(400, "INVALID_EVENT_LIMIT")
	}
	store, cfg, err := m.routingAuthority()
	if err != nil {
		return result, err
	}
	cards := m.List()
	err = store.routingTransaction(now, cfg, func(state *admissionState) error {
		sweepRoutingState(state, now)
		recordRoutingCapacityInputs(state, cards, now)
		r := state.Routing
		position, err := r.readCursor(p.UserID, cursor)
		if err != nil {
			return routingError(400, "INVALID_CURSOR")
		}
		result = RoutingEvents{Events: []RoutingEvent{}, ServerTime: now.UTC()}
		if position < r.ExpiredThrough {
			result.ResyncRequired = true
			result.NextCursor = r.cursor(p.UserID, r.EventSequence)
			return nil
		}
		next := position
		for _, stored := range r.Events {
			if stored.Sequence <= position {
				continue
			}
			if stored.UserID != "" && stored.UserID != p.UserID {
				next = stored.Sequence
				continue
			}
			if len(result.Events) == limit {
				result.HasMore = true
				break
			}
			result.Events = append(result.Events, stored.Event)
			next = stored.Sequence
		}
		if !result.HasMore {
			next = r.EventSequence
		}
		result.NextCursor = r.cursor(p.UserID, next)
		return nil
	})
	return result, err
}

func RoutingHTTPError(err error) *RoutingError {
	var known *RoutingError
	if errors.As(err, &known) {
		return known
	}
	return routingError(503, "ROUTING_STATUS_UNAVAILABLE")
}

// Both client admission and model scheduling transition old VIP1 leases inside
// the same authority transaction. An in-flight request is never evicted.
func releaseHeavyUserVip1(state *admissionState, userID, sessionID string, now time.Time) error {
	return releaseHeavyUserVip1ForPool(state, userID, sessionID, "", now)
}

func releaseHeavyUserVip1ForPool(state *admissionState, userID, sessionID, pool string, now time.Time) error {
	pool = normalizeAdmissionPool(pool)
	for i := range state.Events {
		event := &state.Events[i]
		if !event.Active || normalizeAdmissionPool(event.Pool) != pool || event.UserID != userID || event.SessionID != sessionID || event.Channel != "vip1" {
			continue
		}
		if len(event.Requests) > 0 {
			return routingError(409, "SESSION_LEVEL_TRANSITION_PENDING")
		}
		event.Active, event.ReleaseReason, event.ReleasedAt = false, "level_not_eligible", now.UTC()
	}
	return nil
}
