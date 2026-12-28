package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"time"
)

type routingRegistration struct {
	SourceID string `json:"source_id"`
}

type routingNonce struct {
	Digest    string    `json:"digest"`
	ExpiresAt time.Time `json:"expires_at"`
}

type routingAdminAudit struct {
	Actor           string          `json:"actor"`
	Kind            string          `json:"kind"`
	At              time.Time       `json:"at"`
	PreviousVersion string          `json:"previous_version"`
	Version         string          `json:"version"`
	Before          json.RawMessage `json:"before"`
	After           json.RawMessage `json:"after"`
}

func (r *userRoutingState) auditConfiguration(kind, previous, version string, before, after any, actor []string) {
	operator := "system"
	if len(actor) > 0 && actor[0] != "" {
		operator = actor[0]
	}
	oldJSON, _ := json.Marshal(before)
	newJSON, _ := json.Marshal(after)
	r.AdminAudit = append(r.AdminAudit, routingAdminAudit{Actor: operator, Kind: kind, At: time.Now().UTC(), PreviousVersion: previous, Version: version, Before: oldJSON, After: newJSON})
}

type RoutingEvent struct {
	EventID          string    `json:"event_id"`
	Type             string    `json:"type"`
	OccurredAt       time.Time `json:"occurred_at"`
	SessionID        string    `json:"session_id,omitempty"`
	SessionRevision  string    `json:"session_revision,omitempty"`
	SnapshotRevision string    `json:"snapshot_revision,omitempty"`
	PolicyVersion    string    `json:"policy_version,omitempty"`
	CatalogVersion   string    `json:"catalog_version,omitempty"`
	CapacityRevision string    `json:"capacity_revision,omitempty"`
	DecisionID       string    `json:"decision_id,omitempty"`
	AssignmentState  string    `json:"assignment_state,omitempty"`
	ActualChannel    *string   `json:"actual_channel"`
	LeaseVersion     *string   `json:"lease_version"`
	ReasonCode       string    `json:"reason_code,omitempty"`
}

type routingStoredEvent struct {
	Sequence uint64       `json:"sequence"`
	UserID   string       `json:"user_id"`
	Event    RoutingEvent `json:"event"`
}

type RoutingEvents struct {
	Events         []RoutingEvent `json:"events"`
	NextCursor     string         `json:"next_cursor"`
	HasMore        bool           `json:"has_more"`
	ResyncRequired bool           `json:"resync_required"`
	ServerTime     time.Time      `json:"server_time"`
}

func routingSessionKey(userID, sessionID string) string { return userID + "\x00" + sessionID }

// Preserve the pre-v2 Codex lease/history when the real thread is first seen.
// This runs in the authority transaction and never creates an admission event
// or charges a window slot. Old in-flight references remain version-fenced.
func adoptRoutingThreadIdentity(state *admissionState, userID, threadID string) {
	r := state.Routing
	if !r.Managed {
		return
	}
	legacyID := "codex:" + threadID
	for i := range state.Events {
		if state.Events[i].UserID == userID && state.Events[i].SessionID == legacyID {
			state.Events[i].SessionID = threadID
		}
	}
	oldKey, key := routingSessionKey(userID, legacyID), routingSessionKey(userID, threadID)
	if prior, exists := r.Sessions[oldKey]; exists {
		if _, registered := r.Sessions[key]; !registered {
			r.Sessions[key] = prior
		}
		delete(r.Sessions, oldKey)
	}
	r.SessionRevisions[key] = max(r.SessionRevisions[key], r.SessionRevisions[oldKey])
	delete(r.SessionRevisions, oldKey)
}

func (r *userRoutingState) initialize() error {
	if r.Sessions == nil {
		r.Sessions = make(map[string]routingRegistration)
	}
	if r.SessionRevisions == nil {
		r.SessionRevisions = make(map[string]uint64)
	}
	if r.UserRevisions == nil {
		r.UserRevisions = make(map[string]uint64)
	}
	if r.Nonces == nil {
		r.Nonces = make(map[string]routingNonce)
	}
	if r.Decisions == nil {
		r.Decisions = make(map[string]routingDecision)
	}
	if r.CatalogVersion == "" {
		r.CatalogVersion = "catalog_default_v2"
	}
	if r.CursorKey == "" {
		key := make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			return err
		}
		r.CursorKey = base64.RawURLEncoding.EncodeToString(key)
	}
	return nil
}

