package fishing

import "math"

const BaitBookValue int64 = 350
const ProbabilityScale = 1000000

// JackpotPrizes extends the old seven-slot pools with the newly enabled dolphin.
// Ordinary weights and legacy classification prices are never repriced here.
func JackpotPrizes(c Config, p Pool) Pool {
	for _, g := range p.Prizes {
		if g.ID == 4008 {
			return p
		}
	}
	p.Prizes = append(append([]Prize{}, p.Prizes...), Prize{ID: 4008, Name: "海豚宝宝", Price: 100000})
	for _, pool := range c.Pools {
		for _, g := range pool.Prizes {
			if g.ID == 4008 {
				p.Prizes[len(p.Prizes)-1] = g
				return p
			}
		}
	}
	return p
}

type RareChance struct {
	GiftID         int   `json:"gift_id"`
	Value          int64 `json:"value"`
	Unlocked       bool  `json:"unlocked"`
	ProbabilityPPM int64 `json:"probability_ppm"`
}

// Evaluate AFTER this individual catch's bait income is posted. Strict >, not >=.
// Locked probabilities are not redistributed to other rare fish.
func JackpotChances(c Config, p Pool, balance, bait int64) ([]RareChance, error) {
	if bait < 1 || bait > 10000000 {
		return nil, ErrConfig
	}
	rows := []RareChance{}
	var total int64
	for id := 4006; id <= 4008; id++ {
		var value int64
		for _, g := range p.Prizes {
			if g.ID == id {
				value = c.RewardPrice(g)
			}
		}
		if value < 1 || value > 214748364 {
			return nil, ErrConfig
		}
		ppm := bait * BaitBookValue * ProbabilityScale / value
		total += ppm
		unlocked := balance > value*10/3
		row := RareChance{GiftID: id, Value: value, Unlocked: unlocked}
		if unlocked {
			row.ProbabilityPPM = ppm
		}
		rows = append(rows, row)
	}
	// Reject invalid future prices even while locked, never silently normalize odds.
	if total > ProbabilityScale {
		return nil, ErrConfig
	}
	return rows, nil
}

type JackpotOutcome struct {
	GiftID         int
	Value          int64
	Income         int64
	Profit         int64
	Balance        int64
	Pity           int64
	ProbabilityPPM int64
	Guarantee      string
}

// One catch only; callers must feed the resulting balance/pity into the next catch.
// Guarantees replace an outcome, never append a second fish.
func JackpotCatch(c Config, p Pool, balance, bait, pity int64, firstTen bool, random Random) (JackpotOutcome, error) {
	var out JackpotOutcome
	if bait < 1 || bait > 10000000 || pity < 0 || pity >= math.MaxInt64 || balance > math.MaxInt64-bait*BaitBookValue {
		return out, ErrConfig
	}
	out.Income = bait * BaitBookValue
	available := balance + out.Income
	chances, e := JackpotChances(c, p, available, bait)
	if e != nil {
		return out, e
	}
	if c.Minimum > 0 && pity+1 >= c.Minimum {
		out.GiftID = 4006
		out.Guarantee = "gold_pity"
	} else if firstTen {
		out.GiftID = 4003
		out.Guarantee = "first_ten"
	}
	if out.GiftID == 0 {
		roll, e := random(ProbabilityScale)
		if e != nil {
			return out, e
		}
		if roll < 0 || roll >= ProbabilityScale {
			return out, ErrConfig
		}
		var end int64
		for _, r := range chances {
			end += r.ProbabilityPPM
			if int64(roll) < end {
				out.GiftID = r.GiftID
				out.ProbabilityPPM = r.ProbabilityPPM
				break
			}
		}
		if out.GiftID == 0 {
			total := 0
			for _, g := range p.Prizes {
				if g.ID < 4006 {
					total += g.Count
				}
			}
			if total <= 0 {
				return out, ErrConfig
			}
			r, e := random(total)
			if e != nil {
				return out, e
			}
			if r < 0 || r >= total {
				return out, ErrConfig
			}
			for _, g := range p.Prizes {
				if g.ID >= 4006 {
					continue
				}
				r -= g.Count
				if r < 0 {
					out.GiftID = g.ID
					break
				}
			}
		}
	}
	out.Pity = pity + 1
	for _, g := range p.Prizes {
		if g.ID == out.GiftID {
			out.Value = c.RewardPrice(g)
			if g.Price > 5000 || out.Guarantee == "gold_pity" {
				out.Pity = 0
			}
			break
		}
	}
	if out.Value < 1 || available < math.MinInt64+out.Value {
		return out, ErrConfig
	}
	out.Balance = available - out.Value
	if out.GiftID >= 4006 && out.Balance > 0 {
		out.Profit = out.Balance / 10
		out.Balance -= out.Profit
	}
	return out, nil
}
