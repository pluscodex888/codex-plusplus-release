package model

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
	"regexp"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

var (
	ErrGameVoucherInput    = errors.New("invalid game voucher request")
	ErrGameVoucherConflict = errors.New("game voucher idempotency conflict")
	ErrGameVoucherClosed   = errors.New("game voucher round or reservation is closed")
	gameVoucherIdentifier  = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,80}$`)
)

// Frozen value is removed from GiftCredit's spendable balance in the same
// transaction as this record. It is NOT a second spendable wallet.
type GameVoucherHold struct {
	ID             string `json:"id" gorm:"type:varchar(64);primaryKey"`
	AppID          string `json:"app_id" gorm:"type:varchar(80);not null;index"`
	UserID         int    `json:"user_id" gorm:"not null;index"`
	RoundID        string `json:"round_id" gorm:"type:varchar(80);not null"`
	RoundKey       string `json:"-" gorm:"type:varchar(64);not null;index"`
	RequestID      string `json:"request_id" gorm:"type:varchar(80);not null"`
	Units          int64  `json:"units" gorm:"not null"`
	Status         string `json:"status" gorm:"type:varchar(16);not null"`
	QuotaPerCNY    string `json:"-" gorm:"type:varchar(64);not null"`
	Allocations    string `json:"-" gorm:"type:text;not null"`
	EarliestExpiry int64  `json:"earliest_expiry" gorm:"not null"`
	CreatedAt      int64  `json:"created_at" gorm:"not null"`
	UpdatedAt      int64  `json:"updated_at" gorm:"not null"`
}

// One user/round closes atomically with all its holds. A late reserve is
// rejected even if it arrives after a settlement timeout/retry.
type GameVoucherRound struct {
	ID                 string `json:"id" gorm:"type:varchar(64);primaryKey"`
	AppID              string `json:"app_id" gorm:"type:varchar(80);not null"`
	UserID             int    `json:"user_id" gorm:"not null;index"`
	RoundID            string `json:"round_id" gorm:"type:varchar(80);not null"`
	Status             string `json:"status" gorm:"type:varchar(16);not null"`
	QuotaPerCNY        string `json:"-" gorm:"type:varchar(64);not null"`
	SettlementID       string `json:"settlement_id" gorm:"type:varchar(80);not null"`
	StakeUnits         int64  `json:"stake_units" gorm:"not null"`
	PayoutUnits        int64  `json:"payout_units" gorm:"not null"`
	ExpiredPayoutUnits int64  `json:"expired_payout_units" gorm:"not null"`
	EarliestExpiry     int64  `json:"earliest_expiry" gorm:"not null"`
	UpdatedAt          int64  `json:"updated_at" gorm:"not null"`
}

type gameVoucherAllocation struct {
	GiftCreditID int    `json:"gift_credit_id"`
	ExactQuota   string `json:"exact_quota"`
	ExpiresAt    int64  `json:"expires_at"`
}

type GameVoucherReserveRequest struct {
	UserID    int    `json:"user_id"`
	RoundID   string `json:"round_id"`
	RequestID string `json:"request_id"`
	Units     int64  `json:"units"`
}

type GameVoucherSettleRequest struct {
	UserID    int    `json:"user_id"`
	RoundID   string `json:"round_id"`
	RequestID string `json:"request_id"`
	// Total return INCLUDING any returned stake, never an extra stake refund.
	PayoutUnits int64 `json:"payout_units"`
	// Caller must reconcile every accepted hold before closing the round.
	StakeUnits int64 `json:"stake_units"`
}

func gameVoucherKey(app string, user int, kind, key string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%s/%d/%s/%s", app, user, kind, key))))
}

func validGameVoucherRequest(app string, user int, round, request string) bool {
	return WalletVoucherStoreEnabled() && user > 0 && gameVoucherIdentifier.MatchString(app) && gameVoucherIdentifier.MatchString(round) && gameVoucherIdentifier.MatchString(request)
}

func loadGameVoucherUserTx(tx *gorm.DB, userID int, now int64) (*User, error) {
	if _, err := expireGiftQuotaTx(tx, userID, now); err != nil {
		return nil, err
	}
	var user User
	if err := tx.First(&user, userID).Error; err != nil {
		return nil, err
	}
	if _, err := reconcileGiftQuotaLedgerTx(tx, &user, now); err != nil {
		return nil, err
	}
	return &user, nil
}

// Must hold the shared wallet user lock; exchange/expiry use the same lock.
// Fractions are stored on the original lot to avoid rounding leaks on cancel.
func changeGameVoucherLotTx(tx *gorm.DB, user *User, lot *GiftCredit, exact decimal.Decimal, source, key string, now int64) error {
	whole := exact.Floor().IntPart()
	if exact.IsNegative() || whole > math.MaxInt32 {
		return ErrGameVoucherInput
	}
	delta := int(whole) - lot.RemainingQuota
	if int64(user.Quota)+int64(delta) > math.MaxInt32 || user.GiftQuota+delta < 0 || user.Quota+delta < user.PaidQuota {
		return errors.New("game voucher ledger range mismatch")
	}
	status := GiftCreditStatusActive
	if whole == 0 {
		status = GiftCreditStatusExhausted
	}
	if err := tx.Model(lot).Updates(map[string]any{"remaining_quota": whole, "status": status, "revision": lot.Revision + 1, "updated_at": now}).Error; err != nil {
		return err
	}
	state := WalletVoucherLotState{GiftCreditID: lot.Id, RemainingFraction: exact.Sub(decimal.NewFromInt(whole)).String()}
	if err := tx.Save(&state).Error; err != nil {
		return err
	}
	user.GiftQuota += delta
	user.Quota += delta
	event := QuotaEventDebit
	if delta >= 0 {
		event = QuotaEventRefund
	}
	return appendQuotaTransactionTx(tx, user, QuotaAccountGift, event, delta, source, key, lot.Id, 0, lot.ExpiresAt, now)
}

func saveGameVoucherUserTx(tx *gorm.DB, user *User) error {
	next, err := nextGiftExpiryTx(tx, user.Id)
	if err != nil {
		return err
	}
	return tx.Model(user).Updates(map[string]any{"gift_quota": user.GiftQuota, "quota": user.Quota, "gift_quota_expires_at": next}).Error
}

func gameVoucherLotValueTx(tx *gorm.DB, userID int, lot *GiftCredit) (decimal.Decimal, error) {
	fraction, err := voucherLotFractionTx(tx, userID, lot.Id)
	if err != nil {
		return decimal.Zero, err
	}
	if fraction.IsNegative() || !fraction.LessThan(decimal.NewFromInt(1)) || lot.RemainingQuota < 0 {
		return decimal.Zero, errors.New("invalid voucher lot")
	}
	return decimal.NewFromInt(int64(lot.RemainingQuota)).Add(fraction), nil
}

func ReserveGameVouchers(app string, req GameVoucherReserveRequest, now time.Time) (*GameVoucherHold, error) {
	if !validGameVoucherRequest(app, req.UserID, req.RoundID, req.RequestID) || req.Units <= 0 || req.Units > math.MaxInt32 {
		return nil, ErrGameVoucherInput
	}
	id := gameVoucherKey(app, req.UserID, "hold", req.RequestID)
	roundKey := gameVoucherKey(app, req.UserID, "round", req.RoundID)
	var hold GameVoucherHold
	err := withDatabaseWriteRetry(func() error {
		return DB.Transaction(func(tx *gorm.DB) error {
			if err := lockWalletMembershipUserTx(tx, req.UserID); err != nil {
				return err
			}
			hold = GameVoucherHold{}
			err := tx.First(&hold, "id = ?", id).Error
			if err == nil {
				if hold.RoundID != req.RoundID || hold.Units != req.Units {
					return ErrGameVoucherConflict
				}
				return nil // current state also covers cancel-before-reserve tombstones
			}
			if !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
			var round GameVoucherRound
			err = tx.First(&round, "id = ?", roundKey).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				rate, err := WalletQuotaPerCNY()
				if err != nil {
					return err
				}
				round = GameVoucherRound{ID: roundKey, AppID: app, UserID: req.UserID, RoundID: req.RoundID, Status: "open", QuotaPerCNY: rate.String(), UpdatedAt: now.Unix()}
				if err := tx.Create(&round).Error; err != nil {
					return err
				}
			} else if err != nil {
				return err
			}
			if round.Status != "open" {
				return ErrGameVoucherClosed
			}
			var heldUnits int64
			if err := tx.Model(&GameVoucherHold{}).Where("round_key = ? AND status = ?", roundKey, "held").Select("COALESCE(SUM(units), 0)").Scan(&heldUnits).Error; err != nil {
				return err
			}
			if heldUnits < 0 || heldUnits > math.MaxInt32-req.Units {
				return ErrGameVoucherInput
			}
			rate, err := decimal.NewFromString(round.QuotaPerCNY)
			if err != nil || !rate.IsPositive() {
				return ErrGameVoucherInput
			}
			needed := decimal.NewFromInt(req.Units).Mul(rate).Mul(decimal.New(7, -3))
			if needed.GreaterThan(decimal.NewFromInt(math.MaxInt32)) {
				return ErrGameVoucherInput
			}
			user, err := loadGameVoucherUserTx(tx, req.UserID, now.Unix())
			if err != nil {
				return err
			}
			var lots []GiftCredit
			if err := tx.Where("user_id = ? AND expires_at > ? AND status IN ?", req.UserID, now.Unix(), []string{GiftCreditStatusActive, GiftCreditStatusExhausted}).Order("expires_at, id").Find(&lots).Error; err != nil {
				return err
			}
			allocations := []gameVoucherAllocation{}
			for _, lot := range lots {
				if needed.IsZero() {
					break
				}
				available, err := gameVoucherLotValueTx(tx, req.UserID, &lot)
				if err != nil {
					return err
				}
				used := decimal.Min(available, needed)
				if !used.IsPositive() {
					continue
				}
				if err := changeGameVoucherLotTx(tx, user, &lot, available.Sub(used), "game_freeze", id, now.Unix()); err != nil {
					return err
				}
				allocations = append(allocations, gameVoucherAllocation{lot.Id, used.String(), lot.ExpiresAt})
				needed = needed.Sub(used)
			}
			if needed.IsPositive() {
				return ErrVoucherBalance
			} // rollback all lots
			if err := saveGameVoucherUserTx(tx, user); err != nil {
				return err
			}
			raw, err := common.Marshal(allocations)
			if err != nil {
				return err
			}
			hold = GameVoucherHold{ID: id, AppID: app, UserID: req.UserID, RoundID: req.RoundID, RoundKey: roundKey, RequestID: req.RequestID, Units: req.Units, Status: "held", QuotaPerCNY: rate.String(), Allocations: string(raw), EarliestExpiry: allocations[0].ExpiresAt, CreatedAt: now.Unix(), UpdatedAt: now.Unix()}
			return tx.Create(&hold).Error
		})
	})
	if err != nil {
		return nil, err
	}
	refreshUserQuotaCache(req.UserID)
	return &hold, nil
}

// A cancellation carries the original reserve parameters. Missing holds get a
// durable tombstone, preventing a delayed original request from freezing later.
func CancelGameVouchers(app string, req GameVoucherReserveRequest, now time.Time) (*GameVoucherHold, error) {
	if !validGameVoucherRequest(app, req.UserID, req.RoundID, req.RequestID) || req.Units <= 0 || req.Units > math.MaxInt32 {
		return nil, ErrGameVoucherInput
	}
	id := gameVoucherKey(app, req.UserID, "hold", req.RequestID)
	var hold GameVoucherHold
	err := withDatabaseWriteRetry(func() error {
		return DB.Transaction(func(tx *gorm.DB) error {
			if err := lockWalletMembershipUserTx(tx, req.UserID); err != nil {
				return err
			}
			hold = GameVoucherHold{}
			err := tx.First(&hold, "id = ?", id).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				hold = GameVoucherHold{ID: id, AppID: app, UserID: req.UserID, RoundID: req.RoundID, RoundKey: gameVoucherKey(app, req.UserID, "round", req.RoundID), RequestID: req.RequestID, Units: req.Units, Status: "canceled", Allocations: "[]", CreatedAt: now.Unix(), UpdatedAt: now.Unix()}
				return tx.Create(&hold).Error
			}
			if err != nil {
				return err
			}
			if hold.RoundID != req.RoundID || hold.Units != req.Units {
				return ErrGameVoucherConflict
			}
			if hold.Status == "canceled" {
				return nil
			}
			if hold.Status != "held" {
				return ErrGameVoucherClosed
			}
			user, err := loadGameVoucherUserTx(tx, req.UserID, now.Unix())
			if err != nil {
				return err
			}
			var allocations []gameVoucherAllocation
			if err := common.UnmarshalJsonStr(hold.Allocations, &allocations); err != nil {
				return err
			}
			for _, allocation := range allocations {
				// Expired frozen amounts never become spendable again. The exact
				// expired amount and original expiry remain in the immutable hold.
				if allocation.ExpiresAt <= now.Unix() {
					continue
				}
				var lot GiftCredit
				if err := tx.First(&lot, "id = ? AND user_id = ?", allocation.GiftCreditID, req.UserID).Error; err != nil {
					return err
				}
				if lot.ExpiresAt != allocation.ExpiresAt || lot.Status == GiftCreditStatusExpired {
					return errors.New("game voucher source lot changed")
				}
				available, err := gameVoucherLotValueTx(tx, req.UserID, &lot)
				if err != nil {
					return err
				}
				amount, err := decimal.NewFromString(allocation.ExactQuota)
				if err != nil || !amount.IsPositive() {
					return ErrGameVoucherInput
				}
				if err := changeGameVoucherLotTx(tx, user, &lot, available.Add(amount), "game_unfreeze", id, now.Unix()); err != nil {
					return err
				}
			}
			if err := saveGameVoucherUserTx(tx, user); err != nil {
				return err
			}
			hold.Status, hold.UpdatedAt = "canceled", now.Unix()
			return tx.Save(&hold).Error
		})
	})
	if err != nil {
		return nil, err
	}
	refreshUserQuotaCache(req.UserID)
	return &hold, nil
}

func SettleGameVouchers(app string, req GameVoucherSettleRequest, now time.Time) (*GameVoucherRound, error) {
	if !validGameVoucherRequest(app, req.UserID, req.RoundID, req.RequestID) || req.PayoutUnits < 0 || req.PayoutUnits > math.MaxInt32 || req.StakeUnits <= 0 || req.StakeUnits > math.MaxInt32 {
		return nil, ErrGameVoucherInput
	}
	key := gameVoucherKey(app, req.UserID, "round", req.RoundID)
	var round GameVoucherRound
	err := withDatabaseWriteRetry(func() error {
		return DB.Transaction(func(tx *gorm.DB) error {
			if err := lockWalletMembershipUserTx(tx, req.UserID); err != nil {
				return err
			}
			round = GameVoucherRound{}
			if err := tx.First(&round, "id = ?", key).Error; err != nil {
				return err
			}
			if round.Status == "settled" {
				if round.SettlementID != req.RequestID || round.PayoutUnits != req.PayoutUnits || round.StakeUnits != req.StakeUnits {
					return ErrGameVoucherConflict
				}
				return nil
			}
			if round.Status != "open" {
				return ErrGameVoucherClosed
			}
			var holds []GameVoucherHold
			if err := tx.Where("round_key = ? AND status = ?", key, "held").Find(&holds).Error; err != nil {
				return err
			}
			var stake, expiry int64
			for _, hold := range holds {
				if hold.Units <= 0 || stake > math.MaxInt32-hold.Units {
					return ErrGameVoucherInput
				}
				stake += hold.Units
				if expiry == 0 || hold.EarliestExpiry < expiry {
					expiry = hold.EarliestExpiry
				}
			}
			if stake != req.StakeUnits || expiry <= 0 {
				return ErrGameVoucherConflict
			}
			if _, err := loadGameVoucherUserTx(tx, req.UserID, now.Unix()); err != nil {
				return err
			}
			rate, err := decimal.NewFromString(round.QuotaPerCNY)
			if err != nil || !rate.IsPositive() {
				return ErrGameVoucherInput
			}
			if req.PayoutUnits > 0 && expiry > now.Unix() {
				if _, err := creditWalletUnitsFromSourceTx(tx, req.UserID, "voucher", req.PayoutUnits, "game_payout", "game:"+key, rate, expiry, now.Unix()); err != nil {
					return err
				}
			} else if req.PayoutUnits > 0 {
				// Do not call creditGiftQuotaAtTx with an elapsed expiry: that legacy
				// helper intentionally supplies a new default expiry in that case.
				round.ExpiredPayoutUnits = req.PayoutUnits
			}
			if err := tx.Model(&GameVoucherHold{}).Where("round_key = ? AND status = ?", key, "held").Updates(map[string]any{"status": "settled", "updated_at": now.Unix()}).Error; err != nil {
				return err
			}
			round.Status, round.SettlementID = "settled", req.RequestID
			round.StakeUnits, round.PayoutUnits, round.EarliestExpiry, round.UpdatedAt = stake, req.PayoutUnits, expiry, now.Unix()
			return tx.Save(&round).Error
		})
	})
	if err != nil {
		return nil, err
	}
	refreshUserQuotaCache(req.UserID)
	return &round, nil
}

func GetGameVoucherHold(app string, userID int, requestID string) (*GameVoucherHold, error) {
	if !validGameVoucherRequest(app, userID, "query", requestID) {
		return nil, ErrGameVoucherInput
	}
	var hold GameVoucherHold
	err := DB.First(&hold, "id = ?", gameVoucherKey(app, userID, "hold", requestID)).Error
	return &hold, err
}

func GetGameVoucherRound(app string, userID int, roundID string) (*GameVoucherRound, error) {
	if !validGameVoucherRequest(app, userID, roundID, "query") {
		return nil, ErrGameVoucherInput
	}
	var round GameVoucherRound
	err := DB.First(&round, "id = ?", gameVoucherKey(app, userID, "round", roundID)).Error
	return &round, err
}

type GameVoucherBalance struct {
	AvailableUnits int64 `json:"available_units"`
	FrozenUnits    int64 `json:"frozen_units"`
}

func GetGameVoucherBalance(app string, userID int, now time.Time) (*GameVoucherBalance, error) {
	if !validGameVoucherRequest(app, userID, "balance", "query") {
		return nil, ErrGameVoucherInput
	}
	var result GameVoucherBalance
	err := withDatabaseWriteRetry(func() error {
		return DB.Transaction(func(tx *gorm.DB) error {
			if err := lockWalletMembershipUserTx(tx, userID); err != nil {
				return err
			}
			if _, err := loadGameVoucherUserTx(tx, userID, now.Unix()); err != nil {
				return err
			}
			var lots []GiftCredit
			if err := tx.Where("user_id = ? AND expires_at > ? AND status IN ?", userID, now.Unix(), []string{GiftCreditStatusActive, GiftCreditStatusExhausted}).Find(&lots).Error; err != nil {
				return err
			}
			total := decimal.Zero
			for _, lot := range lots {
				amount, err := gameVoucherLotValueTx(tx, userID, &lot)
				if err != nil {
					return err
				}
				total = total.Add(amount)
			}
			rate, err := WalletQuotaPerCNY()
			if err != nil {
				return err
			}
			// DivRound can round an almost-integer up; integer division truncation
			// must never promise more spendable units than can be frozen exactly.
			units, _ := total.QuoRem(rate.Mul(decimal.New(7, -3)), 0)
			if units.GreaterThan(decimal.NewFromInt(math.MaxInt32)) {
				return ErrGameVoucherInput
			}
			result.AvailableUnits = units.IntPart()
			return tx.Model(&GameVoucherHold{}).Where("user_id = ? AND status = ?", userID, "held").Select("COALESCE(SUM(units), 0)").Scan(&result.FrozenUnits).Error
		})
	})
	if err != nil {
		return nil, err
	}
	return &result, nil
}
