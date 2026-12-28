// Package walletpoints defines the versioned product contract. Pricing and
// conversion functions are internal accounting rules, never frontend copy.
package walletpoints

import (
	"errors"
	"time"

	"github.com/shopspring/decimal"
)

const Version = "points-v1"
const MembershipDuration = 30 * 24 * time.Hour
const VoucherDuration = 30 * 24 * time.Hour
const PromotionDuration = 48 * time.Hour

var ErrInvalidProduct = errors.New("invalid points product")
var ErrInvalidAmount = errors.New("invalid points amount")

// Product contains purchase results only; conversion rates stay server-side.
type Product struct {
	PriceCNY          int64 `json:"price_cny"`
	Points            int64 `json:"points"`
	PromotionVouchers int64 `json:"promotion_vouchers"`
	CommunityCoins    int64 `json:"community_coins"`
}

type Plan struct {
	Code             string `json:"code"`
	PriceCNY         int64  `json:"price_cny"`
	Points           int64  `json:"points"`
	VouchersPerGrant int64  `json:"vouchers_per_grant"`
	CheckinVouchers  int64  `json:"checkin_vouchers"`
	LotteryPerPeriod int    `json:"lottery_per_period"`
	// Capability keys must be bound to exact deployed model IDs by an admin.
	ModelCapabilities []string `json:"model_capabilities"`
}

func Products() []Product {
	return []Product{{8, 1000, 0, 8}, {80, 10000, 1000, 80}, {400, 50000, 3000, 400}, {800, 100000, 5000, 800}}
}

func ProductForPrice(price int64) (Product, error) {
	for _, product := range Products() {
		if product.PriceCNY == price {
			return product, nil
		}
	}
	return Product{}, ErrInvalidProduct
}

func Plans() []Plan {
	return []Plan{
		{"gold", 30, 2000, 500, 50, 0, []string{"deepseek_flash"}},
		{"platinum", 50, 4000, 1000, 100, 1, []string{"deepseek_flash", "glm_5_3_flash"}},
		{"diamond", 100, 8000, 2000, 150, 3, []string{"deepseek_flash", "glm_5_3_flash", "glm_5_3"}},
	}
}

func PlanByCode(code string) (Plan, error) {
	for _, plan := range Plans() {
		if plan.Code == code {
			return plan, nil
		}
	}
	return Plan{}, ErrInvalidProduct
}

// GrantTimes is deliberately finite: day 28 is NOT a fifth grant.
func GrantTimes(start time.Time) [4]time.Time {
	return [4]time.Time{start, start.Add(7 * 24 * time.Hour), start.Add(14 * 24 * time.Hour), start.Add(21 * 24 * time.Hour)}
}

func RedemptionCNY(units decimal.Decimal) (decimal.Decimal, error) {
	if units.IsNegative() {
		return decimal.Zero, ErrInvalidAmount
	}
	return units.Mul(decimal.New(7, -3)), nil
}

func PurchaseUnits(cny decimal.Decimal) (decimal.Decimal, error) {
	if cny.IsNegative() {
		return decimal.Zero, ErrInvalidAmount
	}
	return cny.Mul(decimal.NewFromInt(125)), nil
}

// LegacyUnits preserves the original money value, not the purchase discount.
// The authoritative monetary ledger is retained, so this display projection
// cannot reduce old funds or change the expiration of existing gift batches.
func LegacyUnits(cny decimal.Decimal) (decimal.Decimal, error) {
	if cny.IsNegative() {
		return decimal.Zero, ErrInvalidAmount
	}
	return cny.DivRound(decimal.New(7, -3), 12), nil
}

// QuotaCredit converts a grant to the existing integer quota denomination.
// Persist the returned remainder with the account in the SAME transaction.
// This makes many small grants equal one aggregate grant without creating a
// second independently spendable monetary balance.
func QuotaCredit(units, quotaPerCNY, remainder decimal.Decimal, maxQuota int64) (int64, decimal.Decimal, error) {
	if units.IsNegative() || !quotaPerCNY.IsPositive() || remainder.IsNegative() || !remainder.LessThan(decimal.NewFromInt(1)) || maxQuota <= 0 {
		return 0, decimal.Zero, ErrInvalidAmount
	}
	cny, err := RedemptionCNY(units)
	if err != nil {
		return 0, decimal.Zero, err
	}
	exact := cny.Mul(quotaPerCNY).Add(remainder)
	whole := exact.Floor()
	if whole.GreaterThan(decimal.NewFromInt(maxQuota)) {
		return 0, decimal.Zero, ErrInvalidAmount
	}
	return whole.IntPart(), exact.Sub(whole), nil
}

// CheckinDate is independent of the process timezone and DST settings.
func CheckinDate(now time.Time) string {
	return now.In(time.FixedZone("Asia/Shanghai", 8*60*60)).Format("2006-01-02")
}

func AllowsCapability(plan Plan, capability string) bool {
	for _, allowed := range plan.ModelCapabilities {
		if allowed == capability {
			return true
		}
	}
	return false
}
