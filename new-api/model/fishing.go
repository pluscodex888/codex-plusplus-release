package model

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"github.com/QuantumNous/new-api/common"
	"math"
	"time"

	"github.com/QuantumNous/new-api/pkg/fishing"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var ErrFishingConflict = errors.New("fishing request or configuration conflict")
var ErrFishingDisabled = errors.New("fishing pond is not configured or is paused")

// A pond lock serializes queue consumption across users and administrator edits.
type FishingPond struct {
	ID        int    `json:"id" gorm:"primaryKey;autoIncrement:false"`
	Version   int64  `json:"version"`
	Config    string `json:"-" gorm:"type:text"`
	LuckCount int64  `json:"luck_count"`
	UpdatedAt int64  `json:"updated_at"`
}
type FishingPool struct {
	ID     string `gorm:"primaryKey;size:32"`
	PondID int    `gorm:"index"`
	Kind   int
	Queue  string `gorm:"type:text"`
	Cursor int
}
type FishingStats struct {
	UserID       int    `gorm:"primaryKey;autoIncrement:false"`
	Day          string `gorm:"size:10"`
	DailyDraws   int64
	FirstTenUsed bool
	PityJSON     string `gorm:"type:text"`
	PityMonth    string `gorm:"size:7"`
	Paid         int64
	Won          int64
}
type FishingDraw struct {
	ID            string `json:"id" gorm:"primaryKey;size:64"`
	UserID        int    `json:"-" gorm:"index"`
	RequestID     string `json:"request_id" gorm:"size:64"`
	PondID        int    `json:"pond_id"`
	Count         int    `json:"count"`
	PoolKind      int    `json:"pool_kind"`
	ConfigVersion int64  `json:"config_version"`
	Cost          int64  `json:"cost"`
	ExpiresAt     int64  `json:"expires_at"`
	CycleID       int64  `json:"membership_id"`
	GiftValue     int64  `json:"gift_value"`
	LuckCount     int64  `json:"luck_count"`
	PityCount     int64  `json:"pity_count"`
	ResultJSON    string `json:"-" gorm:"type:text"`
	CreatedAt     int64  `json:"created_at" gorm:"index"`
}
type FishingAudit struct {
	ID        string `json:"id" gorm:"primaryKey;size:64"`
	Actor     int    `json:"actor"`
	PondID    int    `json:"pond_id"`
	Reason    string `json:"reason" gorm:"size:200"`
	Digest    string `json:"-" gorm:"size:64"`
	Before    string `json:"before" gorm:"type:text"`
	After     string `json:"after" gorm:"type:text"`
	CreatedAt int64  `json:"created_at"`
}

func FishingModels() []any {
	return []any{&FishingPond{}, &FishingPool{}, &FishingStats{}, &FishingDraw{}, &FishingAudit{}, &FishingBaitLot{}, &FishingInventory{}, &FishingSale{}, &FishingJackpot{}, &FishingJackpotEntry{}, &FishingProfit{}, &FishingPurchase{}}
}

// Old rows retain this month's progress on upgrade; daily first-ten is separate.
func (s FishingStats) PityIsCurrent(now time.Time) bool {
	month := s.PityMonth
	if month == "" && len(s.Day) == 10 {
		month = s.Day[:7]
	}
	return month == now.In(fishing.China).Format("2006-01")
}

type FishingPrizeResult struct {
	GiftID     int               `json:"gift_id"`
	GiftTitle  string            `json:"gift_title"`
	GiftPrice  int64             `json:"gift_price"`
	GiftLang   map[string]string `json:"gift_lang"`
	GoodsImage string            `json:"goodsimg"`
	Background string            `json:"bgi"`
	Action     int               `json:"action"`
}

func (d FishingDraw) Results() ([]FishingPrizeResult, error) {
	var r []FishingPrizeResult
	e := common.Unmarshal([]byte(d.ResultJSON), &r)
	return r, e
}

