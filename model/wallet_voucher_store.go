package model

import (
	"errors"
	"fmt"
	"math"
	"os"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/walletpoints"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

var ErrVoucherBalance = errors.New("insufficient store vouchers")
var ErrDoubleCardUnavailable = errors.New("recharge double card unavailable")
var ErrDoubleCardConflict = errors.New("recharge double card payment conflict")

func WalletVoucherStoreEnabled() bool {
	return WalletPointsEnabled() && os.Getenv("WALLET_VOUCHER_STORE_DISABLED") != "true"
}

// Fractional quota stays attached to the original gift lot and its expiry.
// Old monetary buckets remain auditable; they are never duplicated as money.
type WalletVoucherLotState struct {
	GiftCreditID      int    `gorm:"primaryKey;autoIncrement:false"`
	RemainingFraction string `gorm:"type:varchar(96);not null"`
}

type WalletDoubleCard struct {
	ID             int64  `json:"id" gorm:"primaryKey"`
	UserID         int    `json:"-" gorm:"not null;index"`
	RequestKey     string `json:"-" gorm:"type:varchar(128);not null;uniqueIndex"`
	Points         int64  `json:"points" gorm:"not null"`
	VoucherCost    int64  `json:"voucher_cost" gorm:"not null"`
	CreatedAt      int64  `json:"created_at" gorm:"not null"`
	ExpiresAt      int64  `json:"expires_at" gorm:"not null;index"`
	Status         string `json:"status" gorm:"type:varchar(16);not null"`
	OrderKey       string `json:"order_key,omitempty" gorm:"type:varchar(128);not null"`
	ReservedUntil  int64  `json:"reserved_until,omitempty" gorm:"not null"`
	UsedAt         int64  `json:"used_at,omitempty" gorm:"not null"`
	AllocationJSON string `json:"-" gorm:"type:text;not null"`
}

type voucherStoreAllocation struct {
	GiftCreditID int    `json:"gift_credit_id"`
	ExactQuota   string `json:"exact_quota"`
	QuotaRemoved int    `json:"quota_removed"`
}

// Immutable exchange quantities; client prices and multipliers are ignored.
func VoucherDoubleCardProducts() []int64 { return []int64{1000, 10000, 50000, 100000} }

func validDoubleCardPoints(points int64) bool {
	for _, value := range VoucherDoubleCardProducts() {
		if points == value {
			return true
		}
	}
	return false
}

func ValidateWalletDoubleCard(userID int, cardID, price int64, product string, now time.Time) error {
	if cardID == 0 {
		return nil
	}
	if !WalletVoucherStoreEnabled() || product != "points" {
		return ErrDoubleCardUnavailable
	}
	item, err := walletpoints.ProductForPrice(price)
	if err != nil {
		return ErrDoubleCardUnavailable
	}
	var card WalletDoubleCard
	if err := DB.First(&card, "id = ? AND user_id = ?", cardID, userID).Error; err != nil {
		return ErrDoubleCardUnavailable
	}
	if card.Points != item.Points || card.ExpiresAt <= now.Unix() || !(card.Status == "available" || card.Status == "reserved" && card.ReservedUntil <= now.Unix()) {
		return ErrDoubleCardUnavailable
	}
	return nil
}

func voucherLotFractionTx(tx *gorm.DB, userID, giftID int) (decimal.Decimal, error) {
	var state WalletVoucherLotState
	err := tx.First(&state, "gift_credit_id = ?", giftID).Error
	if err == nil {
		return decimal.NewFromString(state.RemainingFraction)
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return decimal.Zero, err
	}
	var credit WalletPointsCredit
	err = tx.Where("user_id = ? AND gift_credit_id = ? AND kind = ?", userID, giftID, "voucher").First(&credit).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return decimal.Zero, nil
	}
	if err != nil {
		return decimal.Zero, err
	}
	return decimal.NewFromString(credit.QuotaRemainder)
}

