// Package userlevel defines deterministic daily routing grades, not billing changes.
package userlevel

import (
	"errors"
	"math"
	"sort"
	"time"
	_ "time/tzdata"

	"github.com/shopspring/decimal"
)

const InputVersion = "v4-settled-quota-cny-historical-recharge-d3n-c4n"

var Shanghai, _ = time.LoadLocation("Asia/Shanghai")

type Input struct {
	UserID              int   `json:"user_id"`
	DailyConsumption    int64 `json:"daily_consumption"`
	SevenDayConsumption int64 `json:"seven_day_consumption"`
	PaidCNYCents        int64 `json:"recharge_paid_cny_cents"`
	// HistoricalPaidCNYCents is the settled cash recharge total through the
	// frozen business-day boundary. It is only used to fill zero-score D/C
	// slots when the normal 7N window would otherwise contain low-signal users.
	HistoricalPaidCNYCents int64 `json:"historical_recharge_paid_cny_cents"`
}

type Entry struct {
	Input
	Level                  string `json:"level"`
	Rank                   int    `json:"rank_position"`
	DailyRank              int    `json:"daily_rank"`
	SevenDayRank           int    `json:"seven_day_rank"`
	DailyScore             int    `json:"daily_score"`
	SevenDayScore          int    `json:"seven_day_score"`
	RechargeScore          int    `json:"recharge_score"`
	HistoricalRechargeRank int    `json:"historical_recharge_rank"`
	Score                  int    `json:"total_score"`
}

// CNYCents accepts yuan once, using exact decimal arithmetic at the boundary.
func CNYCents(yuan string) (int64, error) {
	amount, err := decimal.NewFromString(yuan)
	if err != nil || amount.IsNegative() {
		return 0, errors.New("invalid paid CNY yuan amount")
	}
	cents := amount.Mul(decimal.NewFromInt(100))
	if !cents.Equal(cents.Truncate(0)) || cents.GreaterThan(decimal.NewFromInt(math.MaxInt64)) {
		return 0, errors.New("paid CNY amount exceeds precision or range")
	}
	return cents.IntPart(), nil
}

func RechargeScore(cents int64) int {
	switch {
	case cents > 20000:
		return 4
	case cents > 10000:
		return 2
	case cents > 5000:
		return 1
	default:
		return 0
	}
}

// Window returns [sevenDayStart, dayStart, dayEnd) for the latest 03:00 run.
// Before 03:00 the most recent scheduled business date is two days ago.
func Window(now time.Time) (sevenDayStart, dayStart, dayEnd time.Time) {
	local := now.In(Shanghai)
	dayEnd = time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, Shanghai)
	if local.Hour() < 3 {
		dayEnd = dayEnd.AddDate(0, 0, -1)
	}
	return dayEnd.AddDate(0, 0, -7), dayEnd.AddDate(0, 0, -1), dayEnd
}

