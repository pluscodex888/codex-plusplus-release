package model

import (
	"errors"
	"fmt"
	"time"

	"github.com/QuantumNous/new-api/pkg/walletpoints"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// Membership check-ins are a paid entitlement independent of the legacy
// random check-in switch. The original daily unique key prevents double claims
// when a user purchases membership after a non-member check-in that same day.
func walletMembershipCheckin(userID int, now time.Time) (*Checkin, error) {
	var result *Checkin
	err := DB.Transaction(func(tx *gorm.DB) error {
		if err := lockWalletMembershipUserTx(tx, userID); err != nil {
			return err
		}
		var cycle WalletMembership
		err := tx.Where("user_id = ? AND status = ? AND starts_at <= ? AND ends_at > ?", userID, "active", now.Unix(), now.Unix()).Order("id DESC").First(&cycle).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		date := walletpoints.CheckinDate(now)
		var count int64
		if err := tx.Model(&Checkin{}).Where("user_id = ? AND checkin_date = ?", userID, date).Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			return errors.New("今日已签到")
		}
		rate, err := decimal.NewFromString(cycle.QuotaPerCNY)
		if err != nil || !rate.IsPositive() {
			return errors.New("invalid membership credit snapshot")
		}
		key := fmt.Sprintf("member-checkin:%d:%s", userID, date)
		credit, err := creditWalletUnitsFromSourceTx(tx, userID, "voucher", cycle.CheckinVouchers, "checkin", key, rate, now.Add(walletpoints.VoucherDuration).Unix(), now.Unix())
		if err != nil {
			return err
		}
		result = &Checkin{UserId: userID, CheckinDate: date, QuotaAwarded: int(credit.Quota), VouchersAwarded: cycle.CheckinVouchers, CreatedAt: now.Unix()}
		return tx.Create(result).Error
	})
	if err != nil {
		return nil, err
	}
	if result != nil {
		refreshUserQuotaCache(userID)
	}
	return result, nil
}
