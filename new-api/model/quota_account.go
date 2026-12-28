package model

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	QuotaAccountPaid = "paid"
	QuotaAccountGift = "gift"

	QuotaEventCredit = "credit"
	QuotaEventDebit  = "debit"
	QuotaEventRefund = "refund"
	QuotaEventExpire = "expire"

	GiftCreditStatusActive    = "active"
	GiftCreditStatusExhausted = "exhausted"
	GiftCreditStatusExpired   = "expired"

	GiftQuotaValidityDays = 7
)

var ErrUserQuotaInsufficient = errors.New("user quota insufficient")

// GiftCredit is one expiring batch of promotional quota. RemainingQuota is
// consumed earliest-expiry-first and can never become negative.
type GiftCredit struct {
	Id                      int    `json:"id"`
	UserId                  int    `json:"user_id" gorm:"not null;index"`
	SourceType              string `json:"source_type" gorm:"type:varchar(32);not null;index;uniqueIndex:idx_gift_credit_source"`
	SourceKey               string `json:"source_key" gorm:"type:varchar(255);not null;uniqueIndex:idx_gift_credit_source"`
	OriginalQuota           int    `json:"original_quota" gorm:"type:bigint;not null"`
	RemainingQuota          int    `json:"remaining_quota" gorm:"type:bigint;not null;index"`
	ExpiredUnusedQuota      int    `json:"expired_unused_quota" gorm:"type:bigint;not null;default:0"`
	ExpiresAt               int64  `json:"expires_at" gorm:"not null;index"`
	Status                  string `json:"status" gorm:"type:varchar(16);not null;index"`
	AllocationPolicyVersion string `json:"allocation_policy_version" gorm:"type:varchar(32);not null;default:'quota-bucket-v1'"`
	Revision                int64  `json:"revision" gorm:"not null;default:1"`
	CreatedAt               int64  `json:"created_at" gorm:"not null;index"`
	UpdatedAt               int64  `json:"updated_at" gorm:"not null"`
}

// QuotaTransaction is the append-only accounting ledger for both permanent
// paid quota and expiring promotional quota.
type QuotaTransaction struct {
	Id                       int     `json:"id"`
	TransactionID            *string `json:"transaction_id,omitempty" gorm:"type:varchar(64);uniqueIndex:ux_quota_transactions_transaction_id"`
	EnterpriseTransferID     *string `json:"-" gorm:"type:varchar(64);uniqueIndex:ux_quota_transactions_enterprise_transfer_id"`
	EnterpriseFXCorrectionID *string `json:"-" gorm:"type:varchar(64);uniqueIndex:ux_quota_transactions_enterprise_fx_correction_id"`
	UserId                   int     `json:"user_id" gorm:"not null;index"`
	Username                 string  `json:"username,omitempty" gorm:"-:all"`
	DisplayName              string  `json:"display_name,omitempty" gorm:"-:all"`
	AccountType              string  `json:"account_type" gorm:"type:varchar(16);not null;index"`
	EventType                string  `json:"event_type" gorm:"type:varchar(16);not null;index"`
	QuotaDelta               int     `json:"quota_delta" gorm:"type:bigint;not null"`
	PaidQuotaAfter           int     `json:"paid_quota_after" gorm:"type:bigint;not null"`
	GiftQuotaAfter           int     `json:"gift_quota_after" gorm:"type:bigint;not null"`
	TotalQuotaAfter          int     `json:"total_quota_after" gorm:"type:bigint;not null"`
	SourceType               string  `json:"source_type" gorm:"type:varchar(32);not null;index;index:idx_quota_transaction_source,priority:1"`
	SourceKey                string  `json:"source_key" gorm:"type:varchar(255);not null;index;index:idx_quota_transaction_source,priority:2"`
	GiftCreditId             int     `json:"gift_credit_id" gorm:"not null;index"`
	QuotaDebitId             int     `json:"quota_debit_id" gorm:"not null;index"`
	ExpiresAt                int64   `json:"expires_at" gorm:"not null;index"`
	CreatedAt                int64   `json:"created_at" gorm:"not null;index"`
}

type quotaDebitGiftAllocation struct {
	GiftCreditId int `json:"gift_credit_id"`
	Quota        int `json:"quota"`
}

// QuotaDebit preserves the paid/gift split of a debit so request settlement
// and refunds can restore the original account instead of turning expiring
// promotional quota into permanent paid quota.
type QuotaDebit struct {
	Id                int    `json:"id"`
	UserId            int    `json:"user_id" gorm:"not null;index"`
	PaidQuota         int    `json:"paid_quota" gorm:"type:bigint;not null"`
	GiftQuota         int    `json:"gift_quota" gorm:"type:bigint;not null"`
	RefundedPaidQuota int    `json:"refunded_paid_quota" gorm:"type:bigint;not null"`
	RefundedGiftQuota int    `json:"refunded_gift_quota" gorm:"type:bigint;not null"`
	GiftAllocations   string `json:"-" gorm:"type:text"`
	SourceType        string `json:"source_type" gorm:"type:varchar(32);not null;index"`
	SourceKey         string `json:"source_key" gorm:"type:varchar(255);not null;index"`
	CreatedAt         int64  `json:"created_at" gorm:"not null;index"`
	UpdatedAt         int64  `json:"updated_at" gorm:"not null"`
}