// Rank produces contiguous positions for eligible users. Non-active users remain A.
// Sorting applies to copies and is independent of query/insertion order.
func Rank(inputs []Input, n int) ([]Entry, error) {
	if n < 0 {
		return nil, errors.New("negative Pro20x pool size")
	}
	seen := make(map[int]bool, len(inputs))
	entries := make([]Entry, 0, len(inputs))
	inactive := make([]Entry, 0)
	for _, input := range inputs {
		if input.UserID <= 0 || seen[input.UserID] || input.DailyConsumption < 0 || input.SevenDayConsumption < 0 || input.PaidCNYCents < 0 || input.HistoricalPaidCNYCents < 0 {
			return nil, errors.New("invalid or duplicate ranking input")
		}
		seen[input.UserID] = true
		if input.DailyConsumption == 0 && input.SevenDayConsumption == 0 && input.PaidCNYCents == 0 && input.HistoricalPaidCNYCents == 0 {
			inactive = append(inactive, Entry{Input: input, Level: "A"})
			continue
		}
		entries = append(entries, Entry{Input: input, Level: "A", RechargeScore: RechargeScore(input.PaidCNYCents)})
	}
	// Historical ranking is an explicit fallback criterion. It is computed
	// before the composite ranking so the frozen result is deterministic and
	// can be replayed without consulting live payment data.
	historical := make([]int, 0, len(entries))
	for i := range entries {
		if entries[i].HistoricalPaidCNYCents > 0 {
			historical = append(historical, i)
		}
	}
	sort.Slice(historical, func(i, j int) bool {
		left, right := entries[historical[i]], entries[historical[j]]
		if left.HistoricalPaidCNYCents != right.HistoricalPaidCNYCents {
			return left.HistoricalPaidCNYCents > right.HistoricalPaidCNYCents
		}
		return left.UserID < right.UserID
	})
	for rank, index := range historical {
		entries[index].HistoricalRechargeRank = rank + 1
	}
	historicalCandidates := make([]Entry, 0, len(historical))
	for _, index := range historical {
		historicalCandidates = append(historicalCandidates, entries[index])
	}
	for _, weekly := range []bool{false, true} {
		sort.Slice(entries, func(i, j int) bool {
			left, right := entries[i].DailyConsumption, entries[j].DailyConsumption
			if weekly {
				left, right = entries[i].SevenDayConsumption, entries[j].SevenDayConsumption
			}
			if left != right {
				return left > right
			}
			return entries[i].UserID < entries[j].UserID
		})
		for i := range entries {
			amount := entries[i].DailyConsumption
			if weekly {
				amount = entries[i].SevenDayConsumption
			}
			if amount <= 0 {
				continue
			}
			score := 0
			if i < 2 {
				if weekly {
					score = 4
				} else {
					score = 5
				}
			} else if i < 10 {
				if weekly {
					score = 2
				} else {
					score = 1
				}
			}
			if weekly {
				entries[i].SevenDayRank, entries[i].SevenDayScore = i+1, score
			} else {
				entries[i].DailyRank, entries[i].DailyScore = i+1, score
			}
		}
	}
	for i := range entries {
		entries[i].Score = entries[i].DailyScore + entries[i].SevenDayScore + entries[i].RechargeScore
	}
	sort.Slice(entries, func(i, j int) bool {
		a, b := entries[i], entries[j]
		if a.Score != b.Score {
			return a.Score > b.Score
		}
		if a.DailyConsumption != b.DailyConsumption {
			return a.DailyConsumption > b.DailyConsumption
		}
		if a.SevenDayConsumption != b.SevenDayConsumption {
			return a.SevenDayConsumption > b.SevenDayConsumption
		}
		if a.PaidCNYCents != b.PaidCNYCents {
			return a.PaidCNYCents > b.PaidCNYCents
		}
		return a.UserID < b.UserID
	})
	// Use the historical top 100 only for zero-score slots in the D/C window.
	// Existing selected users are skipped, which makes the replacement a true
	// de-duplicated fill rather than a second copy of an already ranked user.
	// D receives 3N seats and C the following 4N seats. Bound before
	// multiplication so even a very large pool cannot overflow an int.
	dSlots, window := len(entries), len(entries)
	if n <= len(entries)/3 {
		dSlots = n * 3
	}
	if n <= len(entries)/7 {
		window = n * 7
	}
	initialSelected := make(map[int]bool, window)
	removed := make(map[int]bool)
	displaced := make([]Entry, 0)
	placed := make(map[int]bool)
	for i := 0; i < window; i++ {
		initialSelected[entries[i].UserID] = true
	}
	for slot := 0; slot < window; slot++ {
		if entries[slot].Score != 0 {
			continue
		}
		candidateAt := -1
		var candidate Entry
		for _, historicalCandidate := range historicalCandidates {
			if historicalCandidate.HistoricalRechargeRank > 100 || initialSelected[historicalCandidate.UserID] || placed[historicalCandidate.UserID] {
				continue
			}
			candidate = historicalCandidate
			for index := window; index < len(entries); index++ {
				if !removed[index] && entries[index].UserID == candidate.UserID {
					candidateAt = index
					break
				}
			}
			if candidateAt < 0 {
				continue
			}
			break
		}
		if candidateAt < 0 {
			continue
		}
		candidate = entries[candidateAt]
		displaced = append(displaced, entries[slot])
		placed[candidate.UserID] = true
		entries[slot] = candidate
		// Remove the source entry from the tail below, so no duplicate can
		// escape and the snapshot still contains each user exactly once.
		removed[candidateAt] = true
	}
	if len(entries) > 0 {
		filtered := entries[:0]
		for index, entry := range entries {
			if removed[index] {
				continue
			}
			filtered = append(filtered, entry)
		}
		entries = filtered
		entries = append(entries, displaced...)
	}
	for i := range entries {
		entries[i].Rank = i + 1
		entries[i].Level = "A"
		if i < dSlots {
			entries[i].Level = "D"
		} else if i < window {
			entries[i].Level = "C"
		}
	}
	// Keep every eligible zero-activity user in the snapshot as A, after active ranks.
	sort.Slice(inactive, func(i, j int) bool { return inactive[i].UserID < inactive[j].UserID })
	entries = append(entries, inactive...)
	return entries, nil
}