func fishingPrizeResult(g fishing.Prize, pond int) FishingPrizeResult {
	index := g.ID - 4001
	images := []string{"jp6.png", "jp5.png", "hp5.png", "jp3.png", "jp4.png", "jp2.png", "jp1.png", "jp8.png"}
	backgrounds := []string{"jp_bg4.png", "jp_bg2.png", "jp_bg2.png", "jp_bg3.png", "jp_bg3.png", "jp_bg1.png", "jp_bg1.png", "jp_bg1.png"}
	actions := []int{1420, 1375, 1150, 1195, 1280, 1105, 1410, 1410}
	if pond != 1 {
		actions[4] = 1235
		actions[6] = 1280
		actions[7] = 1325
	}
	return FishingPrizeResult{GiftID: g.ID, GiftTitle: g.Name, GiftPrice: g.Price, GiftLang: map[string]string{"0": g.Name, "1": g.Name, "2": g.Name, "3": g.Name}, GoodsImage: "/static/fish/" + images[index], Background: "/static/fish/" + backgrounds[index], Action: actions[index]}
}

type FishingChange struct {
	RequestID   string         `json:"request_id"`
	PondID      int            `json:"pond_id"`
	Version     int64          `json:"version"`
	Reason      string         `json:"reason"`
	Config      fishing.Config `json:"config"`
	ResetQueues bool           `json:"reset_queues"`
}

func validFishingPond(id int) bool         { return id >= 1 && id <= 3 }
func fishingPoolKey(pond, kind int) string { return fmt.Sprintf("%d-%d", pond, kind) }

// Configuration edits are CAS protected and audited. Queue replacement is explicit.
func ChangeFishingConfig(actor int, req FishingChange, now time.Time) (*FishingAudit, error) {
	if actor <= 0 || !validFishingPond(req.PondID) || req.Version < 0 || !gameVoucherIdentifier.MatchString(req.RequestID) || len([]rune(req.Reason)) < 3 || len([]rune(req.Reason)) > 200 {
		return nil, fishing.ErrConfig
	}
	if e := req.Config.Validate(); e != nil {
		return nil, e
	}
	raw, _ := common.Marshal(req)
	digest := fmt.Sprintf("%x", sha256.Sum256(raw))
	id := gameVoucherKey("fishing", actor, "admin", req.RequestID)
	config, _ := common.Marshal(req.Config)
	var audit FishingAudit
	err := withDatabaseWriteRetry(func() error {
		return DB.Transaction(func(tx *gorm.DB) error {
			fund, err := lockFishingJackpotTx(tx)
			if err != nil {
				return err
			}
			if fund.Enabled {
				if err = validateJackpotConfig(req.Config); err != nil {
					return err
				}
			}
			// Ensure a stable row exists before attempting the pond-level lock.
			if e := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&FishingPond{ID: req.PondID}).Error; e != nil {
				return e
			}
			var pond FishingPond
			if e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&pond, req.PondID).Error; e != nil {
				return e
			}
			audit = FishingAudit{}
			e := tx.First(&audit, "id = ?", id).Error
			if e == nil {
				if audit.Digest != digest {
					return ErrFishingConflict
				}
				return nil
			}
			if !errors.Is(e, gorm.ErrRecordNotFound) {
				return e
			}
			if pond.Version != req.Version {
				return ErrFishingConflict
			}
			if !req.ResetQueues {
				if pond.Version == 0 {
					return fishing.ErrConfig
				}
				var previous fishing.Config
				if e = common.Unmarshal([]byte(pond.Config), &previous); e != nil {
					return e
				}
				previous.Enabled = req.Config.Enabled
				previous.RedemptionScale = req.Config.RedemptionScale
				previous.RedemptionPrices = req.Config.RedemptionPrices
				b, _ := common.Marshal(previous)
				// Pause/resume or redemption-only scaling keeps stock and odds intact.
				if string(b) != string(config) {
					return ErrFishingConflict
				}
			} else {
				if e = tx.Where("pond_id = ?", req.PondID).Delete(&FishingPool{}).Error; e != nil {
					return e
				}
				for _, p := range req.Config.Pools {
					queue, e := fishing.GenerateQueue(p, fishing.CryptoRandom)
					if e != nil {
						return e
					}
					b, _ := common.Marshal(queue)
					if e = tx.Create(&FishingPool{ID: fishingPoolKey(req.PondID, p.Kind), PondID: req.PondID, Kind: p.Kind, Queue: string(b)}).Error; e != nil {
						return e
					}
				}
			}
			audit = FishingAudit{ID: id, Actor: actor, PondID: req.PondID, Reason: req.Reason, Digest: digest, Before: pond.Config, After: string(config), CreatedAt: now.Unix()}
			pond.Config = string(config)
			pond.Version++
			pond.UpdatedAt = now.Unix()
			if e = tx.Save(&pond).Error; e != nil {
				return e
			}
			return tx.Create(&audit).Error
		})
	})
	return &audit, err
}