// QuotaUsageAllocation is the durable source-aware allocation for one gift
// bucket. UsageTransactionId identifies the immutable QuotaDebit operation;
// the debit itself retains the request/source correlation.
type QuotaUsageAllocation struct {
	Id                 int    `json:"id"`
	UserId             int    `json:"user_id" gorm:"not null;index"`
	UsageTransactionId string `json:"usage_transaction_id" gorm:"type:varchar(320);not null;index;uniqueIndex:idx_quota_usage_bucket_sequence"`
	QuotaDebitId       int    `json:"quota_debit_id" gorm:"not null;index"`
	GiftCreditId       int    `json:"gift_credit_id" gorm:"not null;index;uniqueIndex:idx_quota_usage_bucket_sequence"`
	AllocationSequence int    `json:"allocation_sequence" gorm:"not null;uniqueIndex:idx_quota_usage_bucket_sequence"`
	DebitQuota         int    `json:"debit_quota" gorm:"type:bigint;not null"`
	RefundedQuota      int    `json:"refunded_quota" gorm:"type:bigint;not null;default:0"`
	CreatedAt          int64  `json:"created_at" gorm:"not null;index"`
	UpdatedAt          int64  `json:"updated_at" gorm:"not null"`
}

// QuotaUsageOperation makes one model-billing operation replay-safe. The
// operation key is supplied by the billing layer and remains stable across
// network retries; SourceKey remains the broader request correlation used by
// refunds.
type QuotaUsageOperation struct {
	OperationKey string `json:"operation_key" gorm:"type:varchar(320);primaryKey"`
	UserId       int    `json:"user_id" gorm:"not null;index"`
	Quota        int    `json:"quota" gorm:"type:bigint;not null"`
	SourceType   string `json:"source_type" gorm:"type:varchar(32);not null"`
	SourceKey    string `json:"source_key" gorm:"type:varchar(255);not null;index"`
	QuotaDebitId int    `json:"quota_debit_id" gorm:"not null;uniqueIndex"`
	CreatedAt    int64  `json:"created_at" gorm:"not null;index"`
}

func giftQuotaExpiry(now int64) int64 {
	return now + GiftQuotaValidityDays*24*60*60
}

func refreshUserQuotaCache(userId int) {
	var quota int
	column := "quota"
	if WalletVoucherStoreEnabled() {
		column = "paid_quota"
	}
	if err := DB.Model(&User{}).Where("id = ?", userId).Select(column).Scan(&quota).Error; err != nil {
		common.SysLog("failed to refresh user quota cache: " + err.Error())
		return
	}
	if err := updateUserQuotaCache(userId, quota); err != nil {
		common.SysLog("failed to update user quota cache: " + err.Error())
	}
}

func nextGiftExpiryTx(tx *gorm.DB, userId int) (int64, error) {
	var expiresAt int64
	err := tx.Model(&GiftCredit{}).
		Where("user_id = ? AND status = ? AND remaining_quota > 0", userId, GiftCreditStatusActive).
		Select("COALESCE(MIN(expires_at), 0)").Scan(&expiresAt).Error
	return expiresAt, err
}

// reconcileGiftQuotaLedgerTx makes the denormalized user gift/total fields
// agree with the authoritative active gift-credit buckets. Older migrations
// could leave the aggregate fields out of sync; letting that mismatch abort a
// debit incorrectly blocks a user's permanent paid quota as well. The caller
// must hold the user row lock before invoking this helper.
func reconcileGiftQuotaLedgerTx(tx *gorm.DB, user *User, now int64) (bool, error) {
	var authoritative int64
	if err := tx.Model(&GiftCredit{}).
		Where("user_id = ? AND status = ? AND remaining_quota > 0 AND expires_at > ?", user.Id, GiftCreditStatusActive, now).
		Select("COALESCE(SUM(remaining_quota), 0)").Scan(&authoritative).Error; err != nil {
		return false, err
	}
	if authoritative < 0 || authoritative > math.MaxInt {
		return false, fmt.Errorf("gift quota exceeds limit")
	}
	authoritativeGift := int(authoritative)
	authoritativeTotal := user.PaidQuota + authoritativeGift
	if authoritativeTotal < user.PaidQuota {
		return false, fmt.Errorf("user quota exceeds limit")
	}
	if user.GiftQuota == authoritativeGift && user.Quota == authoritativeTotal {
		return false, nil
	}
	oldGift, oldTotal := user.GiftQuota, user.Quota
	user.GiftQuota = authoritativeGift
	user.Quota = authoritativeTotal
	nextExpiry, err := nextGiftExpiryTx(tx, user.Id)
	if err != nil {
		return false, err
	}
	user.GiftQuotaExpiresAt = nextExpiry
	if err := tx.Model(&User{}).Where("id = ?", user.Id).Updates(map[string]any{
		"gift_quota":            user.GiftQuota,
		"gift_quota_expires_at": user.GiftQuotaExpiresAt,
		"quota":                 user.Quota,
	}).Error; err != nil {
		return false, err
	}
	delta := authoritativeGift - oldGift
	eventType := QuotaEventCredit
	if delta < 0 {
		eventType = QuotaEventExpire
	}
	// Keep a durable audit row even when only the denormalized total was wrong.
	sourceKey := fmt.Sprintf("gift-ledger-reconcile:%d:%d:%d:%d", user.Id, now, oldGift, oldTotal)
	if err := appendQuotaTransactionTx(tx, user, QuotaAccountGift, eventType, delta,
		"gift_ledger_reconcile", sourceKey, 0, 0, nextExpiry, now); err != nil {
		return false, err
	}
	return true, nil
}