func copyAdmissionEvents(events []admissionEvent) []admissionEvent {
	copied := append([]admissionEvent(nil), events...)
	for i := range copied {
		if events[i].Requests != nil {
			copied[i].Requests = make(map[string]admissionRequestState, len(events[i].Requests))
			for key, value := range events[i].Requests {
				copied[i].Requests[key] = value
			}
		}
	}
	return copied
}

func (r *userRoutingState) appendEvent(userID string, event RoutingEvent) {
	r.EventSequence++
	event.EventID = "evt_" + strconv.FormatUint(r.EventSequence, 10)
	r.Events = append(r.Events, routingStoredEvent{Sequence: r.EventSequence, UserID: userID, Event: event})
}

// Events and revisions are committed with the lease mutation, including expiry
// performed by a read. A successful heartbeat is not a new VIP admission.
func recordRoutingChanges(state *admissionState, previous []admissionEvent, now time.Time) {
	r := state.Routing
	old := make(map[string]admissionEvent, len(previous))
	for _, event := range previous {
		old[event.Version] = event
	}
	changed := make(map[string]admissionEvent)
	for _, event := range state.Events {
		prior, exists := old[event.Version]
		delete(old, event.Version)
		if !exists || !routingLeaseFactsEqual(prior, event) {
			key := routingSessionKey(event.UserID, event.SessionID)
			changed[key] = event
		}
	}
	for _, event := range old {
		if event.Active {
			event.Active = false
			event.ReleaseReason = "idle_timeout"
			changed[routingSessionKey(event.UserID, event.SessionID)] = event
		}
	}
	// Map iteration order must not change the externally visible event order.
	keys := make([]string, 0, len(changed))
	for key := range changed {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		event := changed[key]
		r.SessionRevisions[key]++
		r.UserRevisions[event.UserID]++
		out := RoutingEvent{Type: "session_assignment_changed", OccurredAt: now.UTC(), SessionID: event.SessionID,
			SessionRevision: strconv.FormatUint(r.SessionRevisions[key], 10), SnapshotRevision: strconv.FormatUint(r.UserRevisions[event.UserID], 10),
			PolicyVersion: r.PolicyVersion, AssignmentState: "unassigned", ReasonCode: event.ReleaseReason}
		if event.Active {
			out.AssignmentState = "assigned"
			channel, version := event.Channel, event.Version
			out.ActualChannel, out.LeaseVersion = &channel, &version
			out.ReasonCode = event.DecisionReason
		}
		r.appendEvent(event.UserID, out)
	}
	if len(changed) > 0 {
		r.CapacityRevision++
		r.appendEvent("", RoutingEvent{Type: "capacity_changed", OccurredAt: now.UTC(), CapacityRevision: strconv.FormatUint(r.CapacityRevision, 10)})
	}
	cut := now.Add(-24 * time.Hour)
	retained := r.Events[:0]
	for _, event := range r.Events {
		if event.Event.OccurredAt.Before(cut) {
			r.ExpiredThrough = max(r.ExpiredThrough, event.Sequence)
		} else {
			retained = append(retained, event)
		}
	}
	r.Events = retained
	for key, nonce := range r.Nonces {
		if !nonce.ExpiresAt.After(now) {
			delete(r.Nonces, key)
		}
	}
	for key, decision := range r.Decisions {
		if !decision.RetainUntil.After(now) {
			delete(r.Decisions, key)
		}
	}
}

func routingLeaseFactsEqual(a, b admissionEvent) bool {
	if a.UserID != b.UserID || a.SessionID != b.SessionID || a.CardID != b.CardID || a.Channel != b.Channel || a.Active != b.Active || a.Version != b.Version ||
		!a.At.Equal(b.At) || !a.LastRequestAt.Equal(b.LastRequestAt) || !a.ReleasedAt.Equal(b.ReleasedAt) ||
		a.ReleaseReason != b.ReleaseReason || a.RequestCount != b.RequestCount || len(a.Requests) != len(b.Requests) {
		return false
	}
	for id, request := range a.Requests {
		other, ok := b.Requests[id]
		if !ok || request.Streaming != other.Streaming || !request.StartedAt.Equal(other.StartedAt) {
			return false
		}
	}
	return true
}

