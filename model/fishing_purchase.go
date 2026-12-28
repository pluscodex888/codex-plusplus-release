package model

import (
	"errors"
	"math"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

const FishingBaitUnitPrice int64 = 350
const FishingBaitPurchaseLimit int64 = 1000

var ErrFishingMembership = errors.New("active membership required to buy fishing bait")

// A durable receipt and its bait lot are committed with the voucher debit.
type FishingPurchase struct {
	ID          string `json:"id" gorm:"primaryKey;size:64"`
	UserID      int    `json:"-" gorm:"index"`
	RequestID   string `json:"request_id" gorm:"size:64"`
	Quantity    int64  `json:"quantity"`
	UnitPrice   int64  `json:"unit_price"`
	Cost        int64  `json:"cost"`
	CycleID     int64  `json:"membership_id"`
	ExpiresAt   int64  `json:"expires_at"`
	CreatedAt   int64  `json:"created_at"`
	Allocations string `json:"-" gorm:"type:text"`
	QuotaPerCNY string `json:"-" gorm:"size:80"`
}

func BuyFishingBait(userID int, request string, quantity int64, now time.Time) (*FishingPurchase, error) {
	if !WalletVoucherStoreEnabled() || userID <= 0 || !gameVoucherIdentifier.MatchString(request) || quantity < 1 || quantity > FishingBaitPurchaseLimit {
		return nil, ErrGameVoucherInput
	}
	key := gameVoucherKey("fishing", userID, "purchase", request)
	var receipt FishingPurchase
	started := time.Now()
	err := withDatabaseWriteRetry(func() error {
		return DB.Transaction(func(tx *gorm.DB) error {
			if err := lockWalletMembershipUserTx(tx, userID); err != nil {
				return err
			}
			receipt = FishingPurchase{}
			err := tx.First(&receipt, "id = ? AND user_id = ?", key, userID).Error
			if err == nil {
				if receipt.Quantity != quantity {
					return ErrFishingConflict
				}
				return nil
			}
			if !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
			checkedAt := now.Add(time.Since(started))
			var member WalletMembership
			err = tx.Where("user_id = ? AND status = ? AND starts_at <= ? AND ends_at > ?", userID, "active", checkedAt.Unix(), checkedAt.Unix()).Order("ends_at, id").First(&member).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrFishingMembership
			}
			if err != nil {
				return err
			}
			rate, err := WalletQuotaPerCNY()
			if err != nil {
				return err
			}
			cost := quantity * FishingBaitUnitPrice
			needed := decimal.NewFromInt(cost).Mul(rate).Mul(decimal.New(7, -3))
			if !needed.IsPositive() || needed.GreaterThan(decimal.NewFromInt(math.MaxInt32)) {
				return ErrGameVoucherInput
			}
			user, err := loadGameVoucherUserTx(tx, userID, checkedAt.Unix())
			if err != nil {
				return err
			}
			var lots []GiftCredit
			if err = tx.Where("user_id = ? AND expires_at > ? AND status IN ?", userID, checkedAt.Unix(), []string{GiftCreditStatusActive, GiftCreditStatusExhausted}).Order("expires_at, id").Find(&lots).Error; err != nil {
				return err
			}
			allocations := []gameVoucherAllocation{}
			for _, lot := range lots {
				if needed.IsZero() {
					break
				}
				available, err := gameVoucherLotValueTx(tx, userID, &lot)
				if err != nil {
					return err
				}
				used := decimal.Min(available, needed)
				if !used.IsPositive() {
					continue
				}
				if err = changeGameVoucherLotTx(tx, user, &lot, available.Sub(used), "fishing_bait_purchase", key, checkedAt.Unix()); err != nil {
					return err
				}
				allocations = append(allocations, gameVoucherAllocation{lot.Id, used.String(), lot.ExpiresAt})
				needed = needed.Sub(used)
			}
			if needed.IsPositive() {
				return ErrVoucherBalance
			}
			if err = saveGameVoucherUserTx(tx, user); err != nil {
				return err
			}
			raw, err := common.Marshal(allocations)
			if err != nil {
				return err
			}
			receipt = FishingPurchase{ID: key, UserID: userID, RequestID: request, Quantity: quantity, UnitPrice: FishingBaitUnitPrice, Cost: cost, CycleID: member.ID, ExpiresAt: member.EndsAt, CreatedAt: checkedAt.Unix(), Allocations: string(raw), QuotaPerCNY: rate.String()}
			if err = tx.Create(&receipt).Error; err != nil {
				return err
			}
			// Purchased bait follows the original membership, never a later renewal.
			// Pool income is booked only when drawing, not again at purchase.
			return tx.Create(&FishingBaitLot{ID: key, UserID: userID, CycleID: member.ID, Period: -1, Units: quantity, Remaining: quantity, GrantedAt: checkedAt.Unix(), ExpiresAt: member.EndsAt}).Error
		})
	})
	if err != nil {
		return nil, err
	}
	refreshUserQuotaCache(userID)
	return &receipt, nil
}

func GetFishingPurchase(user int, request string) (*FishingPurchase, error) {
	if user <= 0 || !gameVoucherIdentifier.MatchString(request) {
		return nil, ErrGameVoucherInput
	}
	var receipt FishingPurchase
	err := DB.First(&receipt, "id = ? AND user_id = ?", gameVoucherKey("fishing", user, "purchase", request), user).Error
	return &receipt, err
}
