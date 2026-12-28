package model

import (
	"errors"
	"math"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// PoolStageCompensation is an operator-reviewed, exact pending debit. This is
// not an upstream receipt or an estimate of provider usage. The approval bytes
// live in the private maintenance archive; their digest binds the SQL marker.
type PoolStageCompensation struct {
	RequestID        string `json:"request_id"`
	UserID           int    `json:"user_id"`
	TokenID          int    `json:"token_id"`
	Version          int64  `json:"version"`
	BillingReference string `json:"billing_reference"`
	ReceiptDigest    string `json:"receipt_digest"`
	DebitID          int    `json:"debit_id"`
	Quota            int    `json:"quota"`
	GiftQuota        int    `json:"gift_quota"`
	PaidQuota        int    `json:"paid_quota"`
	// Binds operator evidence of an expired interrupted attempt. This is not
	// a generated provider receipt and does not assert zero upstream usage.
	MissingReceiptEvidenceSHA256 string `json:"missing_receipt_evidence_sha256,omitempty"`
}

type PoolCompensationResult struct {
	RequestID         string `json:"request_id"`
	Quota             int    `json:"quota"`
	AlreadyApplied    bool   `json:"already_applied"`
	ApprovalOperation string `json:"approval_operation"`
}

// CompensatePendingPoolStages atomically restores original wallet sources and
// token quotas. No HTTP endpoint exposes this operation. The explicit operator
// approval is required; all stage identities must still match the reviewed plan.
// Dry runs execute the same checks and roll back the entire transaction.
func CompensatePendingPoolStages(items []PoolStageCompensation, approvalDigest string, apply bool) ([]PoolCompensationResult, error) {
	if len(items) == 0 || len(items) > 16 || len(approvalDigest) != 64 {
		return nil, ErrPoolStageConflict
	}
	seen := make(map[string]bool)
	for _, item := range items {
		if item.RequestID == "" || seen[item.RequestID] || item.UserID <= 0 || item.TokenID <= 0 || item.Version <= 0 || item.DebitID <= 0 ||
			item.Quota <= 0 || item.Quota > math.MaxInt32 || item.PaidQuota < 0 || item.GiftQuota < 0 ||
			int64(item.PaidQuota)+int64(item.GiftQuota) != int64(item.Quota) {
			return nil, ErrPoolStageConflict
		}
		if item.MissingReceiptEvidenceSHA256 != "" {
			if !poolCompensationDigest(item.MissingReceiptEvidenceSHA256) || item.ReceiptDigest != "" {
				return nil, ErrPoolStageConflict
			}
		} else if !poolCompensationDigest(item.ReceiptDigest) {
			return nil, ErrPoolStageConflict
		}
		seen[item.RequestID] = true
	}
	dryRun := errors.New("pool_compensation_dry_run")
	var results []PoolCompensationResult
	err := withDatabaseWriteRetry(func() error {
		results = nil
		return DB.Transaction(func(tx *gorm.DB) error {
			for _, item := range items {
				var request PoolStageRequest
				if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&request, "request_id = ?", item.RequestID).Error; err != nil {
					return err
				}
				var stage PoolBillingStage
				if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&stage, "billing_reference = ?", item.BillingReference).Error; err != nil {
					return err
				}
				if request.UserID != item.UserID || request.TokenID != item.TokenID || request.CurrentStage != 0 || stage.RequestID != item.RequestID || stage.StageIndex != 0 ||
					stage.BillingReference != PoolStageBillingReference(item.RequestID, request.PlanRevision, 0) || stage.ReservedQuota != item.Quota || stage.ActualQuota != 0 ||
					stage.FundingSource != "wallet" || stage.SubscriptionID != 0 || stage.UsageDigest != "" || stage.CorrectionDigest != "" {
					return ErrPoolStageConflict
				}
				expectedRequest, expectedStage := "settlement_pending", "receipt_failure"
				if item.MissingReceiptEvidenceSHA256 != "" {
					expectedRequest, expectedStage = "receipt_pending", "reserved"
					if request.ExpiresAt > common.GetTimestamp()-300 || stage.OutputCommitted || stage.UsagePending ||
						stage.ReceiptDigest != "" || stage.ReceiptJSON != "" || stage.PendingUsageReceiptDigest != "" || stage.PendingUsageReceiptJSON != "" {
						return ErrPoolStageConflict
					}
				} else if !stage.OutputCommitted || !stage.UsagePending || stage.ReceiptDigest != item.ReceiptDigest || stage.PendingUsageReceiptDigest != item.ReceiptDigest ||
					PoolStageDigest([]byte(stage.ReceiptJSON)) != item.ReceiptDigest || stage.ReceiptJSON != stage.PendingUsageReceiptJSON {
					return ErrPoolStageConflict
				}
				marker := PoolStageAmountOperation{OperationKey: "compensation:" + PoolStageDigest([]byte(approvalDigest+"\x00"+item.RequestID)), BillingReference: item.BillingReference,
					Kind: "platform_compensation", Amount: 0, CreatedAt: common.GetTimestamp()}
				var operations []PoolStageAmountOperation
				if err := tx.Where("billing_reference = ?", item.BillingReference).Find(&operations).Error; err != nil {
					return err
				}
				var debit QuotaDebit
				if err := tx.First(&debit, "id = ? AND user_id = ? AND source_type = ? AND source_key = ?", item.DebitID, item.UserID, "pool_stage", item.BillingReference).Error; err != nil {
					return err
				}
				if debit.PaidQuota != item.PaidQuota || debit.GiftQuota != item.GiftQuota {
					return ErrPoolStageConflict
				}
				reserve, refund, approved := false, false, false
				for _, op := range operations {
					switch {
					case op.Kind == "reserve" && op.OperationKey == item.BillingReference+":reserve" && op.Amount == item.Quota:
						reserve = true
					case op.Kind == "refund" && op.OperationKey == item.BillingReference+":refund" && op.Amount == item.Quota:
						refund = true
					case op.Kind == marker.Kind && op.OperationKey == marker.OperationKey && op.Amount == 0:
						approved = true
					default:
						return ErrPoolStageConflict
					}
				}
				already := request.State == "canceled" && stage.State == "platform_compensated"
				if already {
					if !reserve || !refund || !approved || len(operations) != 3 || debit.RefundedPaidQuota != item.PaidQuota || debit.RefundedGiftQuota != item.GiftQuota {
						return ErrPoolStageConflict
					}
				} else {
					if request.State != expectedRequest || request.Version != item.Version || stage.State != expectedStage || !reserve || len(operations) != 1 || debit.RefundedPaidQuota != 0 || debit.RefundedGiftQuota != 0 {
						return ErrPoolStageConflict
					}
					changed := tx.Model(&PoolStageRequest{}).Where("request_id = ? AND version = ? AND state = ?", item.RequestID, item.Version, expectedRequest).Updates(map[string]any{"version": item.Version + 1, "state": "canceled", "updated_at": common.GetTimestamp()})
					if changed.Error != nil {
						return changed.Error
					}
					if changed.RowsAffected != 1 {
						return ErrPoolStageConflict
					}
					// Serialize the balance snapshots with the same token/user locks as
					// poolAmountTx. A full compensation must actually restore all quota;
					// an expired bucket or concurrent correction rolls back this batch.
					var token Token
					if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&token, "id = ? AND user_id = ?", item.TokenID, item.UserID).Error; err != nil {
						return err
					}
					var before User
					if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&before, item.UserID).Error; err != nil {
						return err
					}
					if int64(before.Quota)+int64(item.Quota) > math.MaxInt32 {
						return ErrPoolStageConflict
					}
					if err := poolAmountTx(tx, &request, &stage, "refund", item.Quota); err != nil {
						return err
					}
					var after User
					if err := tx.First(&after, item.UserID).Error; err != nil {
						return err
					}
					if after.Quota-before.Quota != item.Quota || after.GiftQuota-before.GiftQuota != item.GiftQuota || after.PaidQuota-before.PaidQuota != item.PaidQuota {
						return ErrPoolStageConflict
					}
					if err := tx.Model(&stage).Updates(map[string]any{"state": "platform_compensated", "updated_at": common.GetTimestamp()}).Error; err != nil {
						return err
					}
					if err := tx.Create(&marker).Error; err != nil {
						return err
					}
				}
				results = append(results, PoolCompensationResult{item.RequestID, item.Quota, already, marker.OperationKey})
			}
			if !apply {
				return dryRun
			}
			return nil
		})
	})
	if errors.Is(err, dryRun) {
		return results, nil
	}
	if err != nil {
		return nil, err
	}
	for _, item := range items {
		poolRefreshBillingCaches(item.UserID, item.TokenID)
	}
	return results, nil
}

func poolCompensationDigest(value string) bool {
	if len(value) != 64 {
		return false
	}
	for _, c := range value {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}
