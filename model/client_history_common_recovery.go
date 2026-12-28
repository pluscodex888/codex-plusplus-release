package model

import (
	"context"
	"time"
)

// ReserveCommonRecovery permits a new private summary only after the old
// writer recorded a completed, accounted model response rejected for syntax.
// That writer has no executable tools and records this error only after its
// BillingConfirmed check. Unknown work, successful summaries and other errors
// never qualify. Keep the old response digest/costs and use a deterministic
// successor so concurrent continuations cannot both send. No age-based reset.
func (s *ClientHistoryInvocationStore) ReserveCommonRecovery(ctx context.Context, scope ContextSummaryScope, key ClientHistoryInvocationKey, leaseUntil time.Time) (*ClientHistoryInvocation, bool, error) {
	if key.Lane != ClientHistoryLaneCommon {
		return nil, false, ErrClientHistoryInvocationInvalid
	}
	for attempt := 0; attempt < 3; attempt++ {
		row, err := s.ReadForPublish(ctx, scope, key)
		if err != nil {
			return nil, false, err
		}
		if row.State != ClientHistoryInvocationFailed || row.Result.State != ClientHistoryInvocationFailed ||
			row.Result.ErrorCode != "context_client_common_summary_invalid" || !row.Result.UsageKnown ||
			row.Result.OutputSHA == "" || row.DeliverySHA == "" || row.CompletedAt == 0 {
			return row, false, ErrClientHistoryInvocationConflict
		}
		next := key
		next.CycleID = PoolStageDigest([]byte("common-syntax-recovery-v1\x00" + row.ID + "\x00" + row.Result.OutputSHA))
		candidate, owned, err := s.Reserve(ctx, scope, next, leaseUntil)
		if err != nil || owned {
			return candidate, owned, err
		}
		key = next
	}
	return nil, false, ErrClientHistoryInvocationConflict
}
