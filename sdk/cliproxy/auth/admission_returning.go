package auth

import "time"

const vip2ReturningWindow = 24 * time.Hour
const vip2ReturningSlots = 1

// Keep expiry, countdowns and API policy metadata on the same clock.
func admissionIdleTimeout(channel string) time.Duration {
	switch channel {
	case "vip1":
		return 20 * time.Minute
	default:
		return time.Hour
	}
}

// The reserved slot is card-local and account-bound. Merely reserving a lease
// or polling its status does not establish a usage history. The left boundary
// is exclusive, matching the other rolling windows; future records never qualify.
func hasRecentCardUsage(events []admissionEvent, userID, cardID string, now time.Time) bool {
	if userID == "" || userID == "anonymous" {
		return false
	}
	cut := now.Add(-vip2ReturningWindow)
	for _, event := range events {
		if event.UserID == userID && event.CardID == cardID && event.RequestCount > 0 &&
			event.LastRequestAt.After(cut) && !event.LastRequestAt.After(now) {
			return true
		}
	}
	return false
}

func returningConcurrentLimit(events []admissionEvent, req AdmissionRequest, base int, now time.Time) int {
	if req.Channel == "vip2" && req.TrustedIdentity && base > 0 && hasRecentCardUsage(events, req.UserID, req.CardID, now) {
		return base + vip2ReturningSlots
	}
	return base
}
