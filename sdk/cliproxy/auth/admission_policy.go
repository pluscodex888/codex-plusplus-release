package auth

import (
	"errors"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

type AdmissionConfig struct {
	Vip2NewSessionsPerHour int
	Vip1NewSessionsPerHour int
	Vip2MaxConcurrent      int
	Vip1MaxConcurrent      int
}

func (c AdmissionConfig) normalized() AdmissionConfig {
	if c.Vip2NewSessionsPerHour == 0 {
		c.Vip2NewSessionsPerHour = 20
	}
	if c.Vip1NewSessionsPerHour == 0 {
		c.Vip1NewSessionsPerHour = 30
	}
	if c.Vip2MaxConcurrent == 0 {
		c.Vip2MaxConcurrent = 3
	}
	if c.Vip1MaxConcurrent == 0 {
		c.Vip1MaxConcurrent = 3
	}
	return c
}

func (c AdmissionConfig) Validate() error {
	for name, value := range map[string]int{"vip2_new_sessions_per_hour": c.Vip2NewSessionsPerHour, "vip1_new_sessions_per_hour": c.Vip1NewSessionsPerHour, "vip2_max_concurrent": c.Vip2MaxConcurrent, "vip1_max_concurrent": c.Vip1MaxConcurrent} {
		if value <= 0 {
			return errors.New(name + " must be positive")
		}
	}
	return nil
}

type AdmissionRequest struct {
	DecisionReason                                                 string
	CardID, Pool, UserID, UserEmail, UserLevel, SessionID, Channel string
	Now                                                            time.Time
	RequestID                                                      string
	CompatibilityMode                                              bool
	Streaming                                                      bool
	TrustedIdentity                                                bool
	LevelSnapshotFresh                                             bool
	ReserveOnly                                                    bool
	// Set only from the selected card configuration, never request metadata.
	SessionLimitsExempt bool
	// Derived from the server's effective matching policy, never a client flag.
	// Smart VIP2 selection ignores concurrent card capacity, but retains
	// creation rate, personal and identity limits.
	SmartScheduling bool
	// previewOnly evaluates admission against an already-expired read view
	// without changing events or appending a lease. It is used by status reads.
	previewOnly      bool
	knownCardSession bool // Internal durable identity lookup, never a client flag.
}

type AdmissionResult struct {
	Allowed                                                  bool
	ReusedBinding                                            bool
	Kind, Reason                                             string
	HourlyUsed, HourlyLimit, ConcurrentUsed, ConcurrentLimit int
	LeaseVersion                                             string
	Channel                                                  string
	WindowCounted                                            bool
	RetryAfterSeconds                                        int64
}

type admissionEvent struct {
	DecisionReason                                                 string
	CardID, Pool, UserID, UserEmail, UserLevel, SessionID, Channel string
	At, LastRequestAt, ReleasedAt                                  time.Time
	Active, Counted                                                bool
	ReleaseReason                                                  string
	RequestCount                                                   int64
	Version                                                        string
	Kind                                                           string
	Requests                                                       map[string]admissionRequestState
	Reserved                                                       bool
	SessionLimitsExempt                                            bool
}

type admissionRequestState struct {
	StartedAt   time.Time
	HeartbeatAt time.Time
	Streaming   bool
}

type AdmissionLease struct {
	CardID, UserID, UserEmail, UserLevel, SessionID, Channel string
	BoundAt, LastRequestAt                                   time.Time
	RequestCount                                             int64
	Version                                                  string
	Kind                                                     string
	InFlight                                                 int
	Streaming                                                bool
	IdleRemainingSeconds                                     int64
}

type CardAdmissionStatus struct {
	BaseConcurrentLimit, ReturningReservedSlots int
	PolicyVersion                               string
	Error                                       string
	Version                                     int64
	Leases                                      []AdmissionLease
	HourlyUsed, HourlyLimit, ConcurrentLimit    int
	NextNewSessionSlotAt                        time.Time
}

// MemoryAdmissionStore implements atomic admission for a single process. Its
// API is kept independent from selection so a shared store can replace it.
type MemoryAdmissionStore struct {
	mu                sync.Mutex
	events            []admissionEvent
	backend           *admissionDatabase
	disabledCards     map[string]bool
	policies          map[string]AdmissionConfig
	policy            AdmissionConfig
	routing           *userRoutingState
	matching          bool
	assignmentEpoch   uint64
	knownCardSessions map[string]struct{}
}

func (s *MemoryAdmissionStore) expireAndPruneLocked(now time.Time) {
	for i := range s.events {
		e := &s.events[i]
		if !e.Active {
			continue
		}
		for id, request := range e.Requests {
			if now.Sub(request.HeartbeatAt) > 2*time.Minute {
				delete(e.Requests, id)
			}
		}
		if len(e.Requests) > 0 {
			continue
		}
		if s.disabledCards[e.CardID] {
			e.Active = false
			e.ReleaseReason = "card_disabled"
			e.ReleasedAt = now
			continue
		}
		idle := admissionIdleTimeout(e.Channel)
		if now.Sub(e.LastRequestAt) >= idle {
			e.Active = false
			e.ReleaseReason = "idle_timeout"
			e.ReleasedAt = e.LastRequestAt.Add(idle)
		}
	}
	cutHour, cutHistory := now.Add(-time.Hour), now.Add(-24*time.Hour)
	kept := s.events[:0]
	for _, e := range s.events {
		if e.Active || e.ReleasedAt.After(cutHistory) || e.Counted && e.At.After(cutHour) {
			kept = append(kept, e)
		}
	}
	s.events = kept
}

func channelLimits(channel string, cfg AdmissionConfig) (int, int) {
	cfg = cfg.normalized()
	switch channel {
	case "vip2":
		return cfg.Vip2NewSessionsPerHour, cfg.Vip2MaxConcurrent
	case "vip1":
		return cfg.Vip1NewSessionsPerHour, cfg.Vip1MaxConcurrent
	default:
		return 60, 0
	}
}

func requestCardLimits(req AdmissionRequest, cfg AdmissionConfig) (int, int) {
	channel := strings.ToLower(strings.TrimSpace(req.Channel))
	rate, concurrent := channelLimits(channel, cfg)
	// Priority and smart scheduling may exempt concurrency, never creation rate.
	if req.SessionLimitsExempt || req.SmartScheduling && !req.CompatibilityMode && channel == "vip2" {
		concurrent = 0
	}
	return rate, concurrent
}

func (s *MemoryAdmissionStore) admitLocal(req AdmissionRequest, cfg AdmissionConfig) AdmissionResult {
	now := req.Now
	if now.IsZero() {
		now = time.Now()
	}
	channel := strings.ToLower(strings.TrimSpace(req.Channel))
	req.Channel = channel
	limit, concurrentLimit := requestCardLimits(req, cfg)
	s.mu.Lock()
	defer s.mu.Unlock()
	if !req.previewOnly {
		s.expireAndPruneLocked(now)
	}
	// CompatibilityMode is set per request, so a pool with user-level matching
	// disabled does not inherit the persisted global managed switch. This keeps
	// personal VIP limits and grade checks isolated to the selected card pool.
	managedEnabled := s.routing != nil && s.routing.Managed && s.routing.Policy.Enabled && !req.CompatibilityMode
	if managedEnabled || !req.CompatibilityMode && (s.routing == nil || !s.routing.Managed) {
		if managedEnabled {
			if channel != "short" {
				if !req.TrustedIdentity {
					return AdmissionResult{Reason: "ROUTING_IDENTITY_REQUIRED"}
				}
				if !req.LevelSnapshotFresh {
					return AdmissionResult{Reason: "USER_LEVEL_SNAPSHOT_EXPIRED"}
				}
			}
		}
		if !req.SessionLimitsExempt && !req.previewOnly && strings.TrimSpace(req.UserLevel) != "" && reconcileUserChannelQuotasForPool(s.events, req.UserID, req.SessionID, req.UserLevel, req.Pool, now) {
			return AdmissionResult{Reason: "USER_CONCURRENCY_DRAINING"}
		}
	}
	if s.disabledCards[req.CardID] {
		return AdmissionResult{Reason: "CARD_DISABLED"}
	}
	if channel == "vip1" && strings.EqualFold(strings.TrimSpace(req.UserLevel), "D") &&
		(!req.CompatibilityMode || s.routing != nil && s.routing.Managed && s.routing.Policy.Enabled) {
		return AdmissionResult{Reason: "LEVEL_NOT_ELIGIBLE"}
	}
	// A trusted conversation may hold one card binding per credential pool.
	// Keep the same-pool fence outside the quota branch so compatibility mode,
	// fallback and concurrent requests cannot bind another card in that pool.
	if req.TrustedIdentity {
		for _, e := range s.events {
			if e.Active && e.UserID == req.UserID && e.SessionID == req.SessionID &&
				normalizeAdmissionPool(e.Pool) == normalizeAdmissionPool(req.Pool) && e.CardID != req.CardID {
				return AdmissionResult{Reason: "SESSION_CARD_BIND_CONFLICT"}
			}
		}
	}
	for i := range s.events {
		e := &s.events[i]
		if e.Active && normalizeAdmissionPool(e.Pool) == normalizeAdmissionPool(req.Pool) && e.UserID == req.UserID && e.SessionID == req.SessionID {
			// Compatibility-mode message hashes are a best-effort affinity key,
			// not a trusted Answer session claim. They may be reassigned after
			// the selector's legacy affinity window expires; trusted identities
			// are fenced by the guard above and can never duplicate across cards.
			if req.CompatibilityMode && (s.routing == nil || !s.routing.Managed || !s.routing.Policy.Enabled) && e.CardID != req.CardID {
				continue
			}
			if e.CardID != req.CardID {
				return AdmissionResult{Reason: "SESSION_CARD_BIND_CONFLICT"}
			}
			// A session can be reserved before its first model request. Fill the
			// authenticated email once the boundary supplies it, without ever
			// overwriting an established identity with an empty value.
			if e.UserEmail == "" && strings.TrimSpace(req.UserEmail) != "" {
				e.UserEmail = strings.TrimSpace(req.UserEmail)
			}
			if req.ReserveOnly {
				return AdmissionResult{Allowed: true, ReusedBinding: true, Kind: "reused", LeaseVersion: e.Version, Channel: e.Channel}
			}
			if req.RequestID != "" {
				if _, exists := e.Requests[req.RequestID]; exists {
					return AdmissionResult{Allowed: true, ReusedBinding: true, Kind: e.Kind, LeaseVersion: e.Version, Channel: e.Channel}
				}
			}
			e.LastRequestAt = now
			e.DecisionReason = req.DecisionReason
			e.RequestCount++
			e.UserLevel = strings.ToUpper(req.UserLevel)
			if req.RequestID != "" {
				if e.Requests == nil {
					e.Requests = make(map[string]admissionRequestState)
				}
				e.Requests[req.RequestID] = admissionRequestState{StartedAt: now, HeartbeatAt: now, Streaming: req.Streaming}
			}
			return AdmissionResult{Allowed: true, ReusedBinding: true, Kind: e.Kind, HourlyLimit: limit, ConcurrentLimit: concurrentLimit, LeaseVersion: e.Version, Channel: e.Channel}
		}
	}
	cut := now.Add(-time.Hour)
	active, hourly, userChannelActive := 0, 0, 0
	rejoin := false
	var latest *admissionEvent
	for _, e := range s.events {
		if !e.SessionLimitsExempt && e.Active && normalizeAdmissionPool(e.Pool) == normalizeAdmissionPool(req.Pool) && e.Channel == channel && e.UserID == req.UserID {
			userChannelActive++
		}
		if e.CardID != req.CardID {
			continue
		}
		if e.Active {
			active++
		}
		if e.Counted && e.At.After(cut) {
			hourly++
		}
		if normalizeAdmissionPool(e.Pool) == normalizeAdmissionPool(req.Pool) && e.UserID == req.UserID && e.SessionID == req.SessionID && (latest == nil || !e.At.Before(latest.At)) {
			copyEvent := e
			latest = &copyEvent
		}
	}
	rejoin = latest != nil && !latest.Active && latest.ReleaseReason == "idle_timeout" && now.Sub(latest.At) < 3*time.Hour
	known := req.knownCardSession || latest != nil
	if !req.SessionLimitsExempt {
		concurrentLimit = returningConcurrentLimit(s.events, req, concurrentLimit, now)
	}
	result := AdmissionResult{HourlyUsed: hourly, HourlyLimit: limit, ConcurrentUsed: active, ConcurrentLimit: concurrentLimit}
	windowCounted := false
	if s.routing != nil && s.routing.Managed {
		reason, counted := s.userAdmissionReasonLocked(req, now)
		if reason != "" {
			result.Reason = reason
			return result
		}
		windowCounted = counted
	} else if !req.SessionLimitsExempt && !req.CompatibilityMode && strings.TrimSpace(req.UserLevel) != "" && channel != "short" {
		if userChannelActive >= userChannelConcurrentLimit(req.UserLevel, channel, DefaultUserRoutingPolicy()) {
			result.Reason = "user_" + channel + "_concurrent_limit"
			return result
		}
	}
	if concurrentLimit > 0 && active >= concurrentLimit {
		result.Reason = "concurrent_limit"
		return result
	}
	if limit > 0 && hourly >= limit && !known {
		result.Reason = channel + "_new_session_rate_limit"
		var arrivals []time.Time
		for _, e := range s.events {
			if e.CardID == req.CardID && e.Counted && e.At.After(cut) {
				arrivals = append(arrivals, e.At)
			}
		}
		sort.Slice(arrivals, func(i, j int) bool { return arrivals[i].Before(arrivals[j]) })
		wait := arrivals[len(arrivals)-limit].Add(time.Hour).Sub(now)
		result.RetryAfterSeconds = int64((wait + time.Second - 1) / time.Second)
		return result
	}
	result.Allowed = true
	result.WindowCounted = windowCounted
	result.Kind = "new_session"
	if req.previewOnly {
		return result
	}
	if rejoin {
		result.Kind = "idle_timeout_rejoin"
	}
	event := admissionEvent{SessionLimitsExempt: req.SessionLimitsExempt, CardID: req.CardID, Pool: normalizeAdmissionPool(req.Pool), UserID: req.UserID, UserEmail: req.UserEmail, UserLevel: strings.ToUpper(req.UserLevel), SessionID: req.SessionID, Channel: channel, At: now, LastRequestAt: now, Active: true, Counted: !known, RequestCount: 1, Version: uuid.NewString(), Kind: result.Kind}
	if req.ReserveOnly {
		event.Reserved = true
		event.RequestCount = 0
	}
	if req.RequestID != "" {
		event.Requests = map[string]admissionRequestState{req.RequestID: {StartedAt: now, HeartbeatAt: now, Streaming: req.Streaming}}
	}
	s.events = append(s.events, event)
	s.events[len(s.events)-1].DecisionReason = req.DecisionReason
	result.LeaseVersion = event.Version
	result.Channel = channel
	return result
}

func (s *MemoryAdmissionStore) releaseLocal(cardID, userID, sessionID, channel, reason string, now time.Time) {
	s.releaseLocalForPool(cardID, userID, sessionID, channel, "", reason, now)
}

func (s *MemoryAdmissionStore) releaseLocalForPool(cardID, userID, sessionID, channel, pool, reason string, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.events {
		e := &s.events[i]
		if e.CardID == cardID && e.UserID == userID && e.SessionID == sessionID && e.Channel == channel && e.Active &&
			(pool == "" || normalizeAdmissionPool(e.Pool) == pool) {
			e.Active = false
			e.ReleaseReason = strings.ToLower(strings.TrimSpace(reason))
			e.ReleasedAt = now
			break
		}
	}
}

func (s *MemoryAdmissionStore) cardStatusLocal(cardID, channel string, now time.Time, cfg AdmissionConfig) CardAdmissionStatus {
	channel = strings.ToLower(strings.TrimSpace(channel))
	limit, concurrentLimit := channelLimits(channel, cfg)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expireAndPruneLocked(now)
	status := CardAdmissionStatus{HourlyLimit: limit, ConcurrentLimit: concurrentLimit}
	status.BaseConcurrentLimit = concurrentLimit
	if channel == "vip2" {
		status.ReturningReservedSlots = vip2ReturningSlots
		status.ConcurrentLimit += vip2ReturningSlots
	}
	cut := now.Add(-time.Hour)
	var releases []time.Time
	for _, e := range s.events {
		if e.CardID != cardID {
			continue
		}
		if e.Counted && e.At.After(cut) {
			status.HourlyUsed++
			slot := e.At.Add(time.Hour)
			releases = append(releases, slot)
		}
		if e.Active {
			idle := admissionIdleTimeout(e.Channel)
			remaining := int64(e.LastRequestAt.Add(idle).Sub(now).Seconds())
			if remaining < 0 {
				remaining = 0
			}
			streaming := false
			for _, request := range e.Requests {
				streaming = streaming || request.Streaming
			}
			status.Leases = append(status.Leases, AdmissionLease{CardID: e.CardID, UserID: e.UserID, UserEmail: e.UserEmail, UserLevel: e.UserLevel, SessionID: e.SessionID, Channel: e.Channel, BoundAt: e.At, LastRequestAt: e.LastRequestAt, RequestCount: e.RequestCount, Version: e.Version, Kind: e.Kind, InFlight: len(e.Requests), Streaming: streaming, IdleRemainingSeconds: remaining})
		}
	}
	if len(releases) > 0 {
		sort.Slice(releases, func(i, j int) bool { return releases[i].Before(releases[j]) })
		index := status.HourlyUsed - limit
		if index < 0 {
			index = 0
		}
		if index >= len(releases) {
			index = len(releases) - 1
		}
		status.NextNewSessionSlotAt = releases[index]
	}
	return status
}
