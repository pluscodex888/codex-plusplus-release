package model

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var ErrPoolStageConflict = errors.New("pool_stage_conflict")
var ErrPoolStageInactive = errors.New("pool_request_not_active")
var ErrPoolStageUnavailable = errors.New("pool_stage_funding_unavailable")

// PoolStageRequest is created only from the already-authenticated relay request.
// It contains no credential or raw prompt. Durable identity is never supplied by
// a standalone CPA proposal. A per-request SQL CAS serializes callbacks, relay
// cleanup and reconciliation across instances without a global process lock.
type PoolStageRequest struct {
	RequestID         string `gorm:"type:varchar(64);primaryKey"`
	RequestDigest     string `gorm:"type:varchar(64);not null"`
	OriginalDigest    string `gorm:"type:varchar(64);not null"`
	RequestNonce      string `gorm:"type:varchar(128);not null"`
	PlanRevision      string `gorm:"type:varchar(128);not null"`
	RequestedPool     string `gorm:"type:varchar(16);not null"`
	RequestedProvider string `gorm:"type:varchar(64)"`
	RequestedModel    string `gorm:"type:varchar(512);not null"`
	UserID            int    `gorm:"index;not null"`
	TokenID           int    `gorm:"index;not null"`
	AllowCrossPool    bool
	BillingPreference string `gorm:"type:varchar(32);not null"`
	AuthorizationJSON string `gorm:"type:text;not null"`
	State             string `gorm:"type:varchar(32);index;not null"`
	CurrentStage      int
	Version           int64
	ExpiresAt         int64 `gorm:"index;not null"`
	UpdatedAt         int64 `gorm:"index"`
}

type PoolBillingStage struct {
	BillingReference          string `gorm:"type:varchar(64);primaryKey"`
	RequestID                 string `gorm:"type:varchar(64);index;not null"`
	StageIndex                int
	Nonce                     string `gorm:"type:varchar(128);not null"`
	ProposalDigest            string `gorm:"type:varchar(64);not null"`
	ActualPool                string `gorm:"type:varchar(16);not null"`
	ProviderID                string `gorm:"type:varchar(128);not null"`
	ActualModel               string `gorm:"type:varchar(512);not null"`
	UpstreamModel             string `gorm:"type:varchar(512);not null"`
	BillingModel              string `gorm:"type:varchar(512);not null"`
	PriceRevision             string `gorm:"type:varchar(128);not null"`
	PriceSnapshotJSON         string `gorm:"type:text;not null"`
	State                     string `gorm:"type:varchar(32);index;index:idx_pool_fallback_log,priority:1;not null"`
	FallbackLogRecorded       bool   `gorm:"not null;default:false;index:idx_pool_fallback_log,priority:2"`
	FundingSource             string `gorm:"type:varchar(32);not null"`
	SubscriptionID            int
	ReservedQuota             int
	ActualQuota               int
	ReceiptDigest             string `gorm:"type:varchar(64)"`
	ReceiptJSON               string `gorm:"type:text"`
	UsageDigest               string `gorm:"type:varchar(64)"`
	UsagePending              bool   `gorm:"not null;default:false"`
	PendingUsageReceiptDigest string `gorm:"type:varchar(64)"`
	PendingUsageReceiptJSON   string `gorm:"type:text"`
	CorrectedFromDigest       string `gorm:"type:varchar(64)"`
	CorrectionDigest          string `gorm:"type:varchar(64)"`
	CorrectionJSON            string `gorm:"type:text"`
	CorrectionEvidenceDigest  string `gorm:"type:varchar(64)"`
	OutputCommitted           bool
	UpdatedAt                 int64
}

func (s PoolBillingStage) HasBillableReceipt() bool {
	return s.State == "receipt_success" || s.OutputCommitted && (s.State == "receipt_failure" || s.State == "receipt_canceled")
}

// PoolStageAmountOperation is committed in the SAME transaction as every wallet,
// subscription and token change. Pending SQL transactions roll back together;
// durable request/stage rows remain queryable after a process disappears.
type PoolStageAmountOperation struct {
	OperationKey     string `gorm:"type:varchar(128);primaryKey"`
	BillingReference string `gorm:"type:varchar(64);index;not null"`
	Kind             string `gorm:"type:varchar(32);not null"`
	Amount           int
	CreatedAt        int64
}

func PoolStageBillingReference(requestID, revision string, stage int) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("pool-stage-v1\x00%s\x00%s\x00%d", requestID, revision, stage)))
	return "pool:" + hex.EncodeToString(sum[:29])
}