// User row is locked for the entire exchange, including balance and card mint.
// FEFO spending includes source fractions, so exactly 1000 gifted vouchers can
// buy a 1000-point card without a rounding top-up or fractional balance leak.
func ExchangeVoucherDoubleCard(userID int, points int64, requestID string, now time.Time) (*WalletDoubleCard, error) {
	if !WalletVoucherStoreEnabled() || userID <= 0 || !validDoubleCardPoints(points) || len(requestID) < 16 || len(requestID) > 80 || strings.ContainsAny(requestID, " \t\r\n") {
		return nil, walletpoints.ErrInvalidProduct
	}
	key := fmt.Sprintf("voucher-card:%d:%s", userID, requestID)
	var card WalletDoubleCard
	err := withDatabaseWriteRetry(func() error {
		return DB.Transaction(func(tx *gorm.DB) error {
			if err := lockWalletMembershipUserTx(tx, userID); err != nil {
				return err
			}
			err := tx.Where("request_key = ?", key).First(&card).Error
			if err == nil {
				if card.UserID != userID || card.Points != points {
					return ErrDoubleCardConflict
				}
				return nil
			}
			if !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
			if _, err := expireGiftQuotaTx(tx, userID, now.Unix()); err != nil {
				return err
			}
			var user User
			if err := tx.First(&user, userID).Error; err != nil {
				return err
			}
			if _, err := reconcileGiftQuotaLedgerTx(tx, &user, now.Unix()); err != nil {
				return err
			}
			rate, err := WalletQuotaPerCNY()
			if err != nil {
				return err
			}
			needed := decimal.NewFromInt(points).Mul(rate).Mul(decimal.New(7, -3))
			var credits []GiftCredit
			if err := tx.Where("user_id = ? AND expires_at > ? AND status IN ?", userID, now.Unix(), []string{GiftCreditStatusActive, GiftCreditStatusExhausted}).Order("expires_at, id").Find(&credits).Error; err != nil {
				return err
			}
			allocations := []voucherStoreAllocation{}
			for _, credit := range credits {
				if needed.IsZero() {
					break
				}
				fraction, err := voucherLotFractionTx(tx, userID, credit.Id)
				if err != nil {
					return err
				}
				if fraction.IsNegative() || !fraction.LessThan(decimal.NewFromInt(1)) {
					return errors.New("invalid voucher fraction")
				}
				available := decimal.NewFromInt(int64(credit.RemainingQuota)).Add(fraction)
				if !available.IsPositive() {
					continue
				}
				used := decimal.Min(available, needed)
				after := available.Sub(used)
				whole := after.Floor().IntPart()
				if whole < 0 || whole > math.MaxInt32 || whole > int64(credit.RemainingQuota) {
					return errors.New("invalid voucher balance range")
				}
				removed := credit.RemainingQuota - int(whole)
				status := GiftCreditStatusActive
				if whole == 0 {
					status = GiftCreditStatusExhausted
				}
				if err := tx.Model(&credit).Updates(map[string]any{"remaining_quota": whole, "status": status, "revision": credit.Revision + 1, "updated_at": now.Unix()}).Error; err != nil {
					return err
				}
				state := WalletVoucherLotState{GiftCreditID: credit.Id, RemainingFraction: after.Sub(decimal.NewFromInt(whole)).String()}
				if err := tx.Save(&state).Error; err != nil {
					return err
				}
				user.GiftQuota -= removed
				user.Quota -= removed
				if err := appendQuotaTransactionTx(tx, &user, QuotaAccountGift, QuotaEventDebit, -removed, "voucher_card", key, credit.Id, 0, credit.ExpiresAt, now.Unix()); err != nil {
					return err
				}
				allocations = append(allocations, voucherStoreAllocation{credit.Id, used.String(), removed})
				needed = needed.Sub(used)
			}
			if needed.IsPositive() {
				return ErrVoucherBalance
			} // all partial writes roll back
			if user.GiftQuota < 0 || user.Quota < user.PaidQuota {
				return errors.New("voucher ledger mismatch")
			}
			next, err := nextGiftExpiryTx(tx, userID)
			if err != nil {
				return err
			}
			if err := tx.Model(&user).Updates(map[string]any{"gift_quota": user.GiftQuota, "quota": user.Quota, "gift_quota_expires_at": next}).Error; err != nil {
				return err
			}
			raw, err := common.Marshal(allocations)
			if err != nil {
				return err
			}
			card = WalletDoubleCard{UserID: userID, RequestKey: key, Points: points, VoucherCost: points, CreatedAt: now.Unix(), ExpiresAt: now.Add(7 * 24 * time.Hour).Unix(), Status: "available", AllocationJSON: string(raw)}
			return tx.Create(&card).Error
		})
	})
	if err != nil {
		return nil, err
	}
	refreshUserQuotaCache(userID)
	return &card, nil
}