func appendQuotaTransactionTx(tx *gorm.DB, user *User, accountType, eventType string, quotaDelta int, sourceType, sourceKey string, giftCreditId, quotaDebitId int, expiresAt, now int64) error {
	_, err := appendQuotaTransactionWithIDTx(tx, user, nil, accountType, eventType, quotaDelta,
		sourceType, sourceKey, giftCreditId, quotaDebitId, expiresAt, now)
	return err
}

// appendQuotaTransactionWithIDTx gives cross-ledger operations a durable,
// opaque identifier while leaving legacy and ordinary quota rows NULL. NULL is
// intentional: a unique index must not turn historical rows into duplicate
// empty-string values during the expand migration.
func appendQuotaTransactionWithIDTx(tx *gorm.DB, user *User, transactionID *string, accountType, eventType string,
	quotaDelta int, sourceType, sourceKey string, giftCreditId, quotaDebitId int, expiresAt, now int64) (*QuotaTransaction, error) {
	row := &QuotaTransaction{
		TransactionID: transactionID,
		UserId:        user.Id, AccountType: accountType, EventType: eventType, QuotaDelta: quotaDelta,
		PaidQuotaAfter: user.PaidQuota, GiftQuotaAfter: user.GiftQuota, TotalQuotaAfter: user.Quota,
		SourceType: sourceType, SourceKey: sourceKey, GiftCreditId: giftCreditId,
		QuotaDebitId: quotaDebitId, ExpiresAt: expiresAt, CreatedAt: now,
	}
	if sourceType == "enterprise_transfer" {
		if transactionID == nil || *transactionID == "" || sourceKey == "" {
			return nil, fmt.Errorf("enterprise quota transaction identity is required")
		}
		// A nullable dedicated key gives enterprise transfers an exactly-once
		// source mapping without imposing an unsafe global uniqueness rule on
		// legacy quota rows that can legitimately share a generic source key.
		row.EnterpriseTransferID = &sourceKey
	} else if sourceType == "enterprise_fx_correction" {
		if transactionID == nil || *transactionID == "" || sourceKey == "" || quotaDelta >= 0 || eventType != QuotaEventDebit {
			return nil, fmt.Errorf("enterprise FX correction transaction identity is required")
		}
		row.EnterpriseFXCorrectionID = &sourceKey
	}
	if err := tx.Create(row).Error; err != nil {
		return nil, err
	}
	return row, nil
}

func creditPaidQuotaTx(tx *gorm.DB, userId, quota int, sourceType, sourceKey string) error {
	if sourceType == "topup" && sourceKey != "" {
		var order TopUp
		err := tx.Where("user_id = ? AND trade_no = ?", userId, sourceKey).First(&order).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if err == nil && order.WalletVersion != "" {
			return fulfillWalletTopUpTx(tx, &order, time.Unix(GetDBTimestampTx(tx), 0))
		}
	}
	if quota <= 0 {
		return fmt.Errorf("paid quota must be positive")
	}
	var user User
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", userId).First(&user).Error; err != nil {
		return err
	}
	if quota > 0 && (user.Quota > math.MaxInt-quota || user.PaidQuota > math.MaxInt-quota) {
		return fmt.Errorf("user quota exceeds limit")
	}
	user.PaidQuota += quota
	user.Quota += quota
	if err := tx.Model(&User{}).Where("id = ?", userId).Updates(map[string]any{
		"paid_quota": user.PaidQuota,
		"quota":      user.Quota,
	}).Error; err != nil {
		return err
	}
	if err := appendQuotaTransactionTx(tx, &user, QuotaAccountPaid, QuotaEventCredit, quota, sourceType, sourceKey, 0, 0, 0, common.GetTimestamp()); err != nil {
		return err
	}
	// A successful cash top-up may carry a member-day promotional batch. Keep
	// the grant in the same transaction as the paid balance and use the order
	// trade number as the idempotency key so repeated payment callbacks cannot
	// duplicate it.
	if sourceType == "topup" && sourceKey != "" {
		var topUp TopUp
		err := tx.Where("trade_no = ? AND user_id = ?", sourceKey, userId).First(&topUp).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if err == nil {
			if err := queueReferralGiftTx(tx, &user, &topUp); err != nil {
				return err
			}
		}
		if err == nil {
			return grantTopUpRechargePromotionTx(tx, &topUp, common.GetTimestamp())
		}
	}
	return nil
}

func CreditPaidQuotaTx(tx *gorm.DB, userId, quota int, sourceType, sourceKey string) error {
	return creditPaidQuotaTx(tx, userId, quota, strings.TrimSpace(sourceType), strings.TrimSpace(sourceKey))
}

func CreditPaidQuota(userId, quota int, sourceType, sourceKey string) error {
	err := DB.Transaction(func(tx *gorm.DB) error {
		return creditPaidQuotaTx(tx, userId, quota, sourceType, sourceKey)
	})
	if err == nil {
		refreshUserQuotaCache(userId)
	}
	return err
}

func creditGiftQuotaTx(tx *gorm.DB, userId, quota int, sourceType, sourceKey string, expiresAt int64) (*GiftCredit, error) {
	return creditGiftQuotaAtTx(tx, userId, quota, sourceType, sourceKey, expiresAt, common.GetTimestamp())
}