func RegisterPoolStageRequest(value PoolStageRequest) error {
	if value.RequestID == "" || len(value.RequestID) > 64 || len(value.RequestDigest) != 64 || len(value.OriginalDigest) != 64 || value.RequestNonce == "" ||
		value.PlanRevision == "" || value.RequestedModel == "" || value.UserID <= 0 || value.TokenID <= 0 || value.ExpiresAt <= common.GetTimestamp() || value.AuthorizationJSON == "" {
		return ErrPoolStageConflict
	}
	if value.RequestedPool != "owned" && value.RequestedPool != "virtual" {
		return ErrPoolStageConflict
	}
	switch value.BillingPreference {
	case "wallet_only", "wallet_first", "subscription_only", "subscription_first":
	default:
		return ErrPoolStageConflict
	}
	value.State, value.CurrentStage, value.Version, value.UpdatedAt = "active", -1, 1, common.GetTimestamp()
	return withDatabaseWriteRetry(func() error {
		return DB.Transaction(func(tx *gorm.DB) error {
			var existing PoolStageRequest
			err := tx.First(&existing, "request_id = ?", value.RequestID).Error
			if err == nil {
				existing.State, existing.CurrentStage, existing.Version, existing.UpdatedAt = value.State, value.CurrentStage, value.Version, value.UpdatedAt
				if existing != value {
					return ErrPoolStageConflict
				}
				return nil
			}
			if !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
			return tx.Create(&value).Error
		})
	})
}

func GetPoolStageRequest(requestID string) (PoolStageRequest, error) {
	var value PoolStageRequest
	err := DB.First(&value, "request_id = ?", requestID).Error
	return value, err
}

func GetPoolBillingStage(requestID string, stage int) (PoolBillingStage, error) {
	var value PoolBillingStage
	err := DB.First(&value, "request_id = ? AND stage_index = ?", requestID, stage).Error
	return value, err
}

func poolRequestTx(tx *gorm.DB, requestID string) (*PoolStageRequest, error) {
	request, err := poolRequestForUpdateTx(tx, requestID)
	if err != nil {
		return nil, err
	}
	return advancePoolRequestTx(tx, request)
}

func poolRequestForUpdateTx(tx *gorm.DB, requestID string) (*PoolStageRequest, error) {
	var request PoolStageRequest
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&request, "request_id = ?", requestID).Error; err != nil {
		return nil, err
	}
	return &request, nil
}

func advancePoolRequestTx(tx *gorm.DB, request *PoolStageRequest) (*PoolStageRequest, error) {
	changed := tx.Model(&PoolStageRequest{}).Where("request_id = ? AND version = ?", request.RequestID, request.Version).
		Updates(map[string]any{"version": request.Version + 1, "updated_at": common.GetTimestamp()})
	if changed.Error != nil {
		return nil, changed.Error
	}
	if changed.RowsAffected != 1 {
		return nil, ErrPoolStageConflict
	}
	request.Version++
	return request, nil
}