func ReserveWalletDoubleCardTx(tx *gorm.DB, order *TopUp, now time.Time) error {
	if order.WalletDoubleCardID == 0 {
		return nil
	}
	if !WalletVoucherStoreEnabled() || order.WalletProduct != "points" {
		return ErrDoubleCardUnavailable
	}
	if err := lockWalletMembershipUserTx(tx, order.UserId); err != nil {
		return err
	}
	var card WalletDoubleCard
	if err := tx.First(&card, "id = ? AND user_id = ?", order.WalletDoubleCardID, order.UserId).Error; err != nil {
		return ErrDoubleCardUnavailable
	}
	if card.Points != order.WalletPoints || card.ExpiresAt <= now.Unix() || card.Status == "used" || (card.Status == "reserved" && card.ReservedUntil > now.Unix()) {
		return ErrDoubleCardUnavailable
	}
	if card.Status != "available" && card.Status != "reserved" {
		return ErrDoubleCardUnavailable
	}
	until := now.Add(30 * time.Minute).Unix()
	if card.ExpiresAt < until {
		until = card.ExpiresAt
	}
	order.WalletDoubleUntil = until
	order.WalletPoints *= 2
	order.WalletVouchers *= 2
	return tx.Model(&card).Updates(map[string]any{"status": "reserved", "order_key": order.TradeNo, "reserved_until": until}).Error
}

func ConsumeWalletDoubleCardTx(tx *gorm.DB, order *TopUp, now time.Time) error {
	if order.WalletDoubleCardID == 0 {
		return nil
	}
	var card WalletDoubleCard
	if err := tx.First(&card, "id = ? AND user_id = ?", order.WalletDoubleCardID, order.UserId).Error; err != nil {
		return ErrDoubleCardConflict
	}
	paidAt, err := time.Parse(time.RFC3339Nano, order.PaymentPaidAt)
	if err != nil || card.OrderKey != order.TradeNo || card.Status != "reserved" || order.WalletPoints != 2*card.Points || paidAt.Unix() < order.CreateTime || paidAt.Unix() >= order.WalletDoubleUntil {
		return ErrDoubleCardConflict
	}
	return tx.Model(&card).Updates(map[string]any{"status": "used", "used_at": now.Unix()}).Error
}

func ReleaseWalletDoubleCardTx(tx *gorm.DB, order *TopUp) error {
	if order.WalletDoubleCardID == 0 {
		return nil
	}
	// Only a terminal failed/canceled order releases immediately. Locally expired
	// orders keep their bounded reservation; a signed late paid receipt can win
	// only while this card still belongs to that order, never after reuse.
	if order.Status == common.TopUpStatusPending || order.Status == common.TopUpStatusSuccess || order.Status == common.TopUpStatusExpired {
		return nil
	}
	if err := lockWalletMembershipUserTx(tx, order.UserId); err != nil {
		return err
	}
	return tx.Model(&WalletDoubleCard{}).Where("id = ? AND user_id = ? AND order_key = ? AND status = ?", order.WalletDoubleCardID, order.UserId, order.TradeNo, "reserved").Updates(map[string]any{"status": "available", "order_key": "", "reserved_until": 0}).Error
}
