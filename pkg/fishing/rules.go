// Package fishing ports fsj/hitool's finite-queue fishing draw rules.
package fishing

import (
	"crypto/rand"
	"errors"
	"math/big"
	"time"
)

var ErrConfig = errors.New("invalid fishing configuration")
var ErrEmpty = errors.New("fishing pool unavailable")

type Prize struct {
	ID    int    `json:"id"`
	Name  string `json:"name"`
	Price int64  `json:"price"`
	Count int    `json:"count"`
}
type Pool struct {
	Kind    int     `json:"kind"` // PHP is_luck: normal=0, weekday=1, high-return=2, veteran=4, weekend=5.
	Enabled bool    `json:"enabled"`
	Prizes  []Prize `json:"prizes"`
}
type Config struct {
	Enabled          bool          `json:"enabled"`
	OneCost          int64         `json:"one_cost"`
	TenCost          int64         `json:"ten_cost"`
	Minimum          int64         `json:"minimum"`
	VeteranAfter     int64         `json:"veteran_after"`
	FirstTen         bool          `json:"first_ten"`
	LuckMax          int64         `json:"luck_max"`
	RedemptionScale  int64         `json:"redemption_scale,omitempty"`
	RedemptionPrices map[int]int64 `json:"redemption_prices,omitempty"`
	Pools            []Pool        `json:"pools"`
}

func (c Config) Validate() error {
	if c.RedemptionScale < 0 || c.RedemptionScale > 1000 {
		return ErrConfig
	}
	for id, price := range c.RedemptionPrices {
		if id < 4001 || id > 4008 || price < 1 || price > 214748364 {
			return ErrConfig
		}
	}
	if c.OneCost < 1 || c.OneCost > 1000000 || c.TenCost < 1 || c.TenCost > 10000000 || c.Minimum < 0 || c.Minimum > 1000000 || c.VeteranAfter < 0 || c.VeteranAfter > 1000000 || c.LuckMax < 0 || c.LuckMax > 1000000000 || len(c.Pools) < 1 || len(c.Pools) > 5 {
		return ErrConfig
	}
	kinds := map[int]bool{}
	for _, p := range c.Pools {
		if kinds[p.Kind] || (p.Kind != 0 && p.Kind != 1 && p.Kind != 2 && p.Kind != 4 && p.Kind != 5) || len(p.Prizes) < 7 || len(p.Prizes) > 8 {
			return ErrConfig
		}
		kinds[p.Kind] = true
		ids := map[int]bool{}
		total := 0
		for _, g := range p.Prizes {
			if g.Price > 214748364/c.RewardMultiplier() {
				return ErrConfig
			}
			if g.ID < 4001 || g.ID > 4008 || ids[g.ID] || len(g.Name) < 1 || len(g.Name) > 100 || g.Price < 1 || g.Price > 1000000 || g.Count < 0 || g.Count > 10000 {
				return ErrConfig
			}
			ids[g.ID] = true
			total += g.Count
		}
		// Guarantees and the original wheel require the seven base fish; the
		// production weekend pool additionally contains dolphin 4008.
		for id := 4001; id <= 4007; id++ {
			if !ids[id] {
				return ErrConfig
			}
		}
		if total < 1 || total > 10000 {
			return ErrConfig
		}
	}
	if !kinds[0] {
		return ErrConfig
	}
	return nil
}

// Legacy queue/guarantee thresholds stay in their original units. Only newly
// created inventory and public redemption values use this multiplier.
func (c Config) RewardMultiplier() int64 {
	if c.RedemptionScale == 0 {
		return 1
	}
	return c.RedemptionScale
}

// Redemption prices are independent of the legacy queue and user-group units.
// A caught fish snapshots this value; later configuration changes never reprice it.
func (c Config) RewardPrice(g Prize) int64 {
	if price, ok := c.RedemptionPrices[g.ID]; ok {
		return price
	}
	return g.Price * c.RewardMultiplier()
}

type Random func(int) (int, error)

func CryptoRandom(n int) (int, error) {
	if n <= 0 {
		return 0, ErrConfig
	}
	v, e := rand.Int(rand.Reader, big.NewInt(int64(n)))
	if e != nil {
		return 0, e
	}
	return int(v.Int64()), nil
}
func shuffle(values []int, r Random) error {
	for i := len(values) - 1; i > 0; i-- {
		j, e := r(i + 1)
		if e != nil {
			return e
		}
		if j < 0 || j > i {
			return ErrConfig
		}
		values[i], values[j] = values[j], values[i]
	}
	return nil
}

