package auth

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/tidwall/gjson"
)

const cyberPolicyMetadataKey = "__cliproxy_cyber_policy"

type cyberPolicyManualEnableKey struct{}

// WithCyberPolicyManualEnable is used only by the authenticated management
// enable action; a late refresh/update cannot accidentally release a stop.
func WithCyberPolicyManualEnable(ctx context.Context) context.Context {
	return context.WithValue(ctx, cyberPolicyManualEnableKey{}, true)
}

type cyberPolicyObservation struct {
	At        int64  `json:"at"`
	RequestID string `json:"request_id,omitempty"`
}

type cyberPolicyCardState struct {
	Recent  []cyberPolicyObservation `json:"recent"`
	Stopped bool                     `json:"stopped"`
}

// Recognize only structured provider error fields, never arbitrary generated
// text containing the name of a policy. A policy refusal must not rotate cards.
func isCyberPolicyError(err error) bool {
	if err == nil {
		return false
	}
	var typed *Error
	if errors.As(err, &typed) {
		if typed == nil {
			return false
		}
		if strings.EqualFold(typed.Code, "cyber_policy") {
			return true
		}
	}
	body := strings.TrimSpace(err.Error())
	if typed != nil {
		body = strings.TrimSpace(typed.Message)
	}
	if !gjson.Valid(body) {
		return false
	}
	for _, path := range []string{"code", "error.code", "response.error.code"} {
		if strings.EqualFold(gjson.Get(body, path).String(), "cyber_policy") {
			return true
		}
	}
	return false
}

func cyberPolicyState(auth *Auth) cyberPolicyCardState {
	var state cyberPolicyCardState
	if auth == nil || auth.Metadata == nil {
		return state
	}
	encoded, err := json.Marshal(auth.Metadata[cyberPolicyMetadataKey])
	if err == nil {
		_ = json.Unmarshal(encoded, &state)
	}
	return state
}

func cyberPolicyCardStopped(auth *Auth) bool {
	return auth != nil && auth.Disabled && cyberPolicyState(auth).Stopped
}

// Called under Manager.mu. Each actual Codex credential owns its durable
// rolling window; New-API channels can contain many credentials and must not
// be disabled as a substitute. An explicit management enable remains possible.
func recordCyberPolicyCardResult(auth *Auth, result Result, requestID string, now time.Time) bool {
	if auth == nil || !strings.EqualFold(auth.Provider, "codex") || result.Success || !isCyberPolicyError(result.Error) {
		return false
	}
	state := cyberPolicyState(auth)
	recent := make([]cyberPolicyObservation, 0, 2)
	for _, observation := range state.Recent {
		if observation.At <= now.Unix() && observation.At >= now.Add(-24*time.Hour).Unix() {
			if requestID != "" && observation.RequestID == requestID {
				return false
			}
			recent = append(recent, observation)
		}
	}
	recent = append(recent, cyberPolicyObservation{At: now.Unix(), RequestID: requestID})
	if len(recent) > 2 {
		recent = recent[len(recent)-2:]
	}
	state.Recent = recent
	stopped := len(recent) >= 2
	if stopped {
		state.Stopped = true
		auth.Disabled = true
		auth.Status = StatusDisabled
		auth.StatusMessage = "cyber_policy: two risk events within 24 hours"
		auth.SchedulerConsecutiveFailure = 20
		captureSchedulerStopEvidence(auth, SchedulerWorkState{Status: "disabled", Reason: "cyber_policy"}, "automatic", requestID, result.Model, result.Error, now)
	}
	if auth.Metadata == nil {
		auth.Metadata = make(map[string]any)
	}
	auth.Metadata[cyberPolicyMetadataKey] = state
	return stopped
}
