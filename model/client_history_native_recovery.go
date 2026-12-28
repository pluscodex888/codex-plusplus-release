package model

import (
	"context"
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/poolwire"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ReserveNativeRecovery follows at most three settled, uncommitted failures
// or terminal pool requests proven never admitted. It never resets an
// invocation or retries unknown work based on age.
// Each successor has a deterministic identity shared by concurrent callers;
// the caller must use its returned key at dispatch and completion boundaries.
// This is only native compaction: ordinary requests and executable tools cannot
// acquire a retry through this method.
func (s *ClientHistoryInvocationStore) ReserveNativeRecovery(ctx context.Context, scope ContextSummaryScope, key ClientHistoryInvocationKey, leaseUntil time.Time) (*ClientHistoryInvocation, bool, error) {
	if key.Lane != ClientHistoryLaneNative {
		return nil, false, ErrClientHistoryInvocationInvalid
	}
	for attempt := 0; attempt < 3; attempt++ {
		row, err := s.ReadForPublish(ctx, scope, key)
		if err != nil {
			return nil, false, err
		}
		if row.State != ClientHistoryInvocationUnknown && row.State != ClientHistoryInvocationFailed {
			return row, false, ErrClientHistoryInvocationConflict
		}
		var request PoolStageRequest
		if err = s.db.WithContext(ctx).Where("request_id = ? AND user_id = ?", row.RequestID, scope.OwnerUserID).Take(&request).Error; err != nil {
			return row, false, ErrClientHistoryInvocationReceipt
		}
		if request.State != "canceled" && request.State != "settled" {
			return row, false, ErrClientHistoryInvocationReceipt
		}
		if request.CurrentStage == -1 {
			proof, err := s.nativeUnadmittedPoolProof(ctx, scope, row)
			if err != nil {
				return row, false, err
			}
			next := key
			next.CycleID = PoolStageDigest([]byte("native-unadmitted-recovery-v1\x00" + row.ID + "\x00" + proof))
			candidate, owned, err := s.Reserve(ctx, scope, next, leaseUntil)
			if err != nil || owned {
				return candidate, owned, err
			}
			key = next
			continue
		}
		var stage PoolBillingStage
		if err = s.db.WithContext(ctx).Where("request_id = ? AND stage_index = ?", row.RequestID, request.CurrentStage).Take(&stage).Error; err != nil {
			return row, false, ErrClientHistoryInvocationReceipt
		}
		proof := ClientHistoryInvocationReceipt{StageIndex: stage.StageIndex, ReceiptSHA: stage.ReceiptDigest}
		result, err := clientHistoryPoolReceiptResult(s.db.WithContext(ctx), scope, row, proof)
		var claims poolwire.Claims
		if err != nil || common.DecodeJsonStrict([]byte(stage.ReceiptJSON), &claims) != nil ||
			result.State != ClientHistoryInvocationFailed || claims.Outcome != "failure" ||
			claims.OutputCommitted || stage.State != "refunded" || stage.UsagePending {
			return row, false, ErrClientHistoryInvocationReceipt
		}
		if row.State == ClientHistoryInvocationUnknown {
			row, err = s.ReconcileUnknown(ctx, scope, key, row.Fence, proof)
			if err != nil {
				// Another reader may have reconciled the same signed receipt.
				if !errors.Is(err, ErrClientHistoryInvocationConflict) {
					return nil, false, err
				}
				row, err = s.ReadForPublish(ctx, scope, key)
				if err != nil || row.State != ClientHistoryInvocationFailed || row.Result.ReceiptSHA != proof.ReceiptSHA {
					return row, false, ErrClientHistoryInvocationConflict
				}
			}
		}
		next := key
		next.CycleID = PoolStageDigest([]byte("native-receipt-recovery-v1\x00" + row.ID + "\x00" + proof.ReceiptSHA))
		candidate, owned, err := s.Reserve(ctx, scope, next, leaseUntil)
		if err != nil || owned {
			return candidate, owned, err
		}
		key = next
	}
	return nil, false, ErrClientHistoryInvocationConflict
}

// A canceled request with no stage can never receive a later grant:
// ReservePoolBillingStage locks that same row and requires state=active.
// CPA requires this grant BEFORE physical execution. Bind that durable absence
// to the final dispatch digest, not to an HTTP error string or an expired lease.
// Preserve the old unknown observation verbatim; this proof is not a fabricated
// provider receipt, zero-usage result, or permission to resend its old fence.
func (s *ClientHistoryInvocationStore) nativeUnadmittedPoolProof(ctx context.Context, scope ContextSummaryScope, row *ClientHistoryInvocation) (string, error) {
	if row.Lane != ClientHistoryLaneNative || row.RequestID != row.ID || row.DispatchedAt <= 0 ||
		!clientHistoryInvocationDigest(row.DeliverySHA) || row.State != ClientHistoryInvocationUnknown ||
		row.Result != (ClientHistoryInvocationResult{State: ClientHistoryInvocationUnknown, ErrorCode: "context_client_native_round_failed"}) {
		return "", ErrClientHistoryInvocationReceipt
	}
	var proof string
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var request PoolStageRequest
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("request_id = ? AND user_id = ?", row.ID, scope.OwnerUserID).Take(&request).Error; err != nil {
			return ErrClientHistoryInvocationReceipt
		}
		if request.State != "canceled" || request.CurrentStage != -1 || request.TokenID <= 0 || request.RequestDigest != row.DeliverySHA ||
			!clientHistoryInvocationDigest(request.OriginalDigest) || request.RequestNonce == "" || request.PlanRevision == "" {
			return ErrClientHistoryInvocationReceipt
		}
		var count int64
		if err := tx.Model(&PoolBillingStage{}).Where("request_id = ?", row.ID).Count(&count).Error; err != nil {
			return err
		}
		if count != 0 {
			return ErrClientHistoryInvocationReceipt
		}
		// Also reject inconsistent orphan accounting, rather than interpreting
		// a missing stage row as evidence that its reservation never happened.
		references := make([]string, 17)
		for i := range references {
			references[i] = PoolStageBillingReference(row.ID, request.PlanRevision, i)
		}
		if err := tx.Model(&PoolStageAmountOperation{}).Where("billing_reference IN ?", references).Count(&count).Error; err != nil {
			return err
		}
		if count != 0 {
			return ErrClientHistoryInvocationReceipt
		}
		proof = PoolStageDigest([]byte(request.RequestID + "\x00" + request.RequestDigest + "\x00" + request.OriginalDigest + "\x00" + request.RequestNonce + "\x00" + request.PlanRevision))
		return nil
	})
	return proof, err
}
