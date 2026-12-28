package codexquota

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"time"
)

type officialUsageResponse struct {
	PlanType string `json:"plan_type"`
	Credits  *struct {
		Balance   json.RawMessage `json:"balance"`
		Unlimited bool            `json:"unlimited"`
	} `json:"credits"`
	RateLimit struct {
		Allowed         *bool                `json:"allowed"`
		LimitReached    bool                 `json:"limit_reached"`
		PrimaryWindow   *officialUsageWindow `json:"primary_window"`
		SecondaryWindow *officialUsageWindow `json:"secondary_window"`
	} `json:"rate_limit"`
	RateLimitResetCredits *struct {
		AvailableCount *int `json:"available_count"`
	} `json:"rate_limit_reset_credits"`
}

type officialUsageWindow struct {
	UsedPercent        *float64 `json:"used_percent"`
	LimitWindowSeconds float64  `json:"limit_window_seconds"`
	ResetAt            int64    `json:"reset_at"`
	ResetAfterSeconds  float64  `json:"reset_after_seconds"`
}

// SnapshotFromOfficialUsage converts the official wham/usage response into the
// same cursor used by passive response-header observations.
func SnapshotFromOfficialUsage(data []byte, observedAt time.Time) (Snapshot, error) {
	var payload officialUsageResponse
	if err := json.Unmarshal(data, &payload); err != nil {
		return Snapshot{}, fmt.Errorf("decode official quota response: %w", err)
	}
	window := selectOfficialWeeklyWindow(payload.RateLimit.PrimaryWindow, payload.RateLimit.SecondaryWindow)
	if window == nil || window.UsedPercent == nil {
		return Snapshot{}, fmt.Errorf("official quota response has no weekly window")
	}
	observedAt = observedAt.UTC()
	resetAt := time.Time{}
	if window.ResetAt > 0 {
		resetAt = time.Unix(window.ResetAt, 0).UTC()
	} else if window.ResetAfterSeconds > 0 {
		resetAt = observedAt.Add(time.Duration(window.ResetAfterSeconds * float64(time.Second))).UTC()
	}
	snapshot := Snapshot{
		Source:            SourceActiveOfficial,
		PlanType:          payload.PlanType,
		WeeklyUsedPercent: clampPercent(*window.UsedPercent),
		WeeklyResetAt:     resetAt,
		ObservedAt:        observedAt,
	}
	if payload.RateLimitResetCredits != nil {
		snapshot.ResetCredits = payload.RateLimitResetCredits.AvailableCount
	}
	if payload.Credits != nil && !payload.Credits.Unlimited && len(payload.Credits.Balance) > 0 {
		text := string(payload.Credits.Balance)
		var quoted string
		if json.Unmarshal(payload.Credits.Balance, &quoted) == nil {
			text = quoted
		}
		if balance, err := strconv.ParseFloat(text, 64); err == nil && balance >= 0 && !math.IsNaN(balance) && !math.IsInf(balance, 0) {
			snapshot.CreditBalance = &balance
		}
	}
	snapshot.LimitReached = payload.RateLimit.LimitReached || (payload.RateLimit.Allowed != nil && !*payload.RateLimit.Allowed)
	shortExhausted := false
	for _, candidate := range []*officialUsageWindow{payload.RateLimit.PrimaryWindow, payload.RateLimit.SecondaryWindow} {
		if candidate == nil || candidate.UsedPercent == nil || *candidate.UsedPercent < 100 {
			continue
		}
		snapshot.LimitReached = true
		if candidate.LimitWindowSeconds > 0 && candidate.LimitWindowSeconds < 24*60*60 {
			shortExhausted = true
		}
		until := time.Time{}
		if candidate.ResetAt > 0 {
			until = time.Unix(candidate.ResetAt, 0).UTC()
		} else if candidate.ResetAfterSeconds > 0 {
			until = observedAt.Add(time.Duration(candidate.ResetAfterSeconds * float64(time.Second)))
		}
		if until.After(snapshot.LimitResetAt) {
			snapshot.LimitResetAt = until
		}
	}
	snapshot.WeeklyExhaustedOnly = snapshot.WeeklyUsedPercent >= 100 && !shortExhausted
	return snapshot, nil
}

func selectOfficialWeeklyWindow(primary, secondary *officialUsageWindow) *officialUsageWindow {
	var selected *officialUsageWindow
	for _, window := range []*officialUsageWindow{primary, secondary} {
		if window == nil || window.UsedPercent == nil || window.LimitWindowSeconds < 24*60*60 {
			continue
		}
		if selected == nil || window.LimitWindowSeconds > selected.LimitWindowSeconds {
			selected = window
		}
	}
	if selected != nil {
		return selected
	}
	if secondary != nil && secondary.UsedPercent != nil {
		return secondary
	}
	if primary != nil && primary.UsedPercent != nil {
		return primary
	}
	return nil
}