// GenerateQueue preserves PHP LuckConfig.makeGift's 80/20 layout, with bounded
// stock and cryptographic randomness. Returns each configured prize exactly once.
func GenerateQueue(p Pool, r Random) ([]int, error) {
	cheap, expensive, all := []int{}, []int{}, []int{}
	for _, g := range p.Prizes {
		if g.Count < 0 || len(all)+g.Count > 10000 {
			return nil, ErrConfig
		}
		for i := 0; i < g.Count; i++ {
			all = append(all, g.ID)
			if g.Price >= 1000 {
				expensive = append(expensive, g.ID)
			} else {
				cheap = append(cheap, g.ID)
			}
		}
	}
	branch, e := r(100)
	if e != nil {
		return nil, e
	}
	if branch < 0 || branch >= 100 {
		return nil, ErrConfig
	}
	if branch < 20 || len(expensive) == 0 {
		e = shuffle(all, r)
		return all, e
	}
	if e = shuffle(cheap, r); e != nil {
		return nil, e
	}
	if e = shuffle(expensive, r); e != nil {
		return nil, e
	}
	result := make([]int, 0, len(all))
	spacing := len(cheap) / len(expensive)
	used := 0
	for i, id := range cheap {
		if spacing > 0 && (i+1) == spacing*(used+1) && used < len(expensive) {
			result = append(result, expensive[used])
			used++
		}
		result = append(result, id)
	}
	result = append(result, expensive[used:]...)
	return result, nil
}

// Date boundaries and weekday pool switching match the original China deployment.
var China = time.FixedZone("Asia/Shanghai", 8*60*60)

func Day(now time.Time) string { return now.In(China).Format("2006-01-02") }
func ChoosePool(c Config, paid, won, daily int64, now time.Time) (Pool, error) {
	t := now.In(China)
	kind := 1
	if t.Weekday() == time.Saturday || t.Weekday() == time.Sunday || (t.Weekday() == time.Friday && t.Hour() >= 6) {
		kind = 5
	}
	lookup := func(k int) (Pool, bool) {
		for _, p := range c.Pools {
			if p.Kind == k && p.Enabled {
				return p, true
			}
		}
		return Pool{}, false
	}
	if p, ok := lookup(kind); ok {
		return p, nil
	}
	// Avoid multiplication overflow in cumulative monetary counters.
	if paid > 0 && big.NewInt(won).Mul(big.NewInt(won), big.NewInt(2)).Cmp(big.NewInt(paid).Mul(big.NewInt(paid), big.NewInt(3))) >= 0 {
		kind = 2
	} else if c.VeteranAfter > 0 && daily >= c.VeteranAfter {
		kind = 4
	} else {
		kind = 0
	}
	if p, ok := lookup(kind); ok {
		return p, nil
	}
	return Pool{}, ErrEmpty
}

type Plan struct {
	IDs             []int
	Consumed        int
	ResetPity       bool
	FirstTenAwarded bool
}

func Draw(c Config, p Pool, queue []int, count int, pity int64, firstTen bool) (Plan, error) {
	if count != 1 && count != 10 {
		return Plan{}, ErrConfig
	}
	// PHP checked availability for the full requested batch before guarantees.
	if len(queue) < count {
		return Plan{}, ErrEmpty
	}
	result := Plan{IDs: []int{}}
	if count == 10 && c.FirstTen && firstTen {
		result.IDs = append(result.IDs, 4003)
		result.FirstTenAwarded = true
	}
	if c.Minimum > 0 && pity+int64(count) >= c.Minimum {
		result.IDs = append(result.IDs, 4006)
		result.ResetPity = true
	}
	result.Consumed = count - len(result.IDs)
	if result.Consumed < 0 {
		return Plan{}, ErrConfig
	}
	result.IDs = append(result.IDs, queue[:result.Consumed]...)
	for _, id := range result.IDs {
		found := false
		for _, g := range p.Prizes {
			if id == g.ID {
				found = true
				if g.Price > 5000 {
					result.ResetPity = true
				}
				break
			}
		}
		if !found {
			return Plan{}, ErrConfig
		}
	}
	return result, nil
}
