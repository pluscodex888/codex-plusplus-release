package model

import (
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/walletpoints"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// Credits record exact product quantities and the underlying monetary credit.
// Remainders stay attached to their source and expiry; they are never silently
// converted from expiring vouchers to permanent points.
type WalletPointsCredit struct {
	SourceKey      string `gorm:"type:varchar(128);primaryKey"`
	UserID         int    `gorm:"not null;index"`
	Kind           string `gorm:"type:varchar(16);not null"`
	Units          int64  `gorm:"not null"`
	Quota          int64  `gorm:"not null"`
	QuotaPerCNY    string `gorm:"type:varchar(64);not null"`
	QuotaRemainder string `gorm:"type:varchar(64);not null"`
	GiftCreditID   int    `gorm:"not null"`
	ExpiresAt      int64  `gorm:"not null"`
	CreatedAt      int64  `gorm:"not null"`
}

type WalletPointsCarry struct {
	UserID    int    `gorm:"primaryKey;autoIncrement:false"`
	Remainder string `gorm:"type:varchar(64);not null"`
}

func WalletQuotaPerCNY() (decimal.Decimal, error) {
	if common.QuotaPerUnit <= 0 || math.IsNaN(common.QuotaPerUnit) || math.IsInf(common.QuotaPerUnit, 0) || operation_setting.USDExchangeRate <= 0 || math.IsNaN(operation_setting.USDExchangeRate) || math.IsInf(operation_setting.USDExchangeRate, 0) {
		return decimal.Zero, errors.New("invalid wallet currency configuration")
	}
	return decimal.NewFromFloat(common.QuotaPerUnit).DivRound(decimal.NewFromFloat(operation_setting.USDExchangeRate), 24), nil
}

// CreditWalletUnitsTx reuses the original monetary ledger, not a duplicate
// spendable balance. The caller must supply an immutable business source key.
func CreditWalletUnitsTx(tx *gorm.DB, userID int, kind string, units int64, sourceKey string, rate decimal.Decimal, expiresAt, now int64) (*WalletPointsCredit, error) {
	return creditWalletUnitsFromSourceTx(tx, userID, kind, units, "points_voucher", sourceKey, rate, expiresAt, now)
}

func creditWalletUnitsFromSourceTx(tx *gorm.DB, userID int, kind string, units int64, sourceType, sourceKey string, rate decimal.Decimal, expiresAt, now int64) (*WalletPointsCredit, error) {
	if userID <= 0 || units <= 0 || sourceKey == "" || len(sourceKey) > 128 || (kind != "points" && kind != "voucher") || !rate.IsPositive() {
		return nil, walletpoints.ErrInvalidAmount
	}
	if kind == "points" && expiresAt != 0 || kind == "voucher" && expiresAt <= now {
		return nil, walletpoints.ErrInvalidAmount
	}
	if err := lockWalletMembershipUserTx(tx, userID); err != nil {
		return nil, err
	}
	var existing WalletPointsCredit
	err := tx.First(&existing, "source_key = ?", sourceKey).Error
	if err == nil {
		if existing.UserID != userID || existing.Kind != kind || existing.Units != units || existing.QuotaPerCNY != rate.String() {
			return nil, errors.New("points credit idempotency conflict")
		}
		return &existing, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	remainder := decimal.Zero
	carry := WalletPointsCarry{UserID: userID, Remainder: "0"}
	if kind == "points" {
		err = tx.First(&carry, "user_id = ?", userID).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
		remainder, err = decimal.NewFromString(carry.Remainder)
		if err != nil {
			return nil, err
		}
	}
	quota, remaining, err := walletpoints.QuotaCredit(decimal.NewFromInt(units), rate, remainder, math.MaxInt32)
	if err != nil {
		return nil, err
	}
	if quota <= 0 {
		return nil, errors.New("grant is below the monetary ledger precision")
	}
	var user User
	if err := tx.Select("id", "quota", "paid_quota", "gift_quota").First(&user, userID).Error; err != nil {
		return nil, err
	}
	if int64(user.Quota) > math.MaxInt32-quota || kind == "points" && int64(user.PaidQuota) > math.MaxInt32-quota || kind == "voucher" && int64(user.GiftQuota) > math.MaxInt32-quota {
		return nil, errors.New("wallet credit exceeds monetary ledger limit")
	}
	row := WalletPointsCredit{SourceKey: sourceKey, UserID: userID, Kind: kind, Units: units, Quota: quota, QuotaPerCNY: rate.String(), QuotaRemainder: remaining.String(), ExpiresAt: expiresAt, CreatedAt: now}
	if kind == "points" {
		if err = creditPaidQuotaTx(tx, userID, int(quota), "points", sourceKey); err != nil {
			return nil, err
		}
		carry.Remainder = remaining.String()
		if err = tx.Save(&carry).Error; err != nil {
			return nil, err
		}
	} else {
		gift, err := creditGiftQuotaAtTx(tx, userID, int(quota), sourceType, sourceKey, expiresAt, now)
		if err != nil {
			return nil, err
		}
		row.GiftCreditID = gift.Id
	}
	if err = tx.Create(&row).Error; err != nil {
		return nil, err
	}
	return &row, nil
}

// Delivery is transactional and restartable. Immediate grants use this same
// function inside payment completion; the worker delivers subsequent periods.
func DeliverWalletMembershipGrantsTx(tx *gorm.DB, cycleID int64, now time.Time) error {
	var cycle WalletMembership
	if err := tx.First(&cycle, cycleID).Error; err != nil {
		return err
	}
	if err := lockWalletMembershipUserTx(tx, cycle.UserID); err != nil {
		return err
	}
	// Re-read after locking so cancellation cannot race an entitlement grant.
	if err := tx.First(&cycle, cycleID).Error; err != nil {
		return err
	}
	if cycle.Status != "active" {
		return nil
	}
	rate, err := decimal.NewFromString(cycle.QuotaPerCNY)
	if err != nil || !rate.IsPositive() {
		return errors.New("membership has no valid monetary snapshot")
	}
	var grants []WalletMembershipGrant
	if err = tx.Where("cycle_id = ? AND delivered_at = ? AND due_at <= ?", cycleID, 0, now.Unix()).Order("due_at, id").Find(&grants).Error; err != nil {
		return err
	}
	for _, grant := range grants {
		if WalletVoucherStoreEnabled() && grant.Kind == "voucher" {
			continue
		}
		expiresAt := int64(0)
		if grant.Kind == "voucher" {
			expiresAt = now.Add(walletpoints.VoucherDuration).Unix()
		}
		key := fmt.Sprintf("membership:%d:%s:%d", cycle.ID, grant.Kind, grant.Period)
		if _, err = CreditWalletUnitsTx(tx, cycle.UserID, grant.Kind, grant.Units, key, rate, expiresAt, now.Unix()); err != nil {
			return err
		}
		if err = tx.Model(&grant).Updates(map[string]any{"delivered_at": now.Unix(), "expires_at": expiresAt}).Error; err != nil {
			return err
		}
	}
	return nil
}

func DeliverDueWalletMembershipGrants(limit int, now time.Time) (int, error) {
	if limit <= 0 || limit > 300 {
		limit = 100
	}
	var cycleIDs []int64
	query := DB.Model(&WalletMembershipGrant{}).Where("delivered_at = ? AND due_at <= ?", 0, now.Unix())
	if WalletVoucherStoreEnabled() {
		query = query.Where("kind <> ?", "voucher")
	}
	err := query.Where("cycle_id IN (?)", DB.Model(&WalletMembership{}).Select("id").Where("status = ?", "active")).Select("DISTINCT cycle_id").Order("cycle_id").Limit(limit).Scan(&cycleIDs).Error
	if err != nil {
		return 0, err
	}
	delivered := 0
	for _, cycleID := range cycleIDs {
		var userID int
		err = DB.Transaction(func(tx *gorm.DB) error {
			var cycle WalletMembership
			if err := tx.First(&cycle, cycleID).Error; err != nil {
				return err
			}
			userID = cycle.UserID
			return DeliverWalletMembershipGrantsTx(tx, cycleID, now)
		})
		if err != nil {
			return delivered, err
		}
		refreshUserQuotaCache(userID)
		delivered++
	}
	return delivered, nil
}
