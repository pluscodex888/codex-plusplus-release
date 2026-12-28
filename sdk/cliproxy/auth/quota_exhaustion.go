package auth

import (
	"context"
	"strings"
	"time"

	"github.com/tidwall/gjson"
)

func isConfirmedQuotaError(err *Error) bool {
	if err == nil {
		return false
	}
	codes := []string{err.Code}
	if gjson.Valid(err.Message) {
		for _, path := range []string{"error.code", "error.type", "response.error.code", "response.error.type", "code", "type"} {
			codes = append(codes, gjson.Get(err.Message, path).String())
		}
	}
	for _, code := range codes {
		switch strings.ToLower(strings.TrimSpace(code)) {
		case "usage_limit_reached", "insufficient_quota", "quota_exceeded":
			return true
		}
	}
	return false
}

func quotaRetryAfter(err *Error, retryAfter *time.Duration, now time.Time) *time.Duration {
	if err == nil {
		return nil
	}
	for _, path := range []string{
		"error.resets_at",
		"response.error.resets_at",
		"resets_at",
		"error.reset_at",
		"response.error.reset_at",
		"reset_at",
	} {
		value := gjson.Get(err.Message, path)
		if !value.Exists() {
			continue
		}
		resetAt := value.Int()
		if resetAt > 100000000000 {
			resetAt /= 1000
		}
		if resetAt <= 0 {
			continue
		}
		resetTime := time.Unix(resetAt, 0)
		if resetTime.After(now) {
			wait := resetTime.Sub(now)
			return &wait
		}
	}
	for _, path := range []string{
		"error.resets_in_seconds",
		"response.error.resets_in_seconds",
		"resets_in_seconds",
		"error.reset_in_seconds",
		"response.error.reset_in_seconds",
		"reset_in_seconds",
	} {
		value := gjson.Get(err.Message, path)
		if seconds := value.Int(); value.Exists() && seconds > 0 {
			wait := time.Duration(seconds) * time.Second
			return &wait
		}
	}
	if retryAfter != nil && *retryAfter > 0 {
		wait := *retryAfter
		return &wait
	}
	return nil
}

func confirmedQuotaExhausted(auth *Auth, now time.Time) bool {
	return auth != nil && auth.Quota.Exceeded && auth.Quota.Reason == "usage_limit_reached" && auth.Quota.NextRecoverAt.After(now)
}

// ObserveQuotaAvailability applies official quota observations without inventing
// request failures or changing the operator's enabled/disabled setting.
func (m *Manager) ObserveQuotaAvailability(ctx context.Context, authID string, exhausted bool, resetAt time.Time) {
	if m == nil {
		return
	}
	now := time.Now()
	defer m.reconcileStandby(ctx, time.Now())
	m.mu.Lock()
	a := m.auths[authID]
	if a == nil {
		m.mu.Unlock()
		return
	}
	previousWorkState := SchedulerWorkStateForAuth(a, now)
	observeStandbyQuota(a, !exhausted, now)
	changed := true
	if exhausted {
		if !resetAt.After(now) {
			if confirmedQuotaExhausted(a, now) {
				resetAt = a.Quota.NextRecoverAt
			} else {
				resetAt = now.Add(2 * time.Hour)
			}
		}
		if confirmedQuotaExhausted(a, now) && a.Quota.NextRecoverAt.Equal(resetAt) {
			m.mu.Unlock()
			return
		}
		a.Quota = QuotaState{Exceeded: true, Reason: "usage_limit_reached", NextRecoverAt: resetAt}
		a.Unavailable, a.NextRetryAfter = true, resetAt
		a.StatusMessage = "quota_exceeded"
		changed = true
	} else if a.Quota.Reason == "usage_limit_reached" {
		a.Quota = QuotaState{}
		if scoreBasedScheduling(a) {
			a.SchedulerConsecutiveFailure = 0
			a.SchedulerConsecutive429 = 0
			a.SchedulerConsecutiveTimeout = 0
			a.SchedulerConsecutiveTransient = 0
			a.SchedulerConsecutiveSuccess = 0
			a.SchedulerAvgLatencyMS = 0
		}
		updateAggregatedAvailability(a, now)
		changed = true
	}
	var snapshot *Auth
	if changed {
		currentWorkState := SchedulerWorkStateForAuth(a, now)
		if exhausted && !a.Disabled &&
			(previousWorkState.Status == "schedulable" || previousWorkState.Reason != currentWorkState.Reason ||
				!previousWorkState.Until.Equal(currentWorkState.Until)) {
			captureSchedulerStopEvidence(a, currentWorkState, "automatic", requestIDFromContext(ctx), "", nil, now)
		}
		a.UpdatedAt = now
		if errPersist := m.persist(ctx, a); errPersist != nil {
			logEntryWithRequestID(ctx).WithError(errPersist).WithField("auth_id", a.ID).Warn("failed to persist quota stop evidence")
		}
		snapshot = a.Clone()
	}
	m.mu.Unlock()
	if snapshot != nil {
		if m.scheduler != nil {
			m.scheduler.upsertAuth(snapshot)
		}
		m.persistCooldownStates(ctx)
	}
}
