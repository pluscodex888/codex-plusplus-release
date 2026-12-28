package model

import (
	"errors"
	"fmt"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/walletpoints"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const ReferralGiftSource = "referral_recharge"

// New awards use their exact voucher receipt; legacy monetary gifts retain
// the same display denomination as the wallet migration.
func ReferralGiftVoucherTotal(gifts []GiftCredit) (string, error) {
	if len(gifts) == 0 {
		return "0", nil
	}
	rate, err := WalletQuotaPerCNY()
	if err != nil {
		return "", err
	}
	ids := make([]int, 0, len(gifts))
	for _, gift := range gifts {
		ids = append(ids, gift.Id)
	}
	var credits []WalletPointsCredit
	if err := DB.Where("kind = ? AND gift_credit_id IN ?", "voucher", ids).Find(&credits).Error; err != nil {
		return "", err
	}
	units := make(map[int]int64, len(credits))
	for _, credit := range credits {
		units[credit.GiftCreditID] = credit.Units
	}
	total := decimal.Zero
	for _, gift := range gifts {
		if count, ok := units[gift.Id]; ok {
			total = total.Add(decimal.NewFromInt(count))
		} else {
			total = total.Add(decimal.NewFromInt(int64(gift.OriginalQuota)).Div(rate.Mul(decimal.New(7, -3))))
		}
	}
	return total.Round(6).String(), nil
}

// Cash completion records eligibility in its transaction. The agent-system
// lookup and independently idempotent gifts happen after commit.
type ReferralGiftEligibility struct {
	UserID          int    `gorm:"primaryKey;autoIncrement:false"`
	AccountID       string `gorm:"size:128"`
	CrossedAt       int64
	TradeNo         string `gorm:"size:255"`
	Status          string `gorm:"size:32;index"`
	ParentAccountID string `gorm:"size:128"`
	BindingID       string `gorm:"size:64"`
	InviteeGranted  bool
	InviterResult   string `gorm:"size:32"`
	NextAttemptAt   int64  `gorm:"index"`
	RewardVouchers  int64  `gorm:"not null;default:0"`
}

func queueReferralGiftTx(tx *gorm.DB, user *User, topUp *TopUp) error {
	if topUp == nil || topUp.Status != common.TopUpStatusSuccess || !agentCommissionPaymentProvider(topUp.PaymentProvider) {
		return nil
	}
	var existing ReferralGiftEligibility
	err := tx.First(&existing, "user_id = ?", user.Id).Error
	if err == nil {
		return nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	if topUp.WalletVersion == walletpoints.Version {
		if topUp.WalletProduct != "points" {
			return nil
		}
		// The caller holds the wallet user lock. Read the committed credit
		// ledger, not other payment rows that concurrent callbacks may lock.
		var purchases []QuotaTransaction
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("user_id = ? AND source_type = ? AND account_type = ? AND event_type = ? AND source_key LIKE ?", user.Id, "points", QuotaAccountPaid, QuotaEventCredit, "points-purchase:%").Find(&purchases).Error; err != nil {
			return err
		}
		current, previous := false, false
		for _, purchase := range purchases {
			if purchase.SourceKey == "points-purchase:"+topUp.TradeNo {
				current = purchase.QuotaDelta > 0
			} else {
				previous = true
			}
		}
		if !current {
			return errors.New("referral points purchase credit missing")
		}
		status := "pending"
		if previous {
			status = "historical"
		} else if topUp.WalletPoints < 1000 {
			status = "ineligible"
		} else if !operation_setting.GetPaymentSetting().ReferralGiftEnabled {
			status = "disabled"
		}
		return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&ReferralGiftEligibility{UserID: user.Id, AccountID: canonicalAgentQuotaCreditAccount(user), CrossedAt: common.GetTimestamp(), TradeNo: topUp.TradeNo, Status: status, RewardVouchers: 200}).Error
	}
	// Current-read the cash ledger after creditPaidQuotaTx has locked the user.
	// This sees the previous serialized recharge even under MySQL REPEATABLE READ,
	// without locking another callback's top-up row (which could deadlock).
	cashTrades := tx.Model(&TopUp{}).Select("trade_no").Where("user_id = ? AND payment_provider IN ?", user.Id, cashTopUpPaymentProviders)
	var entries []QuotaTransaction
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("user_id = ? AND source_type = ? AND account_type = ? AND event_type = ? AND source_key IN (?)", user.Id, "topup", QuotaAccountPaid, QuotaEventCredit, cashTrades).Find(&entries).Error; err != nil {
		return err
	}
	total, previous := decimal.Zero, decimal.Zero
	for _, entry := range entries {
		// Paid quota represents the credited cash base, excluding handling fees.
		// Cent rounding prevents quota-unit truncation from distorting CNY 10.
		amount := decimal.NewFromInt(int64(entry.QuotaDelta)).Mul(decimal.RequireFromString("7.3")).Div(decimal.NewFromFloat(common.QuotaPerUnit)).Round(2)
		total = total.Add(amount)
		if entry.SourceKey != topUp.TradeNo {
			previous = previous.Add(amount)
		}
	}
	threshold := decimal.NewFromInt(10)
	if !total.GreaterThan(threshold) {
		return nil
	}
	status := "pending"
	if previous.GreaterThan(threshold) {
		status = "historical"
	} else if !operation_setting.GetPaymentSetting().ReferralGiftEnabled {
		status = "disabled"
	}
	return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&ReferralGiftEligibility{UserID: user.Id, AccountID: canonicalAgentQuotaCreditAccount(user), CrossedAt: common.GetTimestamp(), TradeNo: topUp.TradeNo, Status: status}).Error
}

