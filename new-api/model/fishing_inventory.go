package model

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"github.com/QuantumNous/new-api/common"
	"math"
	"sort"
	"time"

	"github.com/QuantumNous/new-api/pkg/walletpoints"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var ErrFishingBait = errors.New("insufficient fishing bait")
var ErrFishingInventory = errors.New("insufficient fish inventory")

type FishingBaitLot struct {
	ID        string `json:"id" gorm:"primaryKey;size:64"`
	UserID    int    `json:"-" gorm:"index"`
	CycleID   int64  `json:"membership_id"`
	Period    int    `json:"period"`
	Units     int64  `json:"units"`
	Remaining int64  `json:"remaining"`
	GrantedAt int64  `json:"granted_at"`
	ExpiresAt int64  `json:"expires_at" gorm:"index"`
}
type FishingInventory struct {
	ID        string `json:"id" gorm:"primaryKey;size:64"`
	UserID    int    `json:"-" gorm:"index"`
	DrawID    string `json:"draw_id" gorm:"size:64"`
	GiftID    int    `json:"gift_id"`
	Name      string `json:"name" gorm:"size:100"`
	UnitValue int64  `json:"unit_value"`
	CycleID   int64  `json:"membership_id"`
	ExpiresAt int64  `json:"expires_at" gorm:"index"`
	Quantity  int64  `json:"quantity"`
	Remaining int64  `json:"remaining"`
	CreatedAt int64  `json:"created_at"`
}
type FishingSaleItem struct {
	ID       string `json:"id"`
	Quantity int64  `json:"quantity"`
}
type FishingSale struct {
	ID        string `json:"id" gorm:"primaryKey;size:64"`
	UserID    int    `json:"-" gorm:"index"`
	RequestID string `json:"request_id" gorm:"size:64"`
	ItemsJSON string `json:"-" gorm:"type:text"`
	Digest    string `json:"-" gorm:"size:64"`
	Units     int64  `json:"units"`
	ExpiresAt int64  `json:"expires_at"`
	CreatedAt int64  `json:"created_at"`
}

// Called only under the shared wallet/user row lock. Durable cycle+period keys
// deliver previously due weekly entitlements once, including existing members.
func syncFishingBaitTx(tx *gorm.DB, user int, now time.Time) error {
	cycles := []WalletMembership{}
	if e := tx.Where("user_id = ? AND status = ? AND starts_at <= ? AND ends_at > ? AND lottery_per_period > ?", user, "active", now.Unix(), now.Unix(), 0).Order("id").Find(&cycles).Error; e != nil {
		return e
	}
	for _, cycle := range cycles {
		if cycle.LotteryPerPeriod > 1000000 || cycle.EndsAt <= cycle.StartsAt {
			return ErrWalletMembershipOrder
		}
		// Legacy bait has a reliable membership source; backfill only unknown expiry,
		// never reset the remaining quantity or extend an existing batch.
		if e := tx.Model(&FishingBaitLot{}).Where("user_id = ? AND cycle_id = ? AND (expires_at IS NULL OR expires_at = ?)", user, cycle.ID, 0).Update("expires_at", cycle.EndsAt).Error; e != nil {
			return e
		}
		for period, due := range walletpoints.GrantTimes(time.Unix(cycle.StartsAt, 0)) {
			if due.Unix() > now.Unix() || due.Unix() >= cycle.EndsAt {
				continue
			}
			id := gameVoucherKey("fishing", user, "member-bait", fmt.Sprintf("%d-%d", cycle.ID, period))
			lot := FishingBaitLot{ID: id, UserID: user, CycleID: cycle.ID, Period: period, Units: int64(cycle.LotteryPerPeriod), Remaining: int64(cycle.LotteryPerPeriod), GrantedAt: due.Unix(), ExpiresAt: cycle.EndsAt}
			if e := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&lot).Error; e != nil {
				return e
			}
		}
	}
	return nil
}

// The complete catch inherits the earliest expiry among the bait actually used.
// A later membership renewal cannot make an old bait or fish batch usable again.
func consumeFishingBaitTx(tx *gorm.DB, user int, cost int64, now time.Time) (int64, int64, error) {
	if cost <= 0 || cost > 10000000 {
		return 0, 0, ErrFishingBait
	}
	lots := []FishingBaitLot{}
	if e := tx.Where("user_id = ? AND remaining > ? AND expires_at > ?", user, 0, now.Unix()).Order("expires_at, granted_at, id").Find(&lots).Error; e != nil {
		return 0, 0, e
	}
	needed := cost
	var expiry, cycleID int64
	for _, lot := range lots {
		used := lot.Remaining
		if used > needed {
			used = needed
		}
		if used <= 0 {
			break
		}
		if expiry == 0 {
			expiry = lot.ExpiresAt
			cycleID = lot.CycleID
		}
		lot.Remaining -= used
		needed -= used
		if e := tx.Save(&lot).Error; e != nil {
			return 0, 0, e
		}
	}
	if needed > 0 {
		return 0, 0, ErrFishingBait
	}
	return expiry, cycleID, nil
}