func ReadFishingConfig(id int) (*FishingPond, *fishing.Config, error) {
	if !validFishingPond(id) {
		return nil, nil, fishing.ErrConfig
	}
	var p FishingPond
	if e := DB.First(&p, id).Error; e != nil {
		return nil, nil, e
	}
	var c fishing.Config
	e := common.Unmarshal([]byte(p.Config), &c)
	return &p, &c, e
}

// DrawFishing commits bait consumption, finite stock, guarantees, inventory and
// immutable result together. A lost response is recovered using the same ID.
func DrawFishing(user, pondID, count int, requestID string, now time.Time) (*FishingDraw, error) {
	if user <= 0 || !validFishingPond(pondID) || (count != 1 && count != 10) || !gameVoucherIdentifier.MatchString(requestID) {
		return nil, fishing.ErrConfig
	}
	key := gameVoucherKey("fishing", user, "draw", requestID)
	var result FishingDraw
	started := time.Now()
	err := withDatabaseWriteRetry(func() error {
		return DB.Transaction(func(tx *gorm.DB) error {
			if e := lockWalletMembershipUserTx(tx, user); e != nil {
				return e
			}
			result = FishingDraw{}
			e := tx.First(&result, "id = ? AND user_id = ?", key, user).Error
			if e == nil {
				if result.PondID != pondID || result.Count != count {
					return ErrFishingConflict
				}
				return nil
			}
			if !errors.Is(e, gorm.ErrRecordNotFound) {
				return e
			}
			fund, e := lockFishingJackpotTx(tx)
			if e != nil {
				return e
			}
			var pond FishingPond
			if e = tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&pond, pondID).Error; e != nil {
				if errors.Is(e, gorm.ErrRecordNotFound) {
					return ErrFishingDisabled
				}
				return e
			}
			var config fishing.Config
			if e = common.Unmarshal([]byte(pond.Config), &config); e != nil {
				return e
			}
			if !config.Enabled {
				return ErrFishingDisabled
			}
			if e = config.Validate(); e != nil {
				return e
			}
			var stats FishingStats
			e = tx.First(&stats, "user_id = ?", user).Error
			if e != nil && !errors.Is(e, gorm.ErrRecordNotFound) {
				return e
			}
			if stats.UserID == 0 {
				stats.UserID = user
				stats.PityJSON = "{}"
			}
			if !stats.PityIsCurrent(now) {
				stats.PityJSON = "{}"
			}
			stats.PityMonth = now.In(fishing.China).Format("2006-01")
			if stats.Day != fishing.Day(now) {
				stats.Day = fishing.Day(now)
				stats.DailyDraws = 0
				stats.FirstTenUsed = false
			}
			pity := map[int]int64{}
			if e = common.Unmarshal([]byte(stats.PityJSON), &pity); e != nil {
				return e
			}
			selected, e := fishing.ChoosePool(config, stats.Paid, stats.Won, stats.DailyDraws, now)
			if e != nil {
				return e
			}
			var pool FishingPool
			var plan fishing.Plan
			nextPity := pity[pondID]
			if fund.Enabled {
				selected = fishing.JackpotPrizes(config, selected)
				plan, nextPity, e = jackpotPlanTx(tx, fund, config, selected, user, pond, count, pity[pondID], !stats.FirstTenUsed, key, now)
				if e != nil {
					return e
				}
			} else {
				if e = tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&pool, "id = ?", fishingPoolKey(pondID, selected.Kind)).Error; e != nil {
					return e
				}
				var queue []int
				if e = common.Unmarshal([]byte(pool.Queue), &queue); e != nil {
					return e
				}
				if pool.Cursor < 0 || pool.Cursor > len(queue) {
					return fishing.ErrConfig
				}
				plan, e = fishing.Draw(config, selected, queue[pool.Cursor:], count, pity[pondID], !stats.FirstTenUsed)
				if e != nil {
					return e
				}
			}
			cost := config.OneCost
			if count == 10 {
				cost = config.TenCost
			}
			checkedAt := now.Add(time.Since(started))
			if e = syncFishingBaitTx(tx, user, checkedAt); e != nil {
				return e
			}
			expiry, cycleID, e := consumeFishingBaitTx(tx, user, cost, checkedAt)
			if e != nil {
				return e
			}

			prizes := []FishingPrizeResult{}
			var payout int64
			var basePayout int64
			for _, id := range plan.IDs {
				for _, gift := range selected.Prizes {
					if gift.ID == id {
						basePayout += gift.Price
						gift.Price = config.RewardPrice(gift)
						payout += gift.Price
						prizes = append(prizes, fishingPrizeResult(gift, pondID))
						break
					}
				}
			}
			if payout > math.MaxInt32 || stats.Paid > math.MaxInt64-cost*10 || stats.Won > math.MaxInt64-basePayout || stats.DailyDraws > math.MaxInt64-int64(count) {
				return fishing.ErrConfig
			}
			if e = addFishingInventoryTx(tx, user, key, prizes, expiry, cycleID, checkedAt); e != nil {
				return e
			}

			if !fund.Enabled {
				pool.Cursor += plan.Consumed
				if e = tx.Save(&pool).Error; e != nil {
					return e
				}
			}
			// Legacy pool classification values each consumed bait at 10 units.
			// This is a statistic, never a voucher charge.
			stats.Paid += cost * 10
			classificationValue := basePayout
			// PHP excludes the daily first-ten gift from its return-rate statistic,
			// while still putting that gift in the user's bag at full value.
			if plan.FirstTenAwarded {
				for _, gift := range selected.Prizes {
					if gift.ID == 4003 {
						classificationValue -= gift.Price
						break
					}
				}
			}
			stats.Won += classificationValue
			stats.DailyDraws += int64(count)
			if count == 10 {
				stats.FirstTenUsed = true
			}
			if fund.Enabled {
				pity[pondID] = nextPity
			} else if plan.ResetPity {
				pity[pondID] = 0
			} else {
				pity[pondID] += int64(count)
			}
			b, _ := common.Marshal(pity)
			stats.PityJSON = string(b)
			if e = tx.Save(&stats).Error; e != nil {
				return e
			}
			pond.LuckCount += int64(count)
			if pond.LuckCount > config.LuckMax {
				pond.LuckCount = config.LuckMax
			}
			if e = tx.Save(&pond).Error; e != nil {
				return e
			}
			b, _ = common.Marshal(prizes)
			result = FishingDraw{ID: key, UserID: user, RequestID: requestID, PondID: pondID, Count: count, PoolKind: selected.Kind, ConfigVersion: pond.Version, Cost: cost, ExpiresAt: expiry, CycleID: cycleID, GiftValue: payout, LuckCount: pond.LuckCount, PityCount: pity[pondID], ResultJSON: string(b), CreatedAt: now.Unix()}
			return tx.Create(&result).Error
		})
	})
	if err != nil {
		return nil, err
	}
	return &result, nil
}
func GetFishingDraw(user int, request string) (*FishingDraw, error) {
	if user <= 0 || !gameVoucherIdentifier.MatchString(request) {
		return nil, fishing.ErrConfig
	}
	var result FishingDraw
	e := DB.First(&result, "id = ? AND user_id = ?", gameVoucherKey("fishing", user, "draw", request), user).Error
	return &result, e
}
func FishingHistory(user int) ([]FishingDraw, error) {
	rows := []FishingDraw{}
	e := DB.Where("user_id = ?", user).Order("created_at DESC, id DESC").Limit(50).Find(&rows).Error
	return rows, e
}
