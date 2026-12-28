package model

import (
	"errors"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	RechargePromotionNewcomer    = "newcomer"
	RechargePromotionAnniversary = "newcomer_anniversary"
	RechargePromotionMemberDay   = "member_day"
)

// A successful first binding creates one immutable eligibility per account.
// Delivery retries and later code redemptions never restart its calendar.
type NewcomerRechargeEligibility struct {
	UserID       int    `json:"user_id" gorm:"primaryKey;autoIncrement:false"`
	AccountID    string `json:"-" gorm:"type:varchar(128);not null;uniqueIndex"`
	ActivatedAt  int64  `json:"activated_at" gorm:"not null"`
	RedemptionID int    `json:"-" gorm:"not null;uniqueIndex"`
}

type RechargePromotion struct {
	MemberDayEligible bool            `json:"member_day_eligible"`
	Kind              string          `json:"kind"`
	Rules             []MemberDayRule `json:"rules"`
	BonusPreview      map[int64]int64 `json:"bonus_preview"`
	ExpiryHours       int             `json:"expiry_hours"`
	ActivatedAt       int64           `json:"activated_at"`
	WelcomeEndsAt     int64           `json:"welcome_ends_at"`
	AnniversaryEndsAt int64           `json:"anniversary_ends_at"`
}

func recordNewcomerRechargeEligibilityTx(tx *gorm.DB, row *AgentRedemptionBindingOutbox, activatedAt int64) error {
	if row == nil || row.UserID <= 0 || row.AccountID == "" || row.RedemptionID <= 0 || activatedAt <= 0 {
		return errors.New("invalid newcomer activation identity")
	}
	return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&NewcomerRechargeEligibility{
		UserID: row.UserID, AccountID: row.AccountID, RedemptionID: row.RedemptionID, ActivatedAt: activatedAt,
	}).Error
}

func RechargePromotionAt(activatedAt int64, now time.Time) RechargePromotion {
	p := RechargePromotion{Rules: []MemberDayRule{}, BonusPreview: map[int64]int64{}, ExpiryHours: 48, ActivatedAt: activatedAt}
	location, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		location = time.FixedZone("CST", 8*60*60)
	}
	local := now.In(location)
	if activatedAt > 0 {
		activation := time.Unix(activatedAt, 0).In(location)
		day := time.Date(activation.Year(), activation.Month(), activation.Day(), 0, 0, 0, 0, location)
		p.WelcomeEndsAt = day.AddDate(0, 0, 6).Unix()
		p.AnniversaryEndsAt = day.AddDate(0, 0, 30).Unix()
		if !local.Before(activation) && local.Unix() < p.WelcomeEndsAt {
			p.Kind = RechargePromotionNewcomer
		} else if !local.Before(activation) && local.Unix() < p.AnniversaryEndsAt && local.Weekday() == time.Monday {
			p.Kind = RechargePromotionAnniversary
		}
	}
	if p.Kind != "" {
		p.Rules = MemberDayRules()
	} else if len(MemberDayBonusPreview(now)) > 0 {
		p.Kind = RechargePromotionMemberDay
		p.Rules = MemberDayRules()
	}
	for _, rule := range p.Rules {
		p.BonusPreview[rule.Amount] = rule.Gift
	}
	return p
}

func GetRechargePromotion(userID int, now time.Time) (RechargePromotion, error) {
	var eligibility NewcomerRechargeEligibility
	err := DB.Where("user_id = ?", userID).First(&eligibility).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return RechargePromotion{}, err
	}
	promotion := RechargePromotionAt(eligibility.ActivatedAt, now)
	active, err := HasActiveWalletMembership(userID, now)
	if err != nil {
		return RechargePromotion{}, err
	}
	promotion.MemberDayEligible = active
	if promotion.Kind == RechargePromotionMemberDay {
		if !active {
			// Advertise the event and its tiers, but never promise a grant.
			promotion.BonusPreview = map[int64]int64{}
			return promotion, nil
		}
	}
	used, err := rechargePromotionGrantedAmounts(DB, userID, now, false)
	if err != nil {
		return RechargePromotion{}, err
	}
	rules := make([]MemberDayRule, 0, len(promotion.Rules))
	for _, rule := range promotion.Rules {
		if used[rule.Amount] {
			delete(promotion.BonusPreview, rule.Amount)
		} else {
			rules = append(rules, rule)
		}
	}
	promotion.Rules = rules
	if len(rules) == 0 {
		promotion.Kind = ""
	}
	return promotion, nil
}

