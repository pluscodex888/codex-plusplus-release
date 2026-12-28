package model

import (
	"errors"
	"fmt"
	"net/mail"
	"regexp"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/walletpoints"
	"gorm.io/gorm"
)

var walletGiftRequestID = regexp.MustCompile(`^[a-zA-Z0-9-]{16,64}$`)

// GiftGoldMembershipByEmail preserves the existing gold-only CLI contract.
func GiftGoldMembershipByEmail(actorID int, email, requestID string, now time.Time) (*WalletMembership, error) {
	return GiftMembershipByEmail(actorID, email, "gold", requestID, now)
}

// GiftMembershipByEmail grants seven days of rights and one quarter of the
// plan's opening points, without automatic vouchers. Actor and idempotency key
// are durable in OrderKey even if the independent operation log is unavailable.
func GiftMembershipByEmail(actorID int, email, planCode, requestID string, now time.Time) (*WalletMembership, error) {
	plan, err := walletpoints.PlanByCode(planCode)
	if err != nil {
		return nil, err
	}
	email = strings.ToLower(strings.TrimSpace(email))
	address, err := mail.ParseAddress(email)
	if actorID <= 0 || err != nil || address.Address != email || len(email) > 254 || !walletGiftRequestID.MatchString(requestID) {
		return nil, errors.New("invalid gift email or request ID")
	}
	key := fmt.Sprintf("admin-gift:%d:%s", actorID, requestID)
	var result WalletMembership
	err = DB.Transaction(func(tx *gorm.DB) error {
		var users []User
		if err := tx.Select("id", "status").Where("LOWER(email) = ?", email).Limit(2).Find(&users).Error; err != nil {
			return err
		}
		if len(users) != 1 || users[0].Status != common.UserStatusEnabled {
			return errors.New("邮箱没有唯一的有效账户")
		}
		userID := users[0].Id
		if err := lockWalletMembershipUserTx(tx, userID); err != nil {
			return err
		}
		err := tx.Where("order_key = ?", key).First(&result).Error
		if err == nil {
			if result.UserID != userID || result.PlanCode != plan.Code {
				return errors.New("gift request conflicts with original recipient or membership tier")
			}
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		active, err := hasActiveWalletMembershipTx(tx, userID, now.Unix())
		if err != nil {
			return err
		}
		if active {
			return ErrWalletMembershipActive
		}
		var pending int64
		if err := tx.Model(&WalletMembershipSlot{}).Where("user_id = ? AND reserved_until > ?", userID, now.Unix()).Count(&pending).Error; err != nil {
			return err
		}
		if pending > 0 {
			return ErrWalletMembershipPending
		}
		rate, err := WalletQuotaPerCNY()
		if err != nil {
			return err
		}
		result = WalletMembership{UserID: userID, OrderKey: key, PlanCode: plan.Code, PolicyVersion: "admin-gift-7d-v2", StartsAt: now.Unix(), EndsAt: now.Add(7 * 24 * time.Hour).Unix(), Status: "active", Points: plan.Points / 4, CheckinVouchers: plan.CheckinVouchers, LotteryPerPeriod: plan.LotteryPerPeriod, QuotaPerCNY: rate.String()}
		if err := tx.Create(&result).Error; err != nil {
			return err
		}
		grant := WalletMembershipGrant{CycleID: result.ID, UserID: userID, Kind: "points", Units: result.Points, DueAt: now.Unix()}
		if err := tx.Create(&grant).Error; err != nil {
			return err
		}
		return DeliverWalletMembershipGrantsTx(tx, result.ID, now)
	})
	if err == nil {
		refreshUserQuotaCache(result.UserID)
	}
	return &result, err
}