func (state *admissionState) beginRoutingChanges() {
	state.routingBaseline = copyAdmissionEvents(state.Events)
	state.routingPolicyBaseline = state.Routing.PolicyVersion
}

func (state *admissionState) flushRoutingChanges(now time.Time) {
	recordRoutingChanges(state, state.routingBaseline, now)
	if state.routingPolicyBaseline != state.Routing.PolicyVersion {
		state.Routing.appendEvent("", RoutingEvent{Type: "policy_changed", OccurredAt: now.UTC(), PolicyVersion: state.Routing.PolicyVersion})
	}
	state.beginRoutingChanges()
}

func (r *userRoutingState) cursor(userID string, sequence uint64) string {
	data := make([]byte, 8, 40)
	binary.BigEndian.PutUint64(data, sequence)
	mac := hmac.New(sha256.New, []byte(r.CursorKey))
	mac.Write([]byte(userID))
	mac.Write([]byte{0})
	mac.Write(data)
	return base64.RawURLEncoding.EncodeToString(append(data, mac.Sum(nil)...))
}

func (r *userRoutingState) readCursor(userID, cursor string) (uint64, error) {
	data, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil || len(data) != 40 {
		return 0, errors.New("INVALID_CURSOR")
	}
	sequence := binary.BigEndian.Uint64(data[:8])
	if sequence > r.EventSequence || !hmac.Equal([]byte(cursor), []byte(r.cursor(userID, sequence))) {
		return 0, errors.New("INVALID_CURSOR")
	}
	return sequence, nil
}

// routingTransaction is also the in-memory SDK authority. Rollback must not leak
// partially changed maps or lease slices when a request validation fails.
func (s *MemoryAdmissionStore) routingTransaction(now time.Time, cfg AdmissionConfig, change func(*admissionState) error) error {
	if s.backend != nil {
		_, err := s.backend.transact(change)
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.routing == nil {
		s.routing = newUserRoutingState(now)
	}
	raw, err := json.Marshal(s.routing)
	if err != nil {
		return err
	}
	var routing userRoutingState
	if err = json.Unmarshal(raw, &routing); err != nil {
		return err
	}
	if err = routing.initialize(); err != nil {
		return err
	}
	disabledCards := make(map[string]bool, len(s.disabledCards))
	for key, value := range s.disabledCards {
		disabledCards[key] = value
	}
	policies := make(map[string]AdmissionConfig, len(s.policies))
	for pool, policy := range s.policies {
		policies[pool] = policy.normalized()
	}
	effectivePolicy := cfg.normalized()
	if cfg == (AdmissionConfig{}) && s.policy != (AdmissionConfig{}) {
		effectivePolicy = s.policy.normalized()
	}
	state := admissionState{SchemaVersion: routingSchemaVersion, Events: copyAdmissionEvents(s.events),
		Routing: &routing, Policy: effectivePolicy, Policies: policies, DisabledCards: disabledCards,
		Matching: s.matching, AssignmentEpoch: s.assignmentEpoch}
	state.beginRoutingChanges()
	state.knowsCardSession = func(req AdmissionRequest) (bool, error) {
		_, known := s.knownCardSessions[cardSessionIdentity(req.CardID, req.Pool, req.UserID, req.SessionID)]
		if !known {
			for _, event := range s.events {
				if cardSessionIdentity(event.CardID, event.Pool, event.UserID, event.SessionID) == cardSessionIdentity(req.CardID, req.Pool, req.UserID, req.SessionID) {
					return true, nil
				}
			}
		}
		return known, nil
	}
	if err = change(&state); err != nil {
		return err
	}
	state.flushRoutingChanges(now)
	if s.knownCardSessions == nil {
		s.knownCardSessions = make(map[string]struct{})
	}
	for _, events := range [][]admissionEvent{s.events, state.Events} {
		for _, event := range events {
			s.knownCardSessions[cardSessionIdentity(event.CardID, event.Pool, event.UserID, event.SessionID)] = struct{}{}
		}
	}
	s.events, s.routing, s.policies, s.policy = state.Events, state.Routing, state.Policies, state.Policy
	s.disabledCards = state.DisabledCards
	s.matching, s.assignmentEpoch = state.Matching, state.AssignmentEpoch
	return nil
}