// ReservePoolBillingStage never begins a next generation until the preceding
// failed uncommitted generation has been fully returned in this transaction.
// The caller supplies a server-derived frozen price/permission snapshot.
func ReservePoolBillingStage(value PoolBillingStage) (PoolBillingStage, error) {
	if value.StageIndex < 0 || value.StageIndex > 16 || value.ReservedQuota < 0 || value.ReservedQuota > math.MaxInt32 ||
		value.Nonce == "" || len(value.ProposalDigest) != 64 || value.PriceSnapshotJSON == "" || value.PriceRevision == "" ||
		value.ProviderID == "" || value.ActualModel == "" || value.UpstreamModel == "" || value.BillingModel == "" {
		return PoolBillingStage{}, ErrPoolStageConflict
	}
	var result PoolBillingStage
	var userID, tokenID int
	err := withDatabaseWriteRetry(func() error {
		return timedPoolStageTransaction(value.RequestID, "reserve", func(tx *gorm.DB) error {
			request, err := poolRequestTx(tx, value.RequestID)
			if err != nil {
				return err
			}
			if request.State != "active" || request.ExpiresAt <= common.GetTimestamp() {
				return ErrPoolStageInactive
			}
			userID, tokenID = request.UserID, request.TokenID
			reference := PoolStageBillingReference(request.RequestID, request.PlanRevision, value.StageIndex)
			if value.BillingReference != reference {
				return ErrPoolStageConflict
			}
			var existing PoolBillingStage
			err = tx.First(&existing, "billing_reference = ?", reference).Error
			if err == nil {
				if existing.ProposalDigest != value.ProposalDigest || existing.Nonce != value.Nonce || existing.ReservedQuota != value.ReservedQuota ||
					existing.PriceSnapshotJSON != value.PriceSnapshotJSON || existing.ProviderID != value.ProviderID || existing.BillingModel != value.BillingModel ||
					existing.ActualModel != value.ActualModel || existing.UpstreamModel != value.UpstreamModel || existing.ActualPool != value.ActualPool || existing.PriceRevision != value.PriceRevision {
					return ErrPoolStageConflict
				}
				if request.CurrentStage != value.StageIndex || existing.State != "reserved" {
					return ErrPoolStageInactive
				}
				result = existing
				return nil
			}
			if !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
			// Indices identify immutable plan positions. Health/admission skips
			// legitimately leave gaps, but no completed position can be replayed.
			if value.StageIndex <= request.CurrentStage {
				return ErrPoolStageConflict
			}
			if value.ActualPool == "owned" {
				if request.RequestedPool != "owned" || value.ProviderID != request.RequestedProvider || value.ActualModel != request.RequestedModel {
					return ErrPoolStageConflict
				}
			} else if value.ActualPool != "virtual" || (request.RequestedPool == "owned" && !request.AllowCrossPool) {
				return ErrPoolStageConflict
			}
			if request.CurrentStage >= 0 {
				var previous PoolBillingStage
				if err := tx.First(&previous, "billing_reference = ?", PoolStageBillingReference(request.RequestID, request.PlanRevision, request.CurrentStage)).Error; err != nil {
					return err
				}
				if previous.State != "receipt_failure" || previous.OutputCommitted {
					return ErrPoolStageConflict
				}
				if err := poolAmountTx(tx, request, &previous, "refund", previous.ReservedQuota); err != nil {
					return err
				}
				if err := tx.Model(&previous).Updates(map[string]any{"state": "refunded", "updated_at": common.GetTimestamp()}).Error; err != nil {
					return err
				}
			}
			value.State, value.UpdatedAt = "reserved", common.GetTimestamp()
			if err := poolSelectFundingTx(tx, request, &value); err != nil {
				return err
			}
			if err := poolAmountTx(tx, request, &value, "reserve", value.ReservedQuota); err != nil {
				return err
			}
			if err := tx.Create(&value).Error; err != nil {
				return err
			}
			if err := tx.Model(request).Update("current_stage", value.StageIndex).Error; err != nil {
				return err
			}
			result = value
			return nil
		})
	})
	if err == nil {
		poolRefreshBillingCaches(userID, tokenID)
	}
	return result, err
}

func poolSelectFundingTx(tx *gorm.DB, request *PoolStageRequest, stage *PoolBillingStage) error {
	stage.FundingSource = "wallet"
	if stage.ReservedQuota == 0 {
		return nil
	}
	var user User
	if err := tx.First(&user, "id = ?", request.UserID).Error; err != nil {
		return err
	}
	if user.Status != common.UserStatusEnabled {
		return ErrPoolStageUnavailable
	}
	pref := request.BillingPreference
	if pref == "wallet_only" || (pref == "wallet_first" && user.Quota >= stage.ReservedQuota) {
		return nil
	}
	var subscriptions []UserSubscription
	now := GetDBTimestampTx(tx)
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("user_id = ? AND status = ? AND end_time > ?", request.UserID, "active", now).Order("end_time ASC, id ASC").Find(&subscriptions).Error; err != nil {
		return err
	}
	overflow := true
	for i := range subscriptions {
		sub := &subscriptions[i]
		overflow = overflow && sub.AllowWalletOverflow
		plan, err := getSubscriptionPlanByIdTx(tx, sub.PlanId)
		if err != nil {
			return err
		}
		if err = maybeResetUserSubscriptionWithPlanTx(tx, sub, plan, now); err != nil {
			return err
		}
		if sub.AmountTotal > 0 && sub.AmountTotal-sub.AmountUsed < int64(stage.ReservedQuota) {
			continue
		}
		stage.FundingSource, stage.SubscriptionID = "subscription", sub.Id
		return nil
	}
	if pref == "subscription_only" || (pref == "subscription_first" && len(subscriptions) > 0 && !overflow) {
		return ErrPoolStageUnavailable
	}
	return nil
}