// parentAccount/bindingID must come from the authenticated agent-system API.
// Native New API InviterId and aff codes are not authoritative.
func ApplyReferralGift(userID int, parentAccount, bindingID string, boundAt int64, now time.Time) error {
	var inviteeChanged bool
	err := withDatabaseWriteRetry(func() error {
		return DB.Transaction(func(tx *gorm.DB) error {
			var row ReferralGiftEligibility
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&row, "user_id = ?", userID).Error; err != nil {
				return err
			}
			if row.Status != "pending" {
				return nil
			}
			if parentAccount == "" || boundAt > row.CrossedAt {
				return tx.Model(&row).Update("status", "not_invited").Error
			}
			if parentAccount == row.AccountID || bindingID == "" || boundAt <= 0 {
				return errors.New("invalid authoritative referral")
			}
			if row.BindingID != "" && (row.BindingID != bindingID || row.ParentAccountID != parentAccount) {
				return errors.New("permanent referral changed")
			}
			row.ParentAccountID, row.BindingID = parentAccount, bindingID
			if !row.InviteeGranted {
				if err := creditReferralRewardTx(tx, &row, userID, fmt.Sprintf("invitee:%d", userID), now); err != nil {
					return err
				}
				row.InviteeGranted = true
				inviteeChanged = true
			}
			row.NextAttemptAt = now.Add(time.Minute).Unix()
			return tx.Save(&row).Error
		})
	})
	if inviteeChanged {
		refreshUserQuotaCache(userID)
	}
	if err != nil {
		return err
	}
	var inviterID int
	err = withDatabaseWriteRetry(func() error {
		return DB.Transaction(func(tx *gorm.DB) error {
			var row ReferralGiftEligibility
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&row, "user_id = ?", userID).Error; err != nil {
				return err
			}
			if row.Status != "pending" || !row.InviteeGranted {
				return nil
			}
			parent, err := resolveAgentQuotaCreditUserTx(tx, row.ParentAccountID)
			if errors.Is(err, ErrAgentQuotaCreditAccountNotReady) {
				return nil
			}
			if err != nil {
				return err
			}
			// Serialize the daily cap across invitees and application instances.
			if err := tx.Model(&User{}).Where("id = ?", parent.Id).UpdateColumn("id", parent.Id).Error; err != nil {
				return err
			}
			local := now.In(timedPoolZone)
			midnight := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, timedPoolZone)
			var todaysGifts []GiftCredit
			// A locking read observes the latest committed grants after waiting for
			// the parent lock, even if this transaction has an older read snapshot.
			if err := tx.Select("id").Clauses(clause.Locking{Strength: "UPDATE"}).Where("user_id = ? AND source_type = ? AND source_key LIKE ? AND created_at >= ? AND created_at < ?", parent.Id, ReferralGiftSource, "inviter:%", midnight.Unix(), midnight.AddDate(0, 0, 1).Unix()).Find(&todaysGifts).Error; err != nil {
				return err
			}
			row.InviterResult = "daily_cap"
			if len(todaysGifts) < 6 {
				if err := creditReferralRewardTx(tx, &row, parent.Id, fmt.Sprintf("inviter:%d", userID), now); err != nil {
					return err
				}
				row.InviterResult = "granted"
				inviterID = parent.Id
			}
			row.Status = "complete"
			return tx.Save(&row).Error
		})
	})
	if inviterID > 0 {
		refreshUserQuotaCache(inviterID)
	}
	return err
}

func creditReferralRewardTx(tx *gorm.DB, eligibility *ReferralGiftEligibility, userID int, key string, now time.Time) error {
	expiresAt := now.Add(48 * time.Hour).Unix()
	if eligibility.RewardVouchers > 0 {
		rate, err := WalletQuotaPerCNY()
		if err != nil {
			return err
		}
		_, err = creditWalletUnitsFromSourceTx(tx, userID, "voucher", eligibility.RewardVouchers, ReferralGiftSource, key, rate, expiresAt, now.Unix())
		return err
	}
	// Already queued legacy awards retain their original monetary promise.
	quota := common.QuotaFromFloat(5 * common.QuotaPerUnit / 7.3)
	_, err := creditGiftQuotaAtTx(tx, userID, quota, ReferralGiftSource, key, expiresAt, now.Unix())
	return err
}
