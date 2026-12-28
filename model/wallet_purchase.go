package model

import (
	"errors"
	"os"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/walletpoints"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// Enable only after the balance migration preview and release checks pass.
func WalletPointsEnabled() bool { return os.Getenv("WALLET_POINTS_ENABLED") == "true" }

func WalletPurchasesEnabled() bool {
	return WalletPointsEnabled() && os.Getenv("WALLET_POINTS_SALES_DISABLED") != "true"
}

// Stop new purchases independently of already-paid membership benefits.
func WalletMembershipBenefitsEnabled() bool {
	return WalletPointsEnabled() || os.Getenv("WALLET_MEMBERSHIP_BENEFITS_ENABLED") == "true"
}

// WalletPurchasePrice accepts only catalog products. Client-supplied grant
// quantities and conversion rates are never accepted by the checkout API.
func WalletPurchasePrice(product, plan string, amount int64) (int64, error) {
	switch product {
	case "membership":
		p, err := walletpoints.PlanByCode(plan)
		if err != nil {
			return 0, err
		}
		if amount != 0 && amount != p.PriceCNY {
			return 0, walletpoints.ErrInvalidProduct
		}
		return p.PriceCNY, nil
	case "points":
		if plan != "" {
			return 0, walletpoints.ErrInvalidProduct
		}
		p, err := walletpoints.ProductForPrice(amount)
		return p.PriceCNY, err
	default:
		return 0, walletpoints.ErrInvalidProduct
	}
}

// GetWalletPointsPromotion preserves the activity calendar and once-per-tier
// allowance, but replaces the old monetary reward table with voucher products.
// Nonmembers still receive the visible Member Day rules and an empty preview.
func GetWalletPointsPromotion(userID int, now time.Time) (RechargePromotion, error) {
	var eligibility NewcomerRechargeEligibility
	err := DB.Where("user_id = ?", userID).First(&eligibility).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return RechargePromotion{}, err
	}
	p := RechargePromotionAt(eligibility.ActivatedAt, now)
	p.Rules = []MemberDayRule{}
	p.BonusPreview = map[int64]int64{}
	p.MemberDayEligible, err = HasActiveWalletMembership(userID, now)
	if err != nil {
		return p, err
	}
	if p.Kind == "" {
		return p, nil
	}
	used, err := rechargePromotionGrantedAmounts(DB, userID, now, false)
	if err != nil {
		return p, err
	}
	for _, product := range walletpoints.Products() {
		if product.PromotionVouchers == 0 {
			continue
		}
		p.Rules = append(p.Rules, MemberDayRule{Amount: product.PriceCNY, Gift: product.PromotionVouchers})
		if !used[product.PriceCNY] && (p.Kind != RechargePromotionMemberDay || p.MemberDayEligible) {
			p.BonusPreview[product.PriceCNY] = product.PromotionVouchers
		}
	}
	return p, nil
}

func insertWalletTopUp(order *TopUp, now time.Time) error {
	if !WalletPurchasesEnabled() {
		return errors.New("points purchases are not enabled")
	}
	price, err := WalletPurchasePrice(order.WalletProduct, order.WalletPlan, order.Amount)
	if err != nil {
		return err
	}
	if order.PaymentProvider != PaymentProviderEpay || order.PricingCurrency != "CNY" || order.Status != common.TopUpStatusPending {
		return walletpoints.ErrInvalidProduct
	}
	pricing, err := validatedTopUpPricingSnapshot(order)
	if err != nil {
		return err
	}
	base, err := decimal.NewFromString(pricing.BaseAmount)
	if err != nil || !base.Equal(decimal.NewFromInt(price)) {
		return ErrTopUpPricingConflict
	}
	rate, err := WalletQuotaPerCNY()
	if err != nil {
		return err
	}
	order.WalletVersion = walletpoints.Version
	order.WalletQuotaPerCNY = rate.String()
	order.MemberDayBonusAmount, order.MemberDayBonusQuota, order.MemberDayBonusExpiresAt = 0, 0, 0
	order.MemberDayBonusGranted = false
	order.WalletVouchers = 0
	order.RechargePromotionKind = ""
	if order.WalletProduct == "points" {
		product, _ := walletpoints.ProductForPrice(price)
		order.WalletPoints = product.Points
		promotion, err := GetWalletPointsPromotion(order.UserId, now)
		if err != nil {
			return err
		}
		order.RechargePromotionKind = promotion.Kind
		order.WalletVouchers = promotion.BonusPreview[price]
	} else {
		plan, _ := walletpoints.PlanByCode(order.WalletPlan)
		order.WalletPoints = plan.Points
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		if order.WalletProduct == "membership" {
			if err := ReserveWalletMembershipTx(tx, order.UserId, order.WalletPlan, order.TradeNo, now, now.Add(30*time.Minute)); err != nil {
				return err
			}
		}
		if err := ReserveWalletDoubleCardTx(tx, order, now); err != nil {
			return err
		}
		return tx.Create(order).Error
	})
}