func creditGiftQuotaAtTx(tx *gorm.DB, userId, quota int, sourceType, sourceKey string, expiresAt, now int64) (*GiftCredit, error) {
	if quota <= 0 {
		return nil, fmt.Errorf("gift quota must be positive")
	}
	if expiresAt <= now {
		expiresAt = giftQuotaExpiry(now)
	}
	sourceType = strings.TrimSpace(sourceType)
	sourceKey = strings.TrimSpace(sourceKey)
	if sourceType == "" {
		sourceType = "gift"
	}
	if sourceKey == "" {
		sourceKey = fmt.Sprintf("%s:%d:%d", sourceType, userId, now)
	}
	var existing GiftCredit
	err := tx.Where("source_type = ? AND source_key = ?", sourceType, sourceKey).First(&existing).Error
	if err == nil {
		if existing.UserId != userId || existing.OriginalQuota != quota {
			return nil, fmt.Errorf("gift quota idempotency conflict")
		}
		return &existing, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	var user User
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", userId).First(&user).Error; err != nil {
		return nil, err
	}
	if quota > 0 && (user.Quota > math.MaxInt-quota || user.GiftQuota > math.MaxInt-quota) {
		return nil, fmt.Errorf("user quota exceeds limit")
	}
	credit := &GiftCredit{
		UserId: userId, SourceType: sourceType, SourceKey: sourceKey,
		OriginalQuota: quota, RemainingQuota: quota, ExpiresAt: expiresAt,
		Status: GiftCreditStatusActive, AllocationPolicyVersion: "quota-bucket-v1",
		Revision: 1, CreatedAt: now, UpdatedAt: now,
	}
	if err := tx.Create(credit).Error; err != nil {
		return nil, err
	}
	user.GiftQuota += quota
	user.Quota += quota
	if user.GiftQuotaExpiresAt == 0 || expiresAt < user.GiftQuotaExpiresAt {
		user.GiftQuotaExpiresAt = expiresAt
	}
	if err := tx.Model(&User{}).Where("id = ?", userId).Updates(map[string]any{
		"gift_quota":            user.GiftQuota,
		"gift_quota_expires_at": user.GiftQuotaExpiresAt,
		"quota":                 user.Quota,
	}).Error; err != nil {
		return nil, err
	}
	if err := appendQuotaTransactionTx(tx, &user, QuotaAccountGift, QuotaEventCredit, quota, sourceType, sourceKey, credit.Id, 0, expiresAt, now); err != nil {
		return nil, err
	}
	return credit, nil
}

func CreditGiftQuotaTx(tx *gorm.DB, userId, quota int, sourceType, sourceKey string, expiresAt int64) (*GiftCredit, error) {
	return creditGiftQuotaTx(tx, userId, quota, sourceType, sourceKey, expiresAt)
}

func CreditGiftQuota(userId, quota int, sourceType, sourceKey string) (*GiftCredit, error) {
	var credit *GiftCredit
	err := DB.Transaction(func(tx *gorm.DB) error {
		var err error
		credit, err = creditGiftQuotaTx(tx, userId, quota, sourceType, sourceKey, giftQuotaExpiry(common.GetTimestamp()))
		return err
	})
	if err == nil {
		refreshUserQuotaCache(userId)
	}
	return credit, err
}

func expireGiftQuotaTx(tx *gorm.DB, userId int, now int64) (int, error) {
	// All quota mutations acquire the user row before any gift-credit row.
	// Keeping one lock order prevents expiry from deadlocking concurrent usage,
	// refunds, or credits that already hold the user row.
	var user User
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", userId).First(&user).Error; err != nil {
		return 0, err
	}
	credits := make([]GiftCredit, 0)
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("user_id = ? AND remaining_quota > 0 AND ((status = ? AND expires_at <= ?) OR status = ?)", userId, GiftCreditStatusActive, now, GiftCreditStatusExpired).
		Order("expires_at ASC, id ASC").Find(&credits).Error; err != nil {
		return 0, err
	}
	if len(credits) == 0 {
		return 0, nil
	}
	remainingGift := user.GiftQuota
	expiredTotal := 0
	for i := range credits {
		bucketRemaining := credits[i].RemainingQuota
		expired := bucketRemaining
		if expired > remainingGift {
			expired = remainingGift
		}
		if expired < 0 {
			expired = 0
		}
		// A refund racing the expiry boundary used to mark a bucket expired
		// without clearing RemainingQuota. Always drain the full stale bucket;
		// only the portion still present in the user aggregate is deducted below.
		credits[i].ExpiredUnusedQuota += bucketRemaining
		credits[i].RemainingQuota = 0
		credits[i].Status = GiftCreditStatusExpired
		credits[i].Revision++
		credits[i].UpdatedAt = now
		if err := tx.Model(&GiftCredit{}).Where("id = ?", credits[i].Id).Updates(map[string]any{
			"remaining_quota":      0,
			"expired_unused_quota": credits[i].ExpiredUnusedQuota,
			"status":               GiftCreditStatusExpired,
			"revision":             credits[i].Revision,
			"updated_at":           now,
		}).Error; err != nil {
			return 0, err
		}
		if expired == 0 {
			continue
		}
		remainingGift -= expired
		expiredTotal += expired
		user.GiftQuota -= expired
		user.Quota -= expired
		if user.GiftQuota < 0 {
			user.GiftQuota = 0
		}
		if user.Quota < 0 {
			user.Quota = 0
		}
		if err := appendQuotaTransactionTx(tx, &user, QuotaAccountGift, QuotaEventExpire, -expired, credits[i].SourceType, credits[i].SourceKey, credits[i].Id, 0, credits[i].ExpiresAt, now); err != nil {
			return 0, err
		}
	}
	nextExpiry, err := nextGiftExpiryTx(tx, userId)
	if err != nil {
		return 0, err
	}
	if err := tx.Model(&User{}).Where("id = ?", userId).Updates(map[string]any{
		"gift_quota":            user.GiftQuota,
		"gift_quota_expires_at": nextExpiry,
		"quota":                 user.Quota,
	}).Error; err != nil {
		return 0, err
	}
	return expiredTotal, nil
}