// Count successful grants, including already consumed/expired batches and
// legacy orders. Referral and activation gifts do not consume this allowance.
func rechargePromotionGrantedAmounts(tx *gorm.DB, userID int, now time.Time, lock bool) (map[int64]bool, error) {
	used := map[int64]bool{}
	local := now.In(time.FixedZone("Asia/Shanghai", 8*60*60))
	start := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, local.Location())
	query := tx.Where("user_id = ? AND source_type IN ? AND created_at >= ? AND created_at < ?", userID,
		[]string{RechargePromotionNewcomer, RechargePromotionAnniversary, RechargePromotionMemberDay}, start.Unix(), start.AddDate(0, 0, 1).Unix())
	if lock {
		// The caller holds the user row lock. A locking/current read is also
		// necessary on MySQL: the callback may already have a repeatable-read
		// snapshot from before another payment committed its gift.
		query = query.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	var gifts []GiftCredit
	if err := query.Select("source_key").Find(&gifts).Error; err != nil {
		return nil, err
	}
	trades := make([]string, 0, len(gifts))
	for _, gift := range gifts {
		for _, prefix := range []string{"recharge-promotion:", "member-day:"} {
			if strings.HasPrefix(gift.SourceKey, prefix) {
				trades = append(trades, strings.TrimPrefix(gift.SourceKey, prefix))
				break
			}
		}
	}
	if len(trades) == 0 {
		return used, nil
	}
	// Only read orders with a committed gift, not all of this account's
	// pending orders: another callback can hold its own pending order lock
	// while waiting for our account lock. This avoids reversing lock order.
	ordersQuery := tx.Where("user_id = ? AND trade_no IN ?", userID, trades)
	if lock {
		ordersQuery = ordersQuery.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	var orders []TopUp
	if err := ordersQuery.Select("amount").Find(&orders).Error; err != nil {
		return nil, err
	}
	for _, order := range orders {
		used[order.Amount] = true
	}
	return used, nil
}

// Called within the paid-credit transaction while holding the account lock.
// Creation locks the activity/tier; the actual grant consumes the PAYMENT
// day's allowance. Pending orders never reserve it.
func grantTopUpRechargePromotionTx(tx *gorm.DB, topUp *TopUp, now int64) error {
	if topUp.MemberDayBonusQuota <= 0 || topUp.MemberDayBonusGranted {
		return nil
	}
	// Recheck at payment time: an eligible preview cannot authorize a gift
	// after membership expiry. Legacy member-day orders have an empty kind.
	if topUp.RechargePromotionKind == "" || topUp.RechargePromotionKind == RechargePromotionMemberDay {
		active, err := hasActiveWalletMembershipTx(tx, topUp.UserId, now)
		if err != nil {
			return err
		}
		if !active {
			return tx.Model(&TopUp{}).Where("id = ?", topUp.Id).Updates(map[string]any{
				"member_day_bonus_amount": 0, "member_day_bonus_quota": 0, "member_day_bonus_expires_at": 0,
			}).Error
		}
	}
	used, err := rechargePromotionGrantedAmounts(tx, topUp.UserId, time.Unix(now, 0), true)
	if err != nil {
		return err
	}
	if used[topUp.Amount] {
		// This payment still credits its full principal. Persist the actual
		// zero gift so order history and later callbacks cannot promise it.
		return tx.Model(&TopUp{}).Where("id = ?", topUp.Id).Updates(map[string]any{
			"member_day_bonus_amount": 0, "member_day_bonus_quota": 0,
			"member_day_bonus_expires_at": 0,
		}).Error
	}
	source := topUp.RechargePromotionKind
	giftKey := "recharge-promotion:" + topUp.TradeNo
	if source == "" || source == RechargePromotionMemberDay {
		source = RechargePromotionMemberDay
		giftKey = "member-day:" + topUp.TradeNo
	}
	expiresAt := now + int64(MemberDayGiftExpiry/time.Second)
	if _, err := creditGiftQuotaAtTx(tx, topUp.UserId, topUp.MemberDayBonusQuota, source, giftKey, expiresAt, now); err != nil {
		return err
	}
	return tx.Model(&TopUp{}).Where("id = ?", topUp.Id).Updates(map[string]any{
		"member_day_bonus_expires_at": expiresAt, "member_day_bonus_granted": true,
	}).Error
}

func PrepareTopUpRechargePromotion(topUp *TopUp, now time.Time) error {
	if topUp == nil || topUp.Amount <= 0 || !agentCommissionPaymentProvider(topUp.PaymentProvider) {
		return nil
	}
	promotion, err := GetRechargePromotion(topUp.UserId, now)
	if err != nil {
		return err
	}
	// These compatibility columns contain the single selected promotion's gift.
	// Choose the activity BEFORE looking up the amount; an unsupported newcomer
	// tier must not fall through to a lower-priority member-day tier.
	topUp.RechargePromotionKind = promotion.Kind
	topUp.MemberDayBonusAmount = promotion.BonusPreview[topUp.Amount]
	topUp.MemberDayBonusQuota = memberDayQuotaForAmount(topUp.MemberDayBonusAmount)
	topUp.MemberDayBonusExpiresAt = 0
	return nil
}