// All amount-bearing substeps and the operation marker share one transaction.
// This includes token balance, which the legacy non-pool path adjusts separately.
func poolAmountTx(tx *gorm.DB, request *PoolStageRequest, stage *PoolBillingStage, kind string, amount int) error {
	if amount < 0 || amount > math.MaxInt32 {
		return ErrPoolStageConflict
	}
	op := PoolStageAmountOperation{OperationKey: stage.BillingReference + ":" + kind, BillingReference: stage.BillingReference, Kind: kind, Amount: amount, CreatedAt: common.GetTimestamp()}
	var prior PoolStageAmountOperation
	err := tx.First(&prior, "operation_key = ?", op.OperationKey).Error
	if err == nil {
		if prior.Amount != amount {
			return ErrPoolStageConflict
		}
		return nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	delta := -amount
	returning := kind == "refund" || kind == "settle_return"
	if returning {
		delta = amount
	}
	// A deleted token cannot authorize new work, but it must not strand an
	// existing reservation. Return only its original funding through the same
	// receipt/operation ledger; never recreate the token or clear its deletion.
	tokenLookup := tx.Clauses(clause.Locking{Strength: "UPDATE"})
	if returning {
		tokenLookup = tokenLookup.Unscoped()
	}
	var token Token
	err = tokenLookup.First(&token, "id = ?", request.TokenID).Error
	if err != nil && (!returning || !errors.Is(err, gorm.ErrRecordNotFound)) {
		return err
	}
	tokenPresent := err == nil
	if tokenPresent && token.UserId != request.UserID {
		return ErrPoolStageConflict
	}
	if delta < 0 && (token.Status != common.TokenStatusEnabled || (token.ExpiredTime != -1 && token.ExpiredTime < common.GetTimestamp()) || (!token.UnlimitedQuota && token.RemainQuota < -delta)) {
		return ErrPoolStageUnavailable
	}
	if stage.FundingSource == "subscription" {
		if err := postConsumeUserSubscriptionDeltaTx(tx, stage.SubscriptionID, int64(-delta)); err != nil {
			return err
		}
		if kind == "reserve" {
			if err := tx.Create(&SubscriptionPreConsumeRecord{RequestId: stage.BillingReference, UserId: request.UserID, UserSubscriptionId: stage.SubscriptionID, PreConsumed: int64(amount), Status: "consumed"}).Error; err != nil {
				return err
			}
		}
		if kind == "refund" {
			if err := tx.Model(&SubscriptionPreConsumeRecord{}).Where("request_id = ?", stage.BillingReference).Update("status", "refunded").Error; err != nil {
				return err
			}
		}
	} else if stage.FundingSource == "wallet" {
		if delta < 0 {
			if _, err := debitUserQuotaTxWithOperation(tx, request.UserID, amount, "pool_stage", stage.BillingReference, op.OperationKey); err != nil {
				return err
			}
		}
		if delta > 0 {
			var ids []int
			if err := tx.Model(&QuotaDebit{}).Where("user_id = ? AND source_key = ?", request.UserID, stage.BillingReference).Order("id ASC").Pluck("id", &ids).Error; err != nil {
				return err
			}
			if len(ids) == 0 {
				return ErrPoolStageConflict
			}
			if _, err := refundQuotaDebitsTx(tx, request.UserID, amount, ids); err != nil {
				return err
			}
		}
	} else {
		return ErrPoolStageConflict
	}
	if amount > 0 && tokenPresent {
		if int64(token.RemainQuota)+int64(delta) > math.MaxInt32 || int64(token.UsedQuota)-int64(delta) > math.MaxInt32 || int64(token.UsedQuota)-int64(delta) < 0 {
			return ErrPoolStageConflict
		}
		tokenUpdate := tx.Model(&token)
		if returning {
			tokenUpdate = tokenUpdate.Unscoped()
		}
		changed := tokenUpdate.Updates(map[string]any{"remain_quota": gorm.Expr("remain_quota + ?", delta), "used_quota": gorm.Expr("used_quota - ?", delta), "accessed_time": common.GetTimestamp()})
		if changed.Error != nil {
			return changed.Error
		}
		if changed.RowsAffected != 1 {
			return ErrPoolStageConflict
		}
	}
	return tx.Create(&op).Error
}

// RecordPoolStageReceipt stores signed terminal evidence only. The relay's
// usage settlement remains separate and must match this receipt's digest.
func RecordPoolStageReceipt(requestID string, stageIndex int, nonce, outcome, receiptDigest, usageDigest string, committed bool, receiptJSON ...string) error {
	if len(receiptDigest) != 64 || (usageDigest != "" && len(usageDigest) != 64) || nonce == "" {
		return ErrPoolStageConflict
	}
	state := "receipt_failure"
	rawReceipt := ""
	if len(receiptJSON) > 1 {
		return ErrPoolStageConflict
	}
	if len(receiptJSON) == 1 {
		rawReceipt = receiptJSON[0]
		if len(rawReceipt) > 16384 {
			return ErrPoolStageConflict
		}
	}
	switch outcome {
	case "success":
		state = "receipt_success"
	case "failure":
		if committed {
			return ErrPoolStageConflict
		}
	case "late_failure":
		if !committed {
			return ErrPoolStageConflict
		}
	case "canceled":
		state = "receipt_canceled"
	default:
		return ErrPoolStageConflict
	}
	// A successful or committed terminal response must carry the exact usage
	// digest that the settlement worker will later verify.  Accepting a
	// committed cancellation without it would leave a billable stage in
	// settlement_pending forever and would make recovery dependent on guessing
	// usage.  Non-committed failures/cancellations intentionally remain
	// zero-usage and are refunded immediately.
	if (outcome == "success" || committed) && usageDigest == "" {
		return ErrPoolStageConflict
	}
	var userID, tokenID int
	refreshBalances := false
	err := withDatabaseWriteRetry(func() error {
		refreshBalances = false
		return timedPoolStageTransaction(requestID, "receipt", func(tx *gorm.DB) error {
			request, err := poolRequestForUpdateTx(tx, requestID)
			if err != nil {
				return err
			}
			userID, tokenID = request.UserID, request.TokenID
			var stage PoolBillingStage
			if err = tx.First(&stage, "billing_reference = ?", PoolStageBillingReference(requestID, request.PlanRevision, stageIndex)).Error; err != nil {
				return err
			}
			if stage.Nonce != nonce {
				return ErrPoolStageConflict
			}
			if stage.ReceiptDigest != "" {
				if stage.ReceiptDigest != receiptDigest || stage.UsageDigest != usageDigest || stage.OutputCommitted != committed {
					return ErrPoolStageConflict
				}
				return nil
			}
			if (request.State != "active" && request.State != "receipt_pending") || request.CurrentStage != stageIndex || stage.State != "reserved" {
				return ErrPoolStageInactive
			}
			// Exact receipt redelivery is read-only. Only new evidence advances
			// the request CAS; retries must not create another durable write.
			if _, err = advancePoolRequestTx(tx, request); err != nil {
				return err
			}
			if err = tx.Model(&stage).Updates(map[string]any{"state": state, "receipt_digest": receiptDigest, "receipt_json": rawReceipt, "usage_digest": usageDigest, "output_committed": committed, "updated_at": common.GetTimestamp()}).Error; err != nil {
				return err
			}
			if request.State == "receipt_pending" || outcome == "canceled" {
				if committed || state == "receipt_success" {
					return tx.Model(request).Update("state", "settlement_pending").Error
				}
				if err = poolAmountTx(tx, request, &stage, "refund", stage.ReservedQuota); err != nil {
					return err
				}
				refreshBalances = true
				if err = tx.Model(&stage).Update("state", "refunded").Error; err != nil {
					return err
				}
				return tx.Model(request).Update("state", "canceled").Error
			}
			return nil
		})
	})
	// Recording evidence alone does not change wallet/token balances. Avoid
	// extra SQL reads and invalidating hot caches on every successful receipt.
	if err == nil && refreshBalances {
		poolRefreshBillingCaches(userID, tokenID)
	}
	return err
}

// RecordPoolStageReceiptPendingUsage preserves a verified billable terminal
// whose actual usage is not yet available. This grants neither a charge nor a
// refund nor a new generation. The initial evidence survives later enrichment.
func RecordPoolStageReceiptPendingUsage(requestID string, stageIndex int, nonce, outcome, receiptDigest, usageDigest string, committed bool, receiptJSON string) error {
	if nonce == "" || len(receiptJSON) == 0 || len(receiptJSON) > 16384 || PoolStageDigest([]byte(receiptJSON)) != receiptDigest || (usageDigest != "" && len(usageDigest) != 64) {
		return ErrPoolStageConflict
	}
	state := "receipt_success"
	switch outcome {
	case "success":
	case "late_failure":
		if !committed {
			return ErrPoolStageConflict
		}
		state = "receipt_failure"
	case "canceled":
		if !committed {
			return ErrPoolStageConflict
		}
		state = "receipt_canceled"
	default:
		return ErrPoolStageConflict
	}
	return withDatabaseWriteRetry(func() error {
		return DB.Transaction(func(tx *gorm.DB) error {
			request, err := poolRequestTx(tx, requestID)
			if err != nil {
				return err
			}
			var stage PoolBillingStage
			if err = tx.First(&stage, "billing_reference = ?", PoolStageBillingReference(requestID, request.PlanRevision, stageIndex)).Error; err != nil {
				return err
			}
			if stage.Nonce != nonce {
				return ErrPoolStageConflict
			}
			if stage.ReceiptDigest != "" {
				if stage.PendingUsageReceiptDigest == receiptDigest && stage.PendingUsageReceiptJSON == receiptJSON && stage.OutputCommitted == committed {
					return nil
				}
				return ErrPoolStageConflict
			}
			if (request.State != "active" && request.State != "receipt_pending") || request.CurrentStage != stageIndex || stage.State != "reserved" {
				return ErrPoolStageInactive
			}
			if err = tx.Model(&stage).Updates(map[string]any{"state": state, "receipt_digest": receiptDigest, "receipt_json": receiptJSON, "usage_digest": usageDigest, "usage_pending": true, "pending_usage_receipt_digest": receiptDigest, "pending_usage_receipt_json": receiptJSON, "output_committed": committed, "updated_at": common.GetTimestamp()}).Error; err != nil {
				return err
			}
			return tx.Model(request).Update("state", "settlement_pending").Error
		})
	})
}

// CompletePoolStageReceiptUsage is only called after the service verifies a new
// signed receipt with identical terminal identity and real, priced usage. The
// pending receipt CAS fences competing corrections; its original bytes remain.
func CompletePoolStageReceiptUsage(requestID string, stageIndex int, nonce, expectedReceiptDigest, receiptDigest, usageDigest, receiptJSON string) error {
	if nonce == "" || len(expectedReceiptDigest) != 64 || len(usageDigest) != 64 || len(receiptJSON) == 0 || len(receiptJSON) > 16384 || PoolStageDigest([]byte(receiptJSON)) != receiptDigest {
		return ErrPoolStageConflict
	}
	return withDatabaseWriteRetry(func() error {
		return DB.Transaction(func(tx *gorm.DB) error {
			request, err := poolRequestTx(tx, requestID)
			if err != nil {
				return err
			}
			var stage PoolBillingStage
			if err = tx.First(&stage, "billing_reference = ?", PoolStageBillingReference(requestID, request.PlanRevision, stageIndex)).Error; err != nil {
				return err
			}
			if stage.Nonce != nonce || stage.PendingUsageReceiptDigest != expectedReceiptDigest {
				return ErrPoolStageConflict
			}
			if !stage.UsagePending {
				if stage.ReceiptDigest == receiptDigest && stage.UsageDigest == usageDigest && stage.ReceiptJSON == receiptJSON {
					return nil
				}
				return ErrPoolStageConflict
			}
			if stage.ReceiptDigest != expectedReceiptDigest || request.State != "settlement_pending" || request.CurrentStage != stageIndex || !stage.HasBillableReceipt() {
				return ErrPoolStageInactive
			}
			return tx.Model(&stage).Updates(map[string]any{"usage_pending": false, "receipt_digest": receiptDigest, "receipt_json": receiptJSON, "usage_digest": usageDigest, "updated_at": common.GetTimestamp()}).Error
		})
	})
}

// CorrectUncommittedPoolStageReceipt accepts only an authenticated correction
// of the exact pending billable receipt. The original signed bytes remain in
// PendingUsageReceiptJSON; the correction is an independent immutable record.
func CorrectUncommittedPoolStageReceipt(requestID string, stageIndex int, nonce, expectedReceiptDigest, correctionDigest, evidenceDigest, correctionJSON string) error {
	if nonce == "" || len(expectedReceiptDigest) != 64 || len(correctionDigest) != 64 || len(evidenceDigest) != 64 || len(correctionJSON) == 0 || len(correctionJSON) > 16384 || PoolStageDigest([]byte(correctionJSON)) != correctionDigest {
		return ErrPoolStageConflict
	}
	var userID, tokenID int
	err := withDatabaseWriteRetry(func() error {
		return DB.Transaction(func(tx *gorm.DB) error {
			request, err := poolRequestTx(tx, requestID)
			if err != nil {
				return err
			}
			var stage PoolBillingStage
			if err = tx.First(&stage, "billing_reference = ?", PoolStageBillingReference(requestID, request.PlanRevision, stageIndex)).Error; err != nil {
				return err
			}
			if stage.Nonce != nonce || stage.PendingUsageReceiptDigest != expectedReceiptDigest {
				return ErrPoolStageConflict
			}
			if stage.CorrectionDigest != "" {
				if stage.CorrectedFromDigest == expectedReceiptDigest && stage.CorrectionDigest == correctionDigest && stage.CorrectionEvidenceDigest == evidenceDigest && stage.CorrectionJSON == correctionJSON {
					return nil
				}
				return ErrPoolStageConflict
			}
			if !stage.UsagePending || !stage.OutputCommitted || stage.ReceiptDigest != expectedReceiptDigest || stage.PendingUsageReceiptJSON == "" || PoolStageDigest([]byte(stage.PendingUsageReceiptJSON)) != expectedReceiptDigest || request.State != "settlement_pending" || request.CurrentStage != stageIndex {
				return ErrPoolStageInactive
			}
			if stage.State != "receipt_failure" && stage.State != "receipt_canceled" {
				return ErrPoolStageConflict
			}
			userID, tokenID = request.UserID, request.TokenID
			if err = poolAmountTx(tx, request, &stage, "refund", stage.ReservedQuota); err != nil {
				return err
			}
			if err = tx.Model(&stage).Updates(map[string]any{"state": "refunded", "receipt_digest": correctionDigest, "receipt_json": correctionJSON, "usage_digest": "", "usage_pending": false, "output_committed": false, "corrected_from_digest": expectedReceiptDigest, "correction_digest": correctionDigest, "correction_json": correctionJSON, "correction_evidence_digest": evidenceDigest, "updated_at": common.GetTimestamp()}).Error; err != nil {
				return err
			}
			return tx.Model(request).Update("state", "canceled").Error
		})
	})
	if err == nil {
		poolRefreshBillingCaches(userID, tokenID)
	}
	return err
}

func SettlePoolBillingStage(requestID string, stageIndex int, nonce, usageDigest string, actualQuota int) error {
	if actualQuota < 0 || actualQuota > math.MaxInt32 || len(usageDigest) != 64 {
		return ErrPoolStageConflict
	}
	var userID, tokenID int
	settledNow := false
	err := withDatabaseWriteRetry(func() error {
		settledNow = false
		return timedPoolStageTransaction(requestID, "settle", func(tx *gorm.DB) error {
			request, err := poolRequestForUpdateTx(tx, requestID)
			if err != nil {
				return err
			}
			userID, tokenID = request.UserID, request.TokenID
			var stage PoolBillingStage
			if err = tx.First(&stage, "billing_reference = ?", PoolStageBillingReference(requestID, request.PlanRevision, stageIndex)).Error; err != nil {
				return err
			}
			if stage.Nonce != nonce || stage.UsageDigest != usageDigest || stage.UsagePending {
				return ErrPoolStageConflict
			}
			if stage.State == "settled" {
				if stage.ActualQuota != actualQuota {
					return ErrPoolStageConflict
				}
				return nil
			}
			if request.CurrentStage != stageIndex || !stage.HasBillableReceipt() || (request.State != "active" && request.State != "settlement_pending") {
				return ErrPoolStageInactive
			}
			// State and CAS version advance in one statement within the same
			// locked transaction as the money and operation marker.
			changed := tx.Model(request).Where("version = ?", request.Version).
				Updates(map[string]any{"state": "settled", "version": request.Version + 1, "updated_at": common.GetTimestamp()})
			if changed.Error != nil {
				return changed.Error
			}
			if changed.RowsAffected != 1 {
				return ErrPoolStageConflict
			}
			kind, delta := "settle_charge", actualQuota-stage.ReservedQuota
			if delta < 0 {
				kind, delta = "settle_return", -delta
			}
			if err = poolAmountTx(tx, request, &stage, kind, delta); err != nil {
				return err
			}
			if err = tx.Model(&stage).Updates(map[string]any{"state": "settled", "actual_quota": actualQuota, "updated_at": common.GetTimestamp()}).Error; err != nil {
				return err
			}
			settledNow = true
			return nil
		})
	})
	if err == nil && settledNow {
		poolRefreshBillingCaches(userID, tokenID)
	}
	return err
}

// CancelPoolStageRequest is the sole pool relay-defer cleanup path. Committed
// output or successful receipt is kept pending, never blindly refunded. A later
// reconciler can settle from the durable receipt even after the request exits.
func CancelPoolStageRequest(requestID string) error {
	var userID, tokenID int
	refreshBalances := false
	err := withDatabaseWriteRetry(func() error {
		refreshBalances = false
		return timedPoolStageTransaction(requestID, "cleanup", func(tx *gorm.DB) error {
			request, err := poolRequestForUpdateTx(tx, requestID)
			if err != nil {
				return err
			}
			userID, tokenID = request.UserID, request.TokenID
			if request.State == "settled" || request.State == "canceled" || request.State == "settlement_pending" {
				return nil
			}
			if request.CurrentStage >= 0 {
				var stage PoolBillingStage
				if err = tx.First(&stage, "billing_reference = ?", PoolStageBillingReference(requestID, request.PlanRevision, request.CurrentStage)).Error; err != nil {
					return err
				}
				if request.State == "receipt_pending" && stage.State == "reserved" && !stage.OutputCommitted {
					return nil // Repeated cleanup cannot create new terminal evidence.
				}
				if _, err = advancePoolRequestTx(tx, request); err != nil {
					return err
				}
				if stage.OutputCommitted || stage.State == "receipt_success" {
					return tx.Model(request).Update("state", "settlement_pending").Error
				}
				// No receipt means we cannot prove that no model output or charge happened.
				// Keep this durable pending record; do not grant a new stage or guess zero.
				if stage.State == "reserved" {
					return tx.Model(request).Update("state", "receipt_pending").Error
				}
				if stage.State == "receipt_failure" {
					if err = poolAmountTx(tx, request, &stage, "refund", stage.ReservedQuota); err != nil {
						return err
					}
					refreshBalances = true
					if err = tx.Model(&stage).Update("state", "refunded").Error; err != nil {
						return err
					}
				}
			} else if _, err = advancePoolRequestTx(tx, request); err != nil {
				return err
			}
			return tx.Model(request).Update("state", "canceled").Error
		})
	})
	if err == nil && refreshBalances {
		poolRefreshBillingCaches(userID, tokenID)
	}
	return err
}

func poolRefreshBillingCaches(userID, tokenID int) {
	if !common.RedisEnabled {
		return // No cache exists to refresh; do not spend another SQL round trip.
	}
	if userID > 0 {
		refreshUserQuotaCache(userID)
	}
	if common.RedisEnabled && tokenID > 0 {
		var token Token
		if DB.First(&token, "id = ?", tokenID).Error == nil {
			if err := cacheDeleteToken(token.Key); err != nil {
				common.SysLog("pool stage token cache invalidation failed")
			}
		}
	}
}

// ListPendingPoolStageRequests is bounded and read-only; there is no autonomous
// replay of model generation. Recovery acts on the recorded minimum stage only.
func ListPendingPoolStageRequests(now time.Time, limit int) ([]PoolStageRequest, error) {
	if limit < 1 || limit > 256 {
		limit = 64
	}
	values := make([]PoolStageRequest, 0)
	err := DB.Where("state IN ? OR (state = ? AND expires_at <= ?)", []string{"receipt_pending", "settlement_pending"}, "active", now.Unix()).Order("updated_at ASC").Limit(limit).Find(&values).Error
	return values, err
}

// ListReconcilablePoolStageRequests keeps unresolved evidence in the ledger,
// but outside the worker's bounded batch. Otherwise the oldest 64 unknown
// receipts permanently starve every later, fully evidenced settlement.
// Expired active reservations are visited once to become receipt_pending;
// only arrival of a receipt makes those pending rows actionable again.
func ListReconcilablePoolStageRequests(now time.Time, limit int) ([]PoolStageRequest, error) {
	if limit < 1 || limit > 256 {
		limit = 64
	}
	values := make([]PoolStageRequest, 0)
	err := DB.Where("(state IN ? OR (state = ? AND expires_at <= ?))", []string{"receipt_pending", "settlement_pending"}, "active", now.Unix()).
		Where(`current_stage < 0 OR EXISTS (SELECT 1 FROM pool_billing_stages b
			WHERE b.request_id = pool_stage_requests.request_id AND b.stage_index = pool_stage_requests.current_stage
			AND b.usage_pending = ? AND (b.state <> ? OR pool_stage_requests.state = ?))`, false, "reserved", "active").
		Order("updated_at ASC").Limit(limit).Find(&values).Error
	return values, err
}

func PoolStageDigest(raw []byte) string { sum := sha256.Sum256(raw); return hex.EncodeToString(sum[:]) }

func PoolStageExactModelAllowed(authorization map[string]bool, model string) bool {
	return strings.TrimSpace(model) == model && model != "" && authorization[model]
}
