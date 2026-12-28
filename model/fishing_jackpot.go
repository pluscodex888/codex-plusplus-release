package model

import (
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/fishing"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// One shared account. Income is bait's book value, NOT recharge revenue.
type FishingJackpot struct {
	ID        int   `json:"id" gorm:"primaryKey;autoIncrement:false"`
	Enabled   bool  `json:"enabled"`
	Version   int64 `json:"version"`
	Balance   int64 `json:"balance"`
	Income    int64 `json:"income"`
	Awards    int64 `json:"awards"`
	Profit    int64 `json:"profit"`
	Bait      int64 `json:"bait"`
	Catches   int64 `json:"catches"`
	UpdatedAt int64 `json:"updated_at"`
}
type FishingJackpotEntry struct {
	ID             int64  `json:"id" gorm:"primaryKey"`
	DrawID         string `json:"draw_id" gorm:"size:64;uniqueIndex:idx_fishing_fund_draw,priority:1"`
	Ordinal        int    `json:"ordinal" gorm:"uniqueIndex:idx_fishing_fund_draw,priority:2"`
	Kind           string `json:"kind" gorm:"size:16;uniqueIndex:idx_fishing_fund_draw,priority:3;index"`
	UserID         int    `json:"user_id" gorm:"index"`
	PondID         int    `json:"pond_id"`
	PoolKind       int    `json:"pool_kind"`
	ConfigVersion  int64  `json:"config_version"`
	FundVersion    int64  `json:"fund_version"`
	GiftID         int    `json:"gift_id"`
	Bait           int64  `json:"bait"`
	Delta          int64  `json:"delta"`
	Before         int64  `json:"before"`
	After          int64  `json:"after"`
	ProbabilityPPM int64  `json:"probability_ppm"`
	Guarantee      string `json:"guarantee" gorm:"size:20"`
	CreatedAt      int64  `json:"created_at" gorm:"index"`
}

// Immutable profit receipt references the exact withdrawal in the balance ledger.
type FishingProfit struct {
	LedgerID  int64  `json:"ledger_id" gorm:"primaryKey;autoIncrement:false"`
	DrawID    string `json:"draw_id" gorm:"size:64;index"`
	UserID    int    `json:"user_id"`
	PondID    int    `json:"pond_id"`
	GiftID    int    `json:"gift_id"`
	Base      int64  `json:"base"`
	Units     int64  `json:"units"`
	CreatedAt int64  `json:"created_at"`
}

// Lock order is user -> shared account -> pond -> stock. Configuration changes
// also take account before pond. No callback may acquire these in reverse order.
func lockFishingJackpotTx(tx *gorm.DB) (*FishingJackpot, error) {
	if e := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&FishingJackpot{ID: 1}).Error; e != nil {
		return nil, e
	}
	var fund FishingJackpot
	e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&fund, 1).Error
	return &fund, e
}
func ReadFishingJackpot() (*FishingJackpot, error) {
	var fund FishingJackpot
	e := DB.First(&fund, 1).Error
	if errors.Is(e, gorm.ErrRecordNotFound) {
		return &FishingJackpot{ID: 1}, nil
	}
	return &fund, e
}

// Enable once from zero, with a version check and durable operator audit.
// This is an operations command, not an unauthenticated/public configuration API.
func EnableFishingJackpot(actor int, version int64, now time.Time) error {
	if actor <= 0 || version < 0 {
		return fishing.ErrConfig
	}
	return withDatabaseWriteRetry(func() error {
		return DB.Transaction(func(tx *gorm.DB) error {
			fund, e := lockFishingJackpotTx(tx)
			if e != nil {
				return e
			}
			key := gameVoucherKey("fishing", actor, "admin", "jackpot-enable-20261116")
			var existing FishingAudit
			if e = tx.First(&existing, "id = ?", key).Error; e == nil {
				if fund.Enabled {
					return nil
				}
				return ErrFishingConflict
			}
			if !errors.Is(e, gorm.ErrRecordNotFound) {
				return e
			}
			if fund.Version != version || fund.Enabled || fund.Balance != 0 || fund.Income != 0 || fund.Awards != 0 || fund.Profit != 0 {
				return ErrFishingConflict
			}
			for pond := 1; pond <= 2; pond++ {
				var row FishingPond
				if e = tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&row, pond).Error; e != nil {
					return e
				}
				var cfg fishing.Config
				if e = common.Unmarshal([]byte(row.Config), &cfg); e != nil {
					return e
				}
				if e = validateJackpotConfig(cfg); e != nil {
					return e
				}
			}
			before, _ := common.Marshal(fund)
			fund.Enabled = true
			fund.Version++
			fund.UpdatedAt = now.Unix()
			after, _ := common.Marshal(fund)
			if e = tx.Save(fund).Error; e != nil {
				return e
			}
			return tx.Create(&FishingAudit{ID: key, Actor: actor, Reason: "启用共享累计奖池；每鱼饵折算350，大奖30%严格门槛，保底优先，扣奖后10%盈利；历史不追溯", Before: string(before), After: string(after), CreatedAt: now.Unix()}).Error
		})
	})
}