func ExpireGiftQuotaForUser(userId int) (int, error) {
	expired := 0
	err := DB.Transaction(func(tx *gorm.DB) error {
		var err error
		expired, err = expireGiftQuotaTx(tx, userId, common.GetTimestamp())
		return err
	})
	if err == nil && expired > 0 {
		refreshUserQuotaCache(userId)
	}
	return expired, err
}

// ExpireDueGiftQuota expires promotional quota for up to batchSize users. It
// is safe to call repeatedly and is used by the master-node maintenance loop;
// each user's actual balance update remains transactional and non-negative.
func ExpireDueGiftQuota(batchSize int) (int, error) {
	if batchSize <= 0 || batchSize > 1000 {
		batchSize = 300
	}
	now := common.GetTimestamp()
	userIDs := make([]int, 0, batchSize)
	if err := DB.Model(&GiftCredit{}).
		Select("user_id").
		Where("status = ? AND remaining_quota > 0 AND expires_at <= ?", GiftCreditStatusActive, now).
		Group("user_id").
		Order("MIN(expires_at) ASC").
		Limit(batchSize).
		Pluck("user_id", &userIDs).Error; err != nil {
		return 0, err
	}
	processed := 0
	for _, userID := range userIDs {
		if _, err := ExpireGiftQuotaForUser(userID); err != nil {
			return processed, err
		}
		processed++
	}
	return processed, nil
}

func debitUserQuotaTx(tx *gorm.DB, userId, quota int, sourceType, sourceKey string) (*QuotaDebit, error) {
	return debitUserQuotaTxWithOperation(tx, userId, quota, sourceType, sourceKey, "")
}

func debitUserQuotaTxWithOperation(
	tx *gorm.DB,
	userId, quota int,
	sourceType, sourceKey, operationKey string,
) (*QuotaDebit, error) {
	if quota <= 0 {
		return &QuotaDebit{UserId: userId}, nil
	}
	now := common.GetTimestamp()
	if _, err := expireGiftQuotaTx(tx, userId, now); err != nil {
		return nil, err
	}
	var user User
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", userId).First(&user).Error; err != nil {
		return nil, err
	}
	if _, err := reconcileGiftQuotaLedgerTx(tx, &user, now); err != nil {
		return nil, err
	}
	if user.Quota < quota || user.PaidQuota+user.GiftQuota < quota {
		return nil, ErrUserQuotaInsufficient
	}
	needGift := quota
	if needGift > user.GiftQuota {
		needGift = user.GiftQuota
	}
	if WalletVoucherStoreEnabled() {
		if user.PaidQuota < quota {
			return nil, ErrUserQuotaInsufficient
		}
		needGift = 0
	}
	credits := make([]GiftCredit, 0)
	if needGift > 0 {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("user_id = ? AND status = ? AND remaining_quota > 0 AND expires_at > ?", userId, GiftCreditStatusActive, now).
			Order("expires_at ASC, id ASC").Find(&credits).Error; err != nil {
			return nil, err
		}
	}
	allocations := make([]quotaDebitGiftAllocation, 0)
	giftUsed := 0
	for i := range credits {
		if giftUsed >= needGift {
			break
		}
		used := credits[i].RemainingQuota
		if used > needGift-giftUsed {
			used = needGift - giftUsed
		}
		if used <= 0 {
			continue
		}
		remaining := credits[i].RemainingQuota - used
		status := GiftCreditStatusActive
		if remaining == 0 {
			status = GiftCreditStatusExhausted
		}
		revision := credits[i].Revision + 1
		result := tx.Model(&GiftCredit{}).
			Where("id = ? AND remaining_quota >= ?", credits[i].Id, used).
			Updates(map[string]any{
				"remaining_quota": remaining, "status": status,
				"revision": revision, "updated_at": now,
			})
		if result.Error != nil {
			return nil, result.Error
		}
		if result.RowsAffected != 1 {
			return nil, fmt.Errorf("gift quota changed concurrently")
		}
		allocations = append(allocations, quotaDebitGiftAllocation{GiftCreditId: credits[i].Id, Quota: used})
		giftUsed += used
	}
	if giftUsed != needGift {
		return nil, fmt.Errorf("gift quota ledger mismatch")
	}
	paidUsed := quota - giftUsed
	if user.PaidQuota < paidUsed {
		return nil, ErrUserQuotaInsufficient
	}
	allocationJSON, err := common.Marshal(allocations)
	if err != nil {
		return nil, err
	}
	debit := &QuotaDebit{
		UserId: userId, PaidQuota: paidUsed, GiftQuota: giftUsed,
		GiftAllocations: string(allocationJSON), SourceType: strings.TrimSpace(sourceType),
		SourceKey: strings.TrimSpace(sourceKey), CreatedAt: now, UpdatedAt: now,
	}
	if err := tx.Create(debit).Error; err != nil {
		return nil, err
	}
	usageTransactionID := strings.TrimSpace(operationKey)
	if usageTransactionID == "" {
		usageTransactionID = fmt.Sprintf("quota-debit:%d", debit.Id)
	}
	for index := range allocations {
		allocation := &QuotaUsageAllocation{
			UserId: userId, UsageTransactionId: usageTransactionID,
			QuotaDebitId: debit.Id, GiftCreditId: allocations[index].GiftCreditId,
			AllocationSequence: index + 1, DebitQuota: allocations[index].Quota,
			CreatedAt: now, UpdatedAt: now,
		}
		if err := tx.Create(allocation).Error; err != nil {
			return nil, err
		}
	}
	user.PaidQuota -= paidUsed
	user.GiftQuota -= giftUsed
	user.Quota -= quota
	if user.PaidQuota < 0 || user.GiftQuota < 0 || user.Quota < 0 {
		return nil, ErrUserQuotaInsufficient
	}
	nextExpiry, err := nextGiftExpiryTx(tx, userId)
	if err != nil {
		return nil, err
	}
	user.GiftQuotaExpiresAt = nextExpiry
	result := tx.Model(&User{}).Where("id = ? AND quota >= ?", userId, quota).Updates(map[string]any{
		"paid_quota":            user.PaidQuota,
		"gift_quota":            user.GiftQuota,
		"gift_quota_expires_at": user.GiftQuotaExpiresAt,
		"quota":                 user.Quota,
	})
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected != 1 {
		return nil, ErrUserQuotaInsufficient
	}
	if giftUsed > 0 {
		if err := appendQuotaTransactionTx(tx, &user, QuotaAccountGift, QuotaEventDebit, -giftUsed, debit.SourceType, debit.SourceKey, 0, debit.Id, nextExpiry, now); err != nil {
			return nil, err
		}
	}
	if paidUsed > 0 {
		if err := appendQuotaTransactionTx(tx, &user, QuotaAccountPaid, QuotaEventDebit, -paidUsed, debit.SourceType, debit.SourceKey, 0, debit.Id, 0, now); err != nil {
			return nil, err
		}
	}
	return debit, nil
}

