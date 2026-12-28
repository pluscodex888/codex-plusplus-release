package auth

import (
	"context"
	"crypto/sha256"
	"fmt"
	"time"

	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/executor"
	log "github.com/sirupsen/logrus"
)

// Stable hashes correlate decisions without recording session contents or card emails.
func bindingIdentity(value string) string {
	if value == "" {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(value)))
}

// Called under the selector lock; counts are sampled at most once per 30 seconds.
func (s *SessionAffinitySelector) auditBinding(ctx context.Context, provider, model, key string, opts cliproxyexecutor.Options, previous sessionEntry, state, reason string, picked *Auth, persisted bool) {
	now := time.Now()
	fields := log.Fields{"event": "session_binding_decision", "stage": "candidate", "provider": provider,
		"model": model, "binding_key": key, "session_hash": bindingIdentity(taskSessionID(opts.Headers, opts.OriginalRequest)),
		"lookup": state, "reason": reason, "previous_card_hash": bindingIdentity(previous.authID),
		"binding_updated": persisted, "user_level_matching": s.userLevelMatching, "assignment_epoch": s.assignmentEpoch}
	if !previous.assignedAt.IsZero() {
		fields["previous_assignment_age_seconds"] = int64(now.Sub(previous.assignedAt).Seconds())
	}
	if picked != nil {
		fields["card_hash"], fields["auth_index"] = bindingIdentity(picked.ID), picked.Index
		fields["channel"] = RoutingChannelForAuth(picked)
	}
	selectorLogEntry(ctx).WithFields(fields).Info("session binding decision")
	if now.Before(s.nextBindingSnapshot) {
		return
	}
	s.nextBindingSnapshot = now.Add(30 * time.Second)
	counts := map[string]int{}
	total := 0
	s.cache.mu.RLock()
	for _, entry := range s.cache.entries {
		if entry.expiresAt.IsZero() || now.Before(entry.expiresAt) {
			counts[bindingIdentity(entry.authID)]++
			total++
		}
	}
	s.cache.mu.RUnlock()
	selectorLogEntry(ctx).WithFields(log.Fields{"event": "session_binding_snapshot", "valid_bindings": total,
		"card_bindings": counts, "assignment_epoch": s.assignmentEpoch, "user_level_matching": s.userLevelMatching,
		"scope": "process_memory", "reuse_window_seconds": int64(taskSessionReuseWindow.Seconds())}).Info("session binding snapshot")
}
