package auth

import (
	"context"
	"errors"
	"sort"
	"time"
)

type RoutingSession struct {
	SessionID            string    `json:"session_id"`
	CardID               string    `json:"card_id"`
	Channel              string    `json:"channel"`
	Status               string    `json:"status"`
	BoundAt              time.Time `json:"bound_at"`
	LastMessageAt        time.Time `json:"last_message_at"`
	IdleTimeoutSeconds   int       `json:"idle_timeout_seconds"`
	IdleRemainingSeconds int64     `json:"idle_remaining_seconds"`
	LeaseVersion         string    `json:"lease_version"`
	AdmissionKind        string    `json:"admission_kind"`
	RequestCount         int64     `json:"request_count"`
}

type ChannelCapacity struct {
	Active                    int      `json:"active"`
	Capacity                  *int     `json:"capacity"`
	Remaining                 *int     `json:"remaining"`
	Utilization               *float64 `json:"utilization"`
	MaxConcurrentPerCard      int      `json:"max_concurrent_sessions_per_card"`
	NewSessionsPerHourPerCard int      `json:"new_sessions_per_hour_per_card"`
}

type UserRoutingStatus struct {
	CredentialGroup         string                      `json:"credential_group"`
	VIPUsage                map[string]*VIPChannelUsage `json:"vip_usage"`
	SessionSelectionEnabled bool                        `json:"session_selection_enabled"`
	MatchingEnabled         bool                        `json:"matching_enabled"`
	PolicyVersion           string                      `json:"policy_version"`
	ServerTime              time.Time                   `json:"server_time"`
	Sessions                []RoutingSession            `json:"sessions"`
	UserCapacity            struct {
		Active    int `json:"active"`
		Max       int `json:"max"`
		Remaining int `json:"remaining"`
	} `json:"user_capacity"`
	Channels     map[string]*ChannelCapacity `json:"channels"`
	LastDecision struct {
		Channel       string `json:"channel"`
		Fallback      bool   `json:"fallback"`
		Reason        string `json:"reason"`
		AdmissionKind string `json:"admission_kind"`
	} `json:"last_decision"`
}

func (m *Manager) UserRoutingStatus(userID, level string, expired bool, pools ...string) (UserRoutingStatus, error) {
	return m.UserRoutingStatusContext(context.Background(), userID, level, expired, pools...)
}

// UserRoutingStatusContext is the request-bound, read-only status path. It
// never sweeps leases or enters the admission writer transaction.
func (m *Manager) UserRoutingStatusContext(ctx context.Context, userID, level string, expired bool, pools ...string) (UserRoutingStatus, error) {
	result := UserRoutingStatus{ServerTime: time.Now().UTC(), Sessions: []RoutingSession{}, Channels: map[string]*ChannelCapacity{}}
	if userID == "" || m == nil || m.scheduler == nil {
		return result, errors.New("routing identity is required")
	}
	pool := "default"
	if len(pools) > 0 {
		pool = normalizeAdmissionPool(pools[0])
	}
	cfg, matching, err := m.AdmissionPolicyForPoolContext(ctx, pool)
	if err != nil {
		return result, err
	}
	result.MatchingEnabled = matching && !expired
	result.PolicyVersion = AdmissionPolicyVersion(cfg, matching)
	result.CredentialGroup = pool
	if !matching {
		result.VIPUsage = map[string]*VIPChannelUsage{}
		return result, nil
	}
	if level == "D" {
		result.UserCapacity.Max = userChannelConcurrentLimit(level, "vip2", DefaultUserRoutingPolicy())
	} else if level == "C" {
		result.UserCapacity.Max = 1
	}
	for _, channel := range []string{"vip2", "vip1", "short"} {
		metrics := &ChannelCapacity{}
		if channel != "short" {
			zero := 0
			metrics.Capacity = &zero
			rate, concurrent := channelLimits(channel, cfg)
			metrics.MaxConcurrentPerCard = concurrent
			metrics.NewSessionsPerHourPerCard = rate
		}
		result.Channels[channel] = metrics
	}
	for _, card := range m.List() {
		if !authMatchesCredentialGroup(card, pool) {
			continue
		}
		if card.Disabled || card.Status == StatusDisabled || SchedulerWorkStatus(card, result.ServerTime) != "schedulable" {
			continue
		}
		channel := RoutingChannelForAuth(card)
		if capacity := result.Channels[channel]; capacity.Capacity != nil {
			cardCapacity := capacity.MaxConcurrentPerCard
			if channel == "vip2" {
				cardCapacity += vip2ReturningSlots
			}
			*capacity.Capacity += cardCapacity
		}
	}
	m.scheduler.mu.Lock()
	store := m.scheduler.admission
	m.scheduler.mu.Unlock()
	snapshot, err := store.readSnapshot(ctx, result.ServerTime, false)
	if err != nil {
		return result, err
	}
	state := snapshot.readOnlyRoutingState(pool, result.ServerTime)
	result.VIPUsage = accountVIPUsageForPool(state, userID, level, pool)
	result.SessionSelectionEnabled = matching && !state.Routing.Managed
	if state.Routing.Managed && (level == "C" || level == "D") {
		result.UserCapacity.Max = userChannelConcurrentLimit(level, "vip2", state.Routing.Policy)
	}
	var latest time.Time
	for _, event := range state.Events {
		if event.UserID == userID && event.LastRequestAt.After(latest) {
			latest = event.LastRequestAt
			result.LastDecision.Channel = event.Channel
			result.LastDecision.Fallback = result.MatchingEnabled && event.Channel != userLevelChannelOrder(level)[0]
			result.LastDecision.Reason = event.DecisionReason
			result.LastDecision.AdmissionKind = event.Kind
		}
		if !event.Active {
			continue
		}
		if metric := result.Channels[event.Channel]; metric != nil {
			metric.Active++
		}
		if event.UserID != userID {
			continue
		}
		idle := int(admissionIdleTimeout(event.Channel).Seconds())
		if event.Channel == "vip2" {
			result.UserCapacity.Active++
		}
		remaining := int64(idle) - int64(result.ServerTime.Sub(event.LastRequestAt).Seconds())
		if remaining < 0 {
			remaining = 0
		}
		status := "idle"
		if len(event.Requests) > 0 {
			status = "in_flight"
		}
		for _, request := range event.Requests {
			if request.Streaming {
				status = "streaming"
			}
		}
		result.Sessions = append(result.Sessions, RoutingSession{SessionID: event.SessionID, CardID: event.CardID, Channel: event.Channel, Status: status, BoundAt: event.At, LastMessageAt: event.LastRequestAt, IdleTimeoutSeconds: idle, IdleRemainingSeconds: remaining, LeaseVersion: event.Version, AdmissionKind: event.Kind, RequestCount: event.RequestCount})
	}
	sort.Slice(result.Sessions, func(i, j int) bool { return result.Sessions[i].BoundAt.Before(result.Sessions[j].BoundAt) })
	result.UserCapacity.Remaining = result.UserCapacity.Max - result.UserCapacity.Active
	if result.UserCapacity.Remaining < 0 {
		result.UserCapacity.Remaining = 0
	}
	for _, metrics := range result.Channels {
		if metrics.Capacity == nil {
			continue
		}
		remaining := *metrics.Capacity - metrics.Active
		if remaining < 0 {
			remaining = 0
		}
		utilization := 0.0
		if *metrics.Capacity > 0 {
			utilization = float64(metrics.Active) / float64(*metrics.Capacity)
		}
		metrics.Remaining = &remaining
		metrics.Utilization = &utilization
	}
	return result, nil
}