func DebitUserQuotaTx(tx *gorm.DB, userId, quota int, sourceType, sourceKey string) (*QuotaDebit, error) {
	return debitUserQuotaTx(tx, userId, quota, sourceType, sourceKey)
}

func DebitUserQuota(userId, quota int, sourceType, sourceKey string) (*QuotaDebit, error) {
	var debit *QuotaDebit
	err := DB.Transaction(func(tx *gorm.DB) error {
		var err error
		debit, err = debitUserQuotaTx(tx, userId, quota, sourceType, sourceKey)
		return err
	})
	if err == nil {
		refreshUserQuotaCache(userId)
	}
	return debit, err
}

// DebitUserQuotaIdempotent atomically returns the original debit when the same
// operation is replayed with identical parameters. Reusing an operation key
// with different parameters is rejected without changing any balance.
func DebitUserQuotaIdempotent(
	userId, quota int,
	sourceType, sourceKey, operationKey string,
) (*QuotaDebit, error) {
	sourceType = strings.TrimSpace(sourceType)
	sourceKey = strings.TrimSpace(sourceKey)
	operationKey = strings.TrimSpace(operationKey)
	if userId <= 0 || quota <= 0 || sourceType == "" || sourceKey == "" || operationKey == "" {
		return nil, fmt.Errorf("invalid idempotent quota debit")
	}
	var debit *QuotaDebit
	err := withDatabaseWriteRetry(func() error {
		return DB.Transaction(func(tx *gorm.DB) error {
			existing := &QuotaUsageOperation{}
			// QuotaUsageOperation is immutable after creation. A locking read for a
			// missing primary key takes a MySQL gap lock, so two first attempts for
			// the same operation can deadlock when both insert. Read normally and
			// let the primary-key constraint plus the bounded transaction retry
			// serialize that rare race without ever double-charging.
			err := tx.Where("operation_key = ?", operationKey).First(existing).Error
			if err == nil {
				if existing.UserId != userId || existing.Quota != quota ||
					existing.SourceType != sourceType || existing.SourceKey != sourceKey {
					return fmt.Errorf("quota usage idempotency conflict")
				}
				item := &QuotaDebit{}
				if err := tx.First(item, "id = ?", existing.QuotaDebitId).Error; err != nil {
					return err
				}
				debit = item
				return nil
			}
			if !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
			item, err := debitUserQuotaTxWithOperation(
				tx, userId, quota, sourceType, sourceKey, operationKey,
			)
			if err != nil {
				return err
			}
			if err := tx.Create(&QuotaUsageOperation{
				OperationKey: operationKey, UserId: userId, Quota: quota,
				SourceType: sourceType, SourceKey: sourceKey, QuotaDebitId: item.Id,
				CreatedAt: common.GetTimestamp(),
			}).Error; err != nil {
				return err
			}
			debit = item
			return nil
		})
	})
	if err == nil {
		refreshUserQuotaCache(userId)
	}
	return debit, err
}

