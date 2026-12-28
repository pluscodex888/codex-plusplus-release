package auth

import (
	"sort"
	"strings"
	"time"
)

// VIP usage is scoped to the requested credential pool and contains no card
// identities or message bodies. The no-pool wrapper is retained for legacy
// admin views that intentionally aggregate all pools.
type VIPSessionUsage struct {
	SessionID string    `json:"session_id"`
	BoundAt   time.Time `json:"bound_at"`
}

type VIPChannelUsage struct {
	Active    int               `json:"active"`
	Max       int               `json:"max"`
	Remaining int               `json:"remaining"`
	Sessions  []VIPSessionUsage `json:"sessions"`
}

func accountVIPUsage(state *admissionState, userID, level string) map[string]*VIPChannelUsage {
	return accountVIPUsageForPool(state, userID, level, "")
}

func accountVIPUsageForPool(state *admissionState, userID, level, pool string) map[string]*VIPChannelUsage {
	poolFilter := strings.TrimSpace(pool)
	if poolFilter != "" {
		poolFilter = normalizeAdmissionPool(poolFilter)
	}
	policy := DefaultUserRoutingPolicy()
	if state.Routing.Managed {
		policy = state.Routing.Policy
	}
	result := map[string]*VIPChannelUsage{}
	for _, channel := range []string{"vip2", "vip1"} {
		limit := userChannelConcurrentLimit(level, channel, policy)
		if !sessionChannelEligible(level, true, channel) {
			limit = 0
		}
		usage := &VIPChannelUsage{Max: limit, Sessions: []VIPSessionUsage{}}
		for _, event := range state.Events {
			if !event.SessionLimitsExempt && event.Active && (poolFilter == "" || normalizeAdmissionPool(event.Pool) == poolFilter) && event.UserID == userID && event.Channel == channel {
				usage.Sessions = append(usage.Sessions, VIPSessionUsage{event.SessionID, event.At})
			}
		}
		usage.Active = len(usage.Sessions)
		usage.Remaining = max(0, limit-usage.Active)
		sort.Slice(usage.Sessions, func(i, j int) bool { return usage.Sessions[i].BoundAt.Before(usage.Sessions[j].BoundAt) })
		if limit > 0 || usage.Active > 0 {
			result[channel] = usage
		}
	}
	return result
}
