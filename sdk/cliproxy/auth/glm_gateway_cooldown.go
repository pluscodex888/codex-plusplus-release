package auth

import (
	"time"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/thinking"
)

const glmGatewayFailureWindow = 10 * time.Minute
const glmGatewayCooldown = 30 * time.Minute
const glmGatewayFailureThreshold = 21

// Completed gateway requests define the failure window. Canceled requests and
// official attempts are excluded. Keeping the newest 21 failures is sufficient:
// a success inside the window prevents a 100% failure rate regardless of count.
type gatewayCircuit struct {
	LastSuccess int64   `json:"last_success,omitempty"`
	Failures    []int64 `json:"failures,omitempty"`
	Until       int64   `json:"until,omitempty"`
}

func gatewayCircuitKey(provider, model string) string {
	return provider + "\x00" + thinking.ParseSuffix(model).ModelName
}

func (m *Manager) glmGatewayCooldownUntil(provider, model string, now time.Time) time.Time {
	s := &m.gatewayStats
	s.mu.Lock()
	defer s.mu.Unlock()
	m.loadGatewayStatisticsLocked()
	state := s.Circuits[gatewayCircuitKey(provider, model)]
	// A success can age out between requests; evaluate the exact rolling window
	// before admitting another attempt as well as when an attempt completes.
	if state != nil && state.Until == 0 && len(state.Failures) >= glmGatewayFailureThreshold &&
		state.LastSuccess <= now.Add(-glmGatewayFailureWindow).UnixNano() &&
		state.Failures[0] > now.Add(-glmGatewayFailureWindow).UnixNano() {
		state.Until = now.Add(glmGatewayCooldown).UnixNano()
		m.saveGatewayStatisticsLocked()
	}
	if state != nil && state.Until > now.UnixNano() {
		return time.Unix(0, state.Until)
	}
	return time.Time{}
}

func (m *Manager) recordGLMGatewayOutcome(provider, model string, success bool, now time.Time) {
	s := &m.gatewayStats
	s.mu.Lock()
	defer s.mu.Unlock()
	m.loadGatewayStatisticsLocked()
	if s.Circuits == nil {
		s.Circuits = make(map[string]*gatewayCircuit)
	}
	key := gatewayCircuitKey(provider, model)
	state := s.Circuits[key]
	if state == nil {
		state = &gatewayCircuit{}
		s.Circuits[key] = state
	}
	// Late in-flight completions neither shorten nor extend an active cooldown.
	if state.Until > now.UnixNano() {
		return
	}
	if state.Until != 0 {
		*state = gatewayCircuit{}
	}
	if success {
		state.LastSuccess = now.UnixNano()
		state.Failures = nil
	} else {
		cutoff := now.Add(-glmGatewayFailureWindow).UnixNano()
		kept := state.Failures[:0]
		for _, at := range state.Failures {
			if at > cutoff {
				kept = append(kept, at)
			}
		}
		state.Failures = append(kept, now.UnixNano())
		if len(state.Failures) > glmGatewayFailureThreshold {
			state.Failures = state.Failures[len(state.Failures)-glmGatewayFailureThreshold:]
		}
		if len(state.Failures) >= glmGatewayFailureThreshold && state.LastSuccess <= cutoff {
			state.Until = now.Add(glmGatewayCooldown).UnixNano()
		}
	}
	m.saveGatewayStatisticsLocked()
}