func refundQuotaDebitsTx(tx *gorm.DB, userId, quota int, debitIDs []int) (int, error) {
	if quota <= 0 {
		return 0, nil
	}
	now := common.GetTimestamp()
	// Refunds can arrive after an expiry race. Normalize due and already-expired
	// buckets before restoring the recorded funding sources so stale gift quota
	// cannot remain in the aggregate balance.
	if _, err := expireGiftQuotaTx(tx, userId, now); err != nil {
		return 0, err
	}
	var user User
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", userId).First(&user).Error; err != nil {
		return 0, err
	}
	query := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("user_id = ?", userId)
	if len(debitIDs) > 0 {
		query = query.Where("id IN ?", debitIDs)
	} else {
		query = query.Where("refunded_paid_quota < paid_quota OR refunded_gift_quota < gift_quota")
	}
	debits := make([]QuotaDebit, 0)
	if err := query.Order("id DESC").Find(&debits).Error; err != nil {
		return 0, err
	}
	if len(debitIDs) > 0 {
		order := make(map[int]int, len(debitIDs))
		for index, id := range debitIDs {
			order[id] = index
		}
		sort.SliceStable(debits, func(i, j int) bool { return order[debits[i].Id] > order[debits[j].Id] })
	}
	remaining := quota
	restored := 0
	for i := range debits {
		if remaining == 0 {
			break
		}
		paidAvailable := debits[i].PaidQuota - debits[i].RefundedPaidQuota
		paidRefund := paidAvailable
		if paidRefund > remaining {
			paidRefund = remaining
		}
		if paidRefund > 0 {
			user.PaidQuota += paidRefund
			user.Quota += paidRefund
			debits[i].RefundedPaidQuota += paidRefund
			remaining -= paidRefund
			restored += paidRefund
			if err := appendQuotaTransactionTx(tx, &user, QuotaAccountPaid, QuotaEventRefund, paidRefund, debits[i].SourceType, debits[i].SourceKey, 0, debits[i].Id, 0, now); err != nil {
				return 0, err
			}
		}
		giftAvailable := debits[i].GiftQuota - debits[i].RefundedGiftQuota
		giftRequested := giftAvailable
		if giftRequested > remaining {
			giftRequested = remaining
		}
		if giftRequested > 0 {
			toRestore := giftRequested
			explicit := make([]QuotaUsageAllocation, 0)
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
				Where("quota_debit_id = ? AND refunded_quota < debit_quota", debits[i].Id).
				Order("allocation_sequence DESC, id DESC").Find(&explicit).Error; err != nil {
				return 0, err
			}
			if len(explicit) > 0 {
				for index := range explicit {
					if toRestore == 0 {
						break
					}
					available := explicit[index].DebitQuota - explicit[index].RefundedQuota
					if available > toRestore {
						available = toRestore
					}
					if available <= 0 {
						continue
					}
					var credit GiftCredit
					if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
						Where("id = ?", explicit[index].GiftCreditId).First(&credit).Error; err != nil {
						return 0, err
					}
					credit.Revision++
					credit.UpdatedAt = now
					if credit.ExpiresAt > now && credit.Status != GiftCreditStatusExpired {
						credit.RemainingQuota += available
						if credit.RemainingQuota > credit.OriginalQuota-credit.ExpiredUnusedQuota {
							return 0, fmt.Errorf("gift quota refund exceeds bucket invariant")
						}
						credit.Status = GiftCreditStatusActive
						user.GiftQuota += available
						user.Quota += available
						restored += available
						if err := appendQuotaTransactionTx(tx, &user, QuotaAccountGift, QuotaEventRefund,
							available, debits[i].SourceType, debits[i].SourceKey, credit.Id,
							debits[i].Id, credit.ExpiresAt, now); err != nil {
							return 0, err
						}
					} else {
						credit.ExpiredUnusedQuota += available
						credit.Status = GiftCreditStatusExpired
					}
					if err := tx.Model(&GiftCredit{}).Where("id = ?", credit.Id).Updates(map[string]any{
						"remaining_quota": credit.RemainingQuota, "expired_unused_quota": credit.ExpiredUnusedQuota,
						"status": credit.Status, "revision": credit.Revision, "updated_at": now,
					}).Error; err != nil {
						return 0, err
					}
					explicit[index].RefundedQuota += available
					explicit[index].UpdatedAt = now
					if err := tx.Model(&QuotaUsageAllocation{}).Where("id = ?", explicit[index].Id).
						Updates(map[string]any{"refunded_quota": explicit[index].RefundedQuota, "updated_at": now}).Error; err != nil {
						return 0, err
					}
					toRestore -= available
				}
			} else {
				// Existing debits created before explicit allocations retain the
				// historical forward-refund interpretation.
				allocations := make([]quotaDebitGiftAllocation, 0)
				if debits[i].GiftAllocations != "" {
					if err := common.Unmarshal([]byte(debits[i].GiftAllocations), &allocations); err != nil {
						return 0, err
					}
				}
				alreadyRefunded := debits[i].RefundedGiftQuota
				for index := 0; index < len(allocations) && toRestore > 0; index++ {
					if alreadyRefunded >= allocations[index].Quota {
						alreadyRefunded -= allocations[index].Quota
						continue
					}
					available := allocations[index].Quota - alreadyRefunded
					alreadyRefunded = 0
					if available > toRestore {
						available = toRestore
					}
					var credit GiftCredit
					if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
						Where("id = ?", allocations[index].GiftCreditId).First(&credit).Error; err != nil {
						return 0, err
					}
					credit.Revision++
					if credit.ExpiresAt > now && credit.Status != GiftCreditStatusExpired {
						credit.RemainingQuota += available
						credit.Status = GiftCreditStatusActive
						user.GiftQuota += available
						user.Quota += available
						restored += available
					} else {
						credit.ExpiredUnusedQuota += available
						credit.Status = GiftCreditStatusExpired
					}
					credit.UpdatedAt = now
					if err := tx.Model(&GiftCredit{}).Where("id = ?", credit.Id).Updates(map[string]any{
						"remaining_quota": credit.RemainingQuota, "expired_unused_quota": credit.ExpiredUnusedQuota,
						"status": credit.Status, "revision": credit.Revision, "updated_at": now,
					}).Error; err != nil {
						return 0, err
					}
					toRestore -= available
				}
			}
			if toRestore != 0 {
				return 0, fmt.Errorf("quota refund allocation mismatch")
			}
			debits[i].RefundedGiftQuota += giftRequested
			remaining -= giftRequested
		}
		debits[i].UpdatedAt = now
		if err := tx.Model(&QuotaDebit{}).Where("id = ?", debits[i].Id).Updates(map[string]any{
			"refunded_paid_quota": debits[i].RefundedPaidQuota,
			"refunded_gift_quota": debits[i].RefundedGiftQuota,
			"updated_at":          now,
		}).Error; err != nil {
			return 0, err
		}
	}
	if remaining > 0 {
		return 0, fmt.Errorf("quota refund exceeds recorded debits")
	}
	nextExpiry, err := nextGiftExpiryTx(tx, userId)
	if err != nil {
		return 0, err
	}
	user.GiftQuotaExpiresAt = nextExpiry
	if user.Quota < 0 || user.PaidQuota < 0 || user.GiftQuota < 0 {
		return 0, fmt.Errorf("user quota exceeds limit")
	}
	if err := tx.Model(&User{}).Where("id = ?", userId).Updates(map[string]any{
		"paid_quota":            user.PaidQuota,
		"gift_quota":            user.GiftQuota,
		"gift_quota_expires_at": user.GiftQuotaExpiresAt,
		"quota":                 user.Quota,
	}).Error; err != nil {
		return 0, err
	}
	return restored, nil
}

