package model

import (
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
)

const MemberDayGiftExpiry = 48 * time.Hour

type MemberDayRule struct {
	Amount int64 `json:"amount"`
	Gift   int64 `json:"gift"`
}

var memberDayRules = []MemberDayRule{
	{Amount: 100, Gift: 10},
	{Amount: 200, Gift: 30},
	{Amount: 300, Gift: 50},
}

// MemberDayBonusForAmount is the authoritative server-side promotion check.
// It is deliberately tied to Asia/Shanghai and the Wednesday 17:00 through
// Thursday 24:00 window; clients only receive a preview and cannot choose the
// bonus.
func MemberDayBonusForAmount(amount int64, now time.Time) (MemberDayRule, bool) {
	if !operation_setting.GetPaymentSetting().MemberDayEnabled {
		return MemberDayRule{}, false
	}
	location, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		location = time.FixedZone("CST", 8*60*60)
	}
	local := now.In(location)
	active := (local.Weekday() == time.Wednesday && local.Hour() >= 17) ||
		local.Weekday() == time.Thursday
	if !active {
		return MemberDayRule{}, false
	}
	for _, rule := range memberDayRules {
		if rule.Amount == amount {
			return rule, true
		}
	}
	return MemberDayRule{}, false
}

func MemberDayRules() []MemberDayRule {
	rules := make([]MemberDayRule, len(memberDayRules))
	copy(rules, memberDayRules)
	return rules
}

func memberDayQuotaForAmount(amount int64) int {
	quotaAmount := float64(amount)
	if operation_setting.GetQuotaDisplayType() == operation_setting.QuotaDisplayTypeCNY {
		rate := operation_setting.USDExchangeRate
		if rate <= 0 {
			return 0
		}
		quotaAmount /= rate
	}
	return common.QuotaFromFloat(quotaAmount * common.QuotaPerUnit)
}

func PrepareTopUpMemberDayBonus(topUp *TopUp, now time.Time) {
	if topUp == nil || topUp.Amount <= 0 || !agentCommissionPaymentProvider(topUp.PaymentProvider) {
		return
	}
	active, err := HasActiveWalletMembership(topUp.UserId, now)
	if err != nil || !active {
		topUp.MemberDayBonusAmount = 0
		topUp.MemberDayBonusQuota = 0
		topUp.MemberDayBonusExpiresAt = 0
		return
	}
	rule, ok := MemberDayBonusForAmount(topUp.Amount, now)
	if !ok {
		return
	}
	topUp.MemberDayBonusAmount = rule.Gift
	topUp.MemberDayBonusQuota = memberDayQuotaForAmount(rule.Gift)
	// The promotion is snapshotted when the cash order is created, but its
	// 48-hour validity starts only after the provider confirms payment.
	topUp.MemberDayBonusExpiresAt = 0
}

func MemberDayBonusPreview(now time.Time) map[int64]int64 {
	preview := make(map[int64]int64)
	for _, rule := range memberDayRules {
		if _, ok := MemberDayBonusForAmount(rule.Amount, now); ok {
			preview[rule.Amount] = rule.Gift
		}
	}
	return preview
}
