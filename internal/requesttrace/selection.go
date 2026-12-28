package requesttrace

import (
	"context"
	"sync"
	"time"
)

// SelectionPart is a closed set. No caller-provided labels or values enter logs.
type SelectionPart uint8

const (
	SelectionManagerLockWait SelectionPart = iota
	SelectionManagerLockedWork
	SelectionPoolPolicyRead
	SelectionAdmissionPolicyRead
	SelectionPolicySnapshot
	SelectionIdentityTransaction
	SelectionPicker
	SelectionSchedulerLockWait
	SelectionBindingRead
	SelectionAdmission
	SelectionRoutingTraceFlush
	selectionPartCount
)

var selectionNames = [...]string{
	"manager_lock_wait", "manager_locked_work", "pool_policy_read", "admission_policy_read", "policy_snapshot", "identity_transaction", "picker",
	"scheduler_lock_wait", "binding_read", "admission", "routing_trace_flush",
}

type selectionKey struct{}
type selectionTiming struct {
	mu       sync.Mutex
	closed   bool
	duration [selectionPartCount]time.Duration
	count    [selectionPartCount]uint64
}

// StartSelection owns one bounded in-memory aggregate. Call finish only after
// selection has returned and all business locks have been released. Nested
// measurements are inclusive; their durations must not be added into a total.
func StartSelection(ctx context.Context) (context.Context, func(error)) {
	trace := Get(ctx)
	if trace == nil {
		return ctx, func(error) {}
	}
	timing := &selectionTiming{}
	started := time.Now()
	child := context.WithValue(ctx, selectionKey{}, timing)
	return child, func(err error) {
		ended := time.Now()
		timing.mu.Lock()
		if timing.closed {
			timing.mu.Unlock()
			return
		}
		timing.closed = true
		durations, counts := timing.duration, timing.count
		timing.mu.Unlock()
		reason := "none"
		if err != nil {
			reason = "operation_error"
		}
		if ctx.Err() != nil {
			reason = Reason(ctx, ctx.Err())
		}
		fields := map[string]any{
			"schema": "selection-timing/v1", "operation_us": ended.Sub(started).Microseconds(),
			"operation_error": err != nil, "reason": reason,
			"durations_inclusive": true,
		}
		for part, name := range selectionNames {
			fields[name+"_us"] = durations[part].Microseconds()
			fields[name+"_count"] = counts[part]
		}
		trace.Event("selection_timing", fields)
	}
}

// MeasureSelection only updates memory, including when called under a business
// lock. No trace sink or diagnostic I/O runs until StartSelection's finish.
func MeasureSelection(ctx context.Context, part SelectionPart) func() {
	if ctx == nil || part >= selectionPartCount {
		return func() {}
	}
	timing, _ := ctx.Value(selectionKey{}).(*selectionTiming)
	if timing == nil {
		return func() {}
	}
	started := time.Now()
	var once sync.Once
	return func() {
		once.Do(func() {
			elapsed := time.Since(started)
			timing.mu.Lock()
			defer timing.mu.Unlock()
			if !timing.closed {
				timing.duration[part] += elapsed
				timing.count[part]++
			}
		})
	}
}
