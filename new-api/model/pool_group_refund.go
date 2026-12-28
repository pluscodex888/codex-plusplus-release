package model

import (
	"errors"
	"math"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// PoolGroupRefund binds an operator-reviewed calculation to immutable original
// price/receipt bytes. It never changes a signed receipt or replays a request.
type PoolGroupRefund struct {
	RequestID        string `json:"request_id"`
	UserID           int    `json:"user_id"`
	TokenID          int    `json:"token_id"`
	BillingReference string `json:"billing_reference"`
	ReceiptDigest    string `json:"receipt_digest"`
	PriceDigest      string `json:"price_digest"`
	OriginalQuota    int    `json:"original_quota"`
	CorrectedQuota   int    `json:"corrected_quota"`
	UnroundedQuota   string `json:"unrounded_quota"`
}

type PoolGroupRefundResult struct {
	RequestID      string `json:"request_id"`
	UserID         int    `json:"user_id"`
	RefundQuota    int    `json:"refund_quota"`
	PaidQuota      int    `json:"paid_quota"`
	GiftQuota      int    `json:"gift_quota"`
	AlreadyApplied bool   `json:"already_applied"`
	OperationKey   string `json:"operation_key"`
}

// RefundGPTGroupOneToElevenPercent is a bounded maintenance-only transaction.
// A stable per-stage marker survives changed batch manifests and process loss.
// Original consumption and price snapshots remain immutable; refunds are new
// accounting events with the original paid/gift allocation and expiry.
func RefundGPTGroupOneToElevenPercent(items []PoolGroupRefund, apply bool) ([]PoolGroupRefundResult, error) {
	if len(items) == 0 || len(items) > 128 {
		return nil, ErrPoolStageConflict
	}
	seen := map[string]bool{}
	for _, v := range items {
		q, err := decimal.NewFromString(v.UnroundedQuota)
		corrected := q.Mul(decimal.RequireFromString("0.11")).Round(0).IntPart()
		if corrected < 1 {
			corrected = 1
		}
		if err != nil || q.IsNegative() || v.OriginalQuota <= v.CorrectedQuota || v.CorrectedQuota <= 0 || v.OriginalQuota > math.MaxInt32 || q.Round(0).IntPart() != int64(v.OriginalQuota) || corrected != int64(v.CorrectedQuota) || v.UserID <= 0 || v.TokenID <= 0 || len(v.ReceiptDigest) != 64 || len(v.PriceDigest) != 64 || seen[v.BillingReference] {
			return nil, ErrPoolStageConflict
		}
		seen[v.BillingReference] = true
	}
	dry := errors.New("group_refund_dry_run")
	var results []PoolGroupRefundResult
	err := withDatabaseWriteRetry(func() error {
		results = nil
		return DB.Transaction(func(tx *gorm.DB) error {
			for _, v := range items {
				var request PoolStageRequest
				if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&request, "request_id = ?", v.RequestID).Error; err != nil {
					return err
				}
				var stage PoolBillingStage
				if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&stage, "billing_reference = ?", v.BillingReference).Error; err != nil {
					return err
				}
				var frozen struct {
					Mode      string                                                `json:"mode"`
					PriceData struct{ GroupRatioInfo struct{ GroupRatio float64 } } `json:"price_data"`
				}
				if request.UserID != v.UserID || request.TokenID != v.TokenID || request.State != "settled" || stage.RequestID != v.RequestID || stage.State != "settled" || stage.ActualPool != "virtual" || !strings.HasPrefix(stage.BillingModel, "gpt-") || stage.FundingSource != "wallet" || stage.SubscriptionID != 0 || stage.UsagePending || stage.ActualQuota != v.OriginalQuota || stage.ReceiptDigest != v.ReceiptDigest || PoolStageDigest([]byte(stage.ReceiptJSON)) != v.ReceiptDigest || PoolStageDigest([]byte(stage.PriceSnapshotJSON)) != v.PriceDigest || common.UnmarshalJsonStr(stage.PriceSnapshotJSON, &frozen) != nil || frozen.Mode != "text_tokens" || frozen.PriceData.GroupRatioInfo.GroupRatio != 1 {
					return ErrPoolStageConflict
				}
				amount := v.OriginalQuota - v.CorrectedQuota
				key := "gpt-group-011-20261028:" + PoolStageDigest([]byte(v.BillingReference))
				var marker PoolStageAmountOperation
				e := tx.First(&marker, "operation_key = ?", key).Error
				already := e == nil
				if e != nil && !errors.Is(e, gorm.ErrRecordNotFound) {
					return e
				}
				if already && (marker.BillingReference != v.BillingReference || marker.Kind != "gpt_group_011_refund" || marker.Amount != amount) {
					return ErrPoolStageConflict
				}
				var token Token
				if err := tx.Unscoped().Clauses(clause.Locking{Strength: "UPDATE"}).First(&token, "id = ? AND user_id = ?", v.TokenID, v.UserID).Error; err != nil {
					return err
				}
				var before User
				if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&before, v.UserID).Error; err != nil {
					return err
				}
				var debits []QuotaDebit
				if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("user_id = ? AND source_type = ? AND source_key = ?", v.UserID, "pool_stage", v.BillingReference).Order("id ASC").Find(&debits).Error; err != nil {
					return err
				}
				ids := []int{}
				net := 0
				for _, d := range debits {
					ids = append(ids, d.Id)
					net += d.PaidQuota + d.GiftQuota - d.RefundedPaidQuota - d.RefundedGiftQuota
				}
				want := v.OriginalQuota
				if already {
					want = v.CorrectedQuota
				}
				if len(ids) == 0 || net != want {
					return ErrPoolStageConflict
				}
				result := PoolGroupRefundResult{RequestID: v.RequestID, UserID: v.UserID, RefundQuota: amount, AlreadyApplied: already, OperationKey: key}
				if !already {
					if token.UsedQuota < amount || int64(token.RemainQuota)+int64(amount) > math.MaxInt32 || int64(before.Quota)+int64(amount) > math.MaxInt32 {
						return ErrPoolStageConflict
					}
					restored, err := refundQuotaDebitsTx(tx, v.UserID, amount, ids)
					if err != nil {
						return err
					}
					if restored != amount {
						return ErrPoolStageConflict
					}
					var after User
					if err := tx.First(&after, v.UserID).Error; err != nil {
						return err
					}
					result.PaidQuota = after.PaidQuota - before.PaidQuota
					result.GiftQuota = after.GiftQuota - before.GiftQuota
					if after.Quota-before.Quota != amount || result.PaidQuota < 0 || result.GiftQuota < 0 || result.PaidQuota+result.GiftQuota != amount {
						return ErrPoolStageConflict
					}
					if err := tx.Unscoped().Model(&token).Updates(map[string]any{"remain_quota": gorm.Expr("remain_quota + ?", amount), "used_quota": gorm.Expr("used_quota - ?", amount)}).Error; err != nil {
						return err
					}
					marker = PoolStageAmountOperation{OperationKey: key, BillingReference: v.BillingReference, Kind: "gpt_group_011_refund", Amount: amount, CreatedAt: common.GetTimestamp()}
					if err := tx.Create(&marker).Error; err != nil {
						return err
					}
				}
				results = append(results, result)
			}
			if !apply {
				return dry
			}
			return nil
		})
	})
	if errors.Is(err, dry) {
		return results, nil
	}
	if err != nil {
		return nil, err
	}
	for _, v := range items {
		poolRefreshBillingCaches(v.UserID, v.TokenID)
	}
	return results, nil
}