func addFishingInventoryTx(tx *gorm.DB, user int, drawID string, items []FishingPrizeResult, expiry, cycleID int64, now time.Time) error {
	if expiry <= now.Unix() {
		return ErrFishingInventory
	}
	lots := map[int]*FishingInventory{}
	for _, item := range items {
		lot := lots[item.GiftID]
		if lot == nil {
			lot = &FishingInventory{ID: gameVoucherKey("fishing", user, "fish", drawID+"-"+fmt.Sprint(item.GiftID)), UserID: user, DrawID: drawID, GiftID: item.GiftID, Name: item.GiftTitle, UnitValue: item.GiftPrice, CycleID: cycleID, ExpiresAt: expiry, CreatedAt: now.Unix()}
			lots[item.GiftID] = lot
		}
		lot.Quantity++
		lot.Remaining++
	}
	for _, lot := range lots {
		if e := tx.Create(lot).Error; e != nil {
			return e
		}
	}
	return nil
}

type FishingBag struct {
	Bait int64              `json:"bait"`
	Fish []FishingInventory `json:"fish"`
	Next string             `json:"next,omitempty"`
}

func GetFishingBag(user int, now time.Time) (*FishingBag, error) {
	return GetFishingBagPage(user, "", now)
}
func GetFishingBagPage(user int, after string, now time.Time) (*FishingBag, error) {
	if after != "" && len(after) != 64 {
		return nil, ErrFishingInventory
	}
	if user <= 0 {
		return nil, ErrFishingInventory
	}
	result := FishingBag{Fish: []FishingInventory{}}
	started := time.Now()
	e := withDatabaseWriteRetry(func() error {
		return DB.Transaction(func(tx *gorm.DB) error {
			if e := lockWalletMembershipUserTx(tx, user); e != nil {
				return e
			}
			checkedAt := now.Add(time.Since(started))
			if e := syncFishingBaitTx(tx, user, checkedAt); e != nil {
				return e
			}
			if e := tx.Model(&FishingBaitLot{}).Where("user_id = ? AND expires_at > ?", user, checkedAt.Unix()).Select("COALESCE(SUM(remaining), 0)").Scan(&result.Bait).Error; e != nil {
				return e
			}
			query := tx.Where("user_id = ? AND remaining > ? AND expires_at > ?", user, 0, checkedAt.Unix())
			if after != "" {
				query = query.Where("id > ?", after)
			}
			if e := query.Order("id").Limit(201).Find(&result.Fish).Error; e != nil {
				return e
			}
			result.Next = ""
			if len(result.Fish) > 200 {
				result.Fish = result.Fish[:200]
				result.Next = result.Fish[199].ID
			}
			return nil
		})
	})
	return &result, e
}

func SellFishingFish(user int, request string, items []FishingSaleItem, now time.Time) (*FishingSale, error) {
	if user <= 0 || !WalletVoucherStoreEnabled() || !gameVoucherIdentifier.MatchString(request) || len(items) == 0 || len(items) > 100 {
		return nil, ErrFishingInventory
	}
	ordered := append([]FishingSaleItem{}, items...)
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].ID < ordered[j].ID })
	for i, item := range ordered {
		if len(item.ID) != 64 || item.Quantity <= 0 || item.Quantity > 1000000 || (i > 0 && item.ID == ordered[i-1].ID) {
			return nil, ErrFishingInventory
		}
	}
	raw, _ := common.Marshal(ordered)
	digest := fmt.Sprintf("%x", sha256.Sum256(raw))
	key := gameVoucherKey("fishing", user, "sale", request)
	var sale FishingSale
	started := time.Now()
	err := withDatabaseWriteRetry(func() error {
		return DB.Transaction(func(tx *gorm.DB) error {
			if e := lockWalletMembershipUserTx(tx, user); e != nil {
				return e
			}
			sale = FishingSale{}
			e := tx.First(&sale, "id = ? AND user_id = ?", key, user).Error
			if e == nil {
				if sale.Digest != digest {
					return ErrFishingConflict
				}
				return nil
			}
			if !errors.Is(e, gorm.ErrRecordNotFound) {
				return e
			}
			checkedAt := now.Add(time.Since(started))
			var units int64
			for _, item := range ordered {
				var lot FishingInventory
				if e = tx.First(&lot, "id = ? AND user_id = ?", item.ID, user).Error; e != nil {
					return e
				}
				if lot.ExpiresAt <= checkedAt.Unix() || lot.Remaining < item.Quantity || lot.UnitValue <= 0 || lot.UnitValue > math.MaxInt32/item.Quantity {
					return ErrFishingInventory
				}
				amount := lot.UnitValue * item.Quantity
				if units > math.MaxInt32-amount {
					return ErrFishingInventory
				}
				units += amount
				lot.Remaining -= item.Quantity
				if e = tx.Save(&lot).Error; e != nil {
					return e
				}
			}
			rate, e := WalletQuotaPerCNY()
			if e != nil {
				return e
			}
			expiry := now.Add(walletpoints.VoucherDuration).Unix()
			if _, e = creditWalletUnitsFromSourceTx(tx, user, "voucher", units, "fishing_sale", "fishing-sale:"+key, rate, expiry, now.Unix()); e != nil {
				return e
			}
			sale = FishingSale{ID: key, UserID: user, RequestID: request, ItemsJSON: string(raw), Digest: digest, Units: units, ExpiresAt: expiry, CreatedAt: now.Unix()}
			return tx.Create(&sale).Error
		})
	})
	if err != nil {
		return nil, err
	}
	refreshUserQuotaCache(user)
	return &sale, nil
}
func GetFishingSale(user int, request string) (*FishingSale, error) {
	if user <= 0 || !gameVoucherIdentifier.MatchString(request) {
		return nil, ErrFishingInventory
	}
	var sale FishingSale
	e := DB.First(&sale, "id = ? AND user_id = ?", gameVoucherKey("fishing", user, "sale", request), user).Error
	return &sale, e
}