func RefundQuotaDebits(userId, quota int, debitIDs []int) (int, error) {
	restored := 0
	err := DB.Transaction(func(tx *gorm.DB) error {
		var err error
		restored, err = refundQuotaDebitsTx(tx, userId, quota, debitIDs)
		return err
	})
	if err == nil {
		refreshUserQuotaCache(userId)
	}
	return restored, err
}

// RefundUserQuotaBySource restores quota only from debits created for one
// request/task reference. This prevents concurrent asynchronous tasks owned by
// the same user from refunding each other's most-recent debit.
func RefundUserQuotaBySource(userId, quota int, sourceKey string) (int, error) {
	sourceKey = strings.TrimSpace(sourceKey)
	if sourceKey == "" {
		return 0, fmt.Errorf("quota refund source key is required")
	}
	restored := 0
	err := DB.Transaction(func(tx *gorm.DB) error {
		debitIDs := make([]int, 0)
		if err := tx.Model(&QuotaDebit{}).
			Where("user_id = ? AND source_key = ? AND (refunded_paid_quota < paid_quota OR refunded_gift_quota < gift_quota)", userId, sourceKey).
			Order("id ASC").
			Pluck("id", &debitIDs).Error; err != nil {
			return err
		}
		if len(debitIDs) == 0 {
			return fmt.Errorf("no refundable quota debit found for source")
		}
		var err error
		restored, err = refundQuotaDebitsTx(tx, userId, quota, debitIDs)
		return err
	})
	if err == nil {
		refreshUserQuotaCache(userId)
	}
	return restored, err
}

func RefundLatestUserQuota(userId, quota int) error {
	_, err := RefundQuotaDebits(userId, quota, nil)
	return err
}

// OverrideUserQuota is an explicit administrator correction. It revokes all
// remaining promotional batches and stores the requested balance as permanent
// quota so no hidden expiring batch can reappear after the override.
func OverrideUserQuota(userId, quota int, sourceKey string) error {
	if quota < 0 {
		return fmt.Errorf("invalid quota")
	}
	now := common.GetTimestamp()
	err := DB.Transaction(func(tx *gorm.DB) error {
		var user User
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", userId).First(&user).Error; err != nil {
			return err
		}
		oldPaid, oldGift := user.PaidQuota, user.GiftQuota
		if err := tx.Model(&GiftCredit{}).
			Where("user_id = ? AND remaining_quota > 0", userId).
			Updates(map[string]any{
				"expired_unused_quota": gorm.Expr("expired_unused_quota + remaining_quota"),
				"remaining_quota":      0, "status": GiftCreditStatusExpired,
				"revision": gorm.Expr("revision + 1"), "updated_at": now,
			}).Error; err != nil {
			return err
		}
		user.PaidQuota = quota
		user.GiftQuota = 0
		user.GiftQuotaExpiresAt = 0
		user.Quota = quota
		if err := tx.Model(&User{}).Where("id = ?", userId).Updates(map[string]any{
			"paid_quota": quota, "gift_quota": 0, "gift_quota_expires_at": 0, "quota": quota,
		}).Error; err != nil {
			return err
		}
		if oldGift > 0 {
			if err := appendQuotaTransactionTx(tx, &user, QuotaAccountGift, QuotaEventExpire, -oldGift, "admin_override", sourceKey, 0, 0, 0, now); err != nil {
				return err
			}
		}
		if delta := quota - oldPaid; delta != 0 {
			eventType := QuotaEventCredit
			if delta < 0 {
				eventType = QuotaEventDebit
			}
			return appendQuotaTransactionTx(tx, &user, QuotaAccountPaid, eventType, delta, "admin_override", sourceKey, 0, 0, 0, now)
		}
		return nil
	})
	if err == nil {
		refreshUserQuotaCache(userId)
	}
	return err
}