// Called by the existing authoritative payment transaction. This replaces the
// monetary principal grant for versioned products rather than adding a second
// balance. Old orders retain their frozen monetary behavior.
func fulfillWalletTopUpTx(tx *gorm.DB, order *TopUp, now time.Time) error {
	if order.WalletVersion != walletpoints.Version || order.Status != common.TopUpStatusSuccess {
		return ErrTopUpStatusInvalid
	}
	if err := lockWalletMembershipUserTx(tx, order.UserId); err != nil {
		return err
	}
	if order.WalletProduct == "membership" {
		paidAt, err := time.Parse(time.RFC3339Nano, order.PaymentPaidAt)
		if err != nil {
			return ErrTopUpPricingConflict
		}
		cycle, err := activateWalletMembershipPaidAtTx(tx, order.UserId, order.TradeNo, now, paidAt)
		if err != nil {
			return err
		}
		return DeliverWalletMembershipGrantsTx(tx, cycle.ID, now)
	}
	if order.WalletProduct != "points" {
		return walletpoints.ErrInvalidProduct
	}
	rate, err := decimal.NewFromString(order.WalletQuotaPerCNY)
	if err != nil || !rate.IsPositive() {
		return ErrTopUpPricingConflict
	}
	if err := ConsumeWalletDoubleCardTx(tx, order, now); err != nil {
		return err
	}
	if _, err := CreditWalletUnitsTx(tx, order.UserId, "points", order.WalletPoints, "points-purchase:"+order.TradeNo, rate, 0, now.Unix()); err != nil {
		return err
	}
	var user User
	if err := tx.First(&user, order.UserId).Error; err != nil {
		return err
	}
	if err := queueReferralGiftTx(tx, &user, order); err != nil {
		return err
	}
	if order.WalletVouchers <= 0 || order.MemberDayBonusGranted {
		return nil
	}
	eligible := true
	if order.RechargePromotionKind == RechargePromotionMemberDay {
		eligible, err = hasActiveWalletMembershipTx(tx, order.UserId, now.Unix())
		if err != nil {
			return err
		}
	} else if order.RechargePromotionKind != RechargePromotionNewcomer && order.RechargePromotionKind != RechargePromotionAnniversary {
		return errors.New("invalid points promotion snapshot")
	}
	used, err := rechargePromotionGrantedAmounts(tx, order.UserId, now, true)
	if err != nil {
		return err
	}
	if !eligible || used[order.Amount] {
		return tx.Model(order).Update("wallet_vouchers", 0).Error
	}
	expiresAt := now.Add(walletpoints.PromotionDuration).Unix()
	credit, err := creditWalletUnitsFromSourceTx(tx, order.UserId, "voucher", order.WalletVouchers, order.RechargePromotionKind, "recharge-promotion:"+order.TradeNo, rate, expiresAt, now.Unix())
	if err != nil {
		return err
	}
	return tx.Model(order).Updates(map[string]any{"member_day_bonus_quota": credit.Quota, "member_day_bonus_expires_at": expiresAt, "member_day_bonus_granted": true}).Error
}
