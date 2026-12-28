package auth

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/executor"
	log "github.com/sirupsen/logrus"
)

const routingTraceMetadataKey = "routing_decision_trace"
const routingTraceLimit = 256

// Buffer diagnostics until selection releases scheduler/store locks. Tracing
// never acquires a lease, probes a card, modifies a cursor or changes admission.
type routingTrace struct {
	entry   *log.Entry
	base    log.Fields
	steps   []log.Fields
	dropped int
}

func newRoutingTrace(ctx context.Context, pool, provider string) *routingTrace {
	return &routingTrace{entry: selectorLogEntry(ctx), base: log.Fields{
		"event": "routing_trace", "trace_id": uuid.NewString(), "pool": traceLabel(pool), "provider": traceLabel(provider),
	}}
}

func traceLabel(value string) string {
	value = strings.Map(func(r rune) rune {
		if r < 32 || r == 127 {
			return -1
		}
		return r
	}, value)
	if len(value) > 128 {
		return value[:128]
	}
	return value
}

func (t *routingTrace) add(stage string, fields log.Fields) {
	if t == nil {
		return
	}
	if len(t.steps) >= routingTraceLimit && stage != "complete" {
		t.dropped++
		return
	}
	if fields == nil {
		fields = log.Fields{}
	}
	fields["stage"] = stage
	t.steps = append(t.steps, fields)
}

func (t *routingTrace) flush() {
	for i, step := range t.steps {
		fields := make(log.Fields, len(t.base)+len(step)+1)
		for k, v := range t.base {
			fields[k] = v
		}
		for k, v := range step {
			fields[k] = v
		}
		fields["step"] = i + 1
		t.entry.WithFields(fields).Info("routing decision trace")
	}
	if t.dropped > 0 {
		t.entry.WithFields(t.base).WithField("dropped_steps", t.dropped).Info("routing trace limit reached")
	}
}

func traceFromOptions(opts cliproxyexecutor.Options) *routingTrace {
	t, _ := opts.Metadata[routingTraceMetadataKey].(*routingTrace)
	return t
}

func traceErrorCode(err error) string {
	if err == nil {
		return ""
	}
	if e, ok := err.(*Error); ok {
		return traceLabel(e.Code)
	}
	if err == context.Canceled {
		return "context_canceled"
	}
	if err == context.DeadlineExceeded {
		return "deadline_exceeded"
	}
	return "selection_error" // Never log arbitrary error bodies or credentials.
}

func traceSessionSource(id string, managed, ephemeral bool) string {
	if ephemeral {
		return "ephemeral_request"
	}
	if managed {
		return "managed_session_id_header"
	}
	for prefix, source := range map[string]string{"claude:": "body_metadata_claude_session", "header:": "x_session_id_header", "codex:": "session_id_header", "clientreq:": "x_client_request_id_header", "user:": "body_metadata_user_id", "conv:": "body_conversation_id", "msg:": "message_hash_fallback"} {
		if strings.HasPrefix(id, prefix) {
			return source
		}
	}
	return "other_derived_session"
}

func (t *routingTrace) admission(stage string, card *Auth, result AdmissionResult) {
	t.add(stage, log.Fields{"card_hash": bindingIdentity(card.ID), "auth_index": card.Index,
		"allowed": result.Allowed, "reason": result.Reason, "admission_kind": result.Kind, "actual_channel": result.Channel,
		"hourly_used": result.HourlyUsed, "hourly_limit": result.HourlyLimit,
		"concurrent_used": result.ConcurrentUsed, "concurrent_limit": result.ConcurrentLimit})
}

// Capture the entire provider catalog, including cards absent from the model
// shard. This explains why a specific enabled card never reaches the picker.
// All reads happen under s.mu; emitted log I/O is deferred to trace.flush.
func traceSchedulerCandidatesLocked(opts cliproxyexecutor.Options, provider *providerScheduler, shard *modelScheduler, model string, tried map[string]struct{}, strategy schedulerStrategy, boundID string) func(*Auth) {
	t := traceFromOptions(opts)
	if t == nil || provider == nil {
		return func(*Auth) {}
	}
	rotationKey := admissionRotationKey(opts)
	before := map[int]int{}
	if shard != nil {
		for p, b := range shard.readyByPriority {
			before[p] = b.all.cursors[rotationKey]
		}
	}
	t.add("picker_start", log.Fields{"candidate_provider": traceLabel(provider.providerKey), "model": traceLabel(model), "strategy": int(strategy), "rotation_key": traceLabel(rotationKey), "bound_card_hash": bindingIdentity(boundID)})
	ids := make([]string, 0, len(provider.auths))
	for id := range provider.auths {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	excluded := excludedAuthIDsFromMetadata(opts.Metadata)
	for _, id := range ids {
		meta := provider.auths[id]
		if meta == nil || meta.auth == nil {
			continue
		}
		a := meta.auth
		reason := "eligible"
		var entry *scheduledAuth
		if shard != nil {
			entry = shard.entries[id]
		}
		switch {
		case !authMatchesCredentialGroup(a, credentialGroupFromMetadata(opts.Metadata)):
			reason = "pool_mismatch"
		case admissionCandidateRejectReason(a, opts) != "":
			reason = admissionCandidateRejectReason(a, opts)
		case entry == nil:
			reason = "model_not_supported"
		case entry.state == scheduledStateDisabled:
			reason = "disabled"
		case entry.state == scheduledStateCooldown && entry.nextRetryAt.After(time.Now()):
			reason = "cooldown"
		case entry.state == scheduledStateBlocked:
			reason = "model_or_health_blocked"
		case !entry.hasCapacityLocked():
			reason = "request_concurrency_full"
		default:
			if _, ok := excluded[id]; ok {
				reason = "request_excluded"
			} else if _, ok := tried[id]; ok {
				reason = "already_tried"
			}
		}
		fields := log.Fields{"card_hash": bindingIdentity(id), "auth_index": a.Index, "card_channel": RoutingChannelForAuth(a), "reason": reason, "priority": meta.priority, "weight": meta.weight, "request_limit": meta.maxRequests}
		if meta.runtime != nil {
			fields["in_flight_requests"] = meta.runtime.currentRequests
		}
		if entry != nil {
			fields["scheduler_state"] = int(entry.state)
			fields["schedule_rank"] = entry.scheduleRankLocked()
		}
		t.add("candidate", fields)
	}
	return func(selected *Auth) {
		fields := log.Fields{"rotation_key": traceLabel(rotationKey), "cursor_before": before}
		after := map[int]int{}
		if shard != nil {
			for p, b := range shard.readyByPriority {
				after[p] = b.all.cursors[rotationKey]
			}
		}
		fields["cursor_after"] = after
		if selected != nil {
			fields["card_hash"] = bindingIdentity(selected.ID)
			fields["auth_index"] = selected.Index
			fields["actual_channel"] = RoutingChannelForAuth(selected)
		}
		t.add("picker_result", fields)
	}
}