func validateJackpotConfig(c fishing.Config) error {
	if e := c.Validate(); e != nil {
		return e
	}
	// Equal per-catch price prevents ambiguity for ten-draw rare probabilities.
	if c.TenCost != 10*c.OneCost {
		return fishing.ErrConfig
	}
	for _, p := range c.Pools {
		if p.Enabled {
			p = fishing.JackpotPrizes(c, p)
			if _, e := fishing.JackpotChances(c, p, 0, c.OneCost); e != nil {
				return e
			}
			total := 0
			for _, g := range p.Prizes {
				if g.ID < 4006 {
					total += g.Count
				}
			}
			if total == 0 {
				return fishing.ErrConfig
			}
		}
	}
	return nil
}

func jackpotPlanTx(tx *gorm.DB, fund *FishingJackpot, config fishing.Config, selected fishing.Pool, user int, pond FishingPond, count int, pity int64, firstTen bool, key string, now time.Time) (fishing.Plan, int64, error) {
	plan := fishing.Plan{IDs: []int{}}
	if e := validateJackpotConfig(config); e != nil {
		return plan, pity, e
	}
	pendingFirst := count == 10 && config.FirstTen && firstTen
	for i := 0; i < count; i++ {
		out, e := fishing.JackpotCatch(config, selected, fund.Balance, config.OneCost, pity, pendingFirst, fishing.CryptoRandom)
		if e != nil {
			return plan, pity, e
		}
		if out.Guarantee == "first_ten" {
			pendingFirst = false
			plan.FirstTenAwarded = true
		}
		pity = out.Pity
		plan.IDs = append(plan.IDs, out.GiftID)
		if fund.Income > math.MaxInt64-out.Income || fund.Awards > math.MaxInt64-out.Value || fund.Profit > math.MaxInt64-out.Profit || fund.Bait > math.MaxInt64-config.OneCost || fund.Catches == math.MaxInt64 {
			return plan, pity, fishing.ErrConfig
		}
		for _, part := range []struct {
			kind  string
			delta int64
		}{{"income", out.Income}, {"award", -out.Value}, {"profit", -out.Profit}} {
			// Keep a zero-profit receipt for a guarantee paid from an empty pool.
			if part.kind == "profit" && out.GiftID < 4006 {
				continue
			}
			entry := FishingJackpotEntry{DrawID: key, Ordinal: i + 1, Kind: part.kind, UserID: user, PondID: pond.ID, PoolKind: selected.Kind, ConfigVersion: pond.Version, FundVersion: fund.Version, GiftID: out.GiftID, Bait: config.OneCost, Delta: part.delta, Before: fund.Balance, After: fund.Balance + part.delta, ProbabilityPPM: out.ProbabilityPPM, Guarantee: out.Guarantee, CreatedAt: now.Unix()}
			if e = tx.Create(&entry).Error; e != nil {
				return plan, pity, e
			}
			fund.Balance = entry.After
			if part.kind == "profit" {
				if e = tx.Create(&FishingProfit{LedgerID: entry.ID, DrawID: key, UserID: user, PondID: pond.ID, GiftID: out.GiftID, Base: entry.Before, Units: out.Profit, CreatedAt: now.Unix()}).Error; e != nil {
					return plan, pity, e
				}
			}
		}
		if fund.Balance != out.Balance {
			return plan, pity, fmt.Errorf("fishing ledger balance mismatch")
		}
		fund.Income += out.Income
		fund.Awards += out.Value
		fund.Profit += out.Profit
		fund.Bait += config.OneCost
		fund.Catches++
	}
	fund.UpdatedAt = now.Unix()
	return plan, pity, tx.Save(fund).Error
}
