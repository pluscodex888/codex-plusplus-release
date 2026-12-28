package model

import (
	"errors"
	"fmt"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

const agentPaymentBusinessEffectVersion = 1

type agentPaymentEffectAmounts struct {
	gross      decimal.Decimal
	fee        decimal.Decimal
	net        decimal.Decimal
	normalized decimal.Decimal
}

// agentPaymentSignedBusinessEffects is the only projection consumed by
// ranking, commission and period manifests. Provider* fields remain the exact
// settlement evidence. Legacy rows have no split-pricing projection and keep
// their historical behaviour.
func agentPaymentSignedBusinessEffects(value *AgentPaymentSignedAdjustment) (agentPaymentEffectAmounts, error) {
	if value == nil {
		return agentPaymentEffectAmounts{}, ErrAgentPaymentPeriodConflict
	}
	if value.BusinessEffectVersion == 0 {
		gross, grossErr := parseFinancialDecimal(value.ProviderGrossEffect, 6)
		fee, feeErr := parseFinancialDecimal(value.ProviderFeeEffect, 6)
		net, netErr := parseFinancialDecimal(value.ProviderNetEffect, 6)
		normalized, normalizedErr := parseFinancialDecimal(value.NormalizedUEffect, 6)
		if grossErr != nil || feeErr != nil || netErr != nil || normalizedErr != nil || !gross.Sub(fee).Equal(net) {
			return agentPaymentEffectAmounts{}, ErrAgentPaymentPeriodConflict
		}
		return agentPaymentEffectAmounts{gross: gross, fee: fee, net: net, normalized: normalized}, nil
	}
	if value.BusinessEffectVersion != agentPaymentBusinessEffectVersion {
		return agentPaymentEffectAmounts{}, ErrAgentPaymentPeriodConflict
	}
	gross, grossErr := parseFinancialDecimal(value.BusinessGrossEffect, 6)
	fee, feeErr := parseFinancialDecimal(value.BusinessFeeEffect, 6)
	net, netErr := parseFinancialDecimal(value.BusinessNetEffect, 6)
	normalized, normalizedErr := parseFinancialDecimal(value.NormalizedBusinessUEffect, 6)
	providerFee, providerFeeErr := parseFinancialDecimal(value.ProviderFeeEffect, 6)
	if grossErr != nil || feeErr != nil || netErr != nil || normalizedErr != nil || providerFeeErr != nil ||
		!gross.Sub(fee).Equal(net) || !fee.Equal(providerFee) {
		return agentPaymentEffectAmounts{}, ErrAgentPaymentPeriodConflict
	}
	return agentPaymentEffectAmounts{gross: gross, fee: fee, net: net, normalized: normalized}, nil
}

func lockVersionedTopUpForAdjustmentTx(tx *gorm.DB, parent *AgentPaymentReconciliation) (*TopUp, *TopUpPricingSnapshot, error) {
	if tx == nil || parent == nil || parent.PricingVersion != TopUpPricingVersion || parent.PricingDigest == "" {
		return nil, nil, ErrTopUpPricingConflict
	}
	var topUp TopUp
	query := topUpForUpdateTx(tx).Where("trade_no = ?", parent.SourceOrderID)
	if err := query.First(&topUp).Error; err != nil {
		return nil, nil, err
	}
	snapshot, err := validatedTopUpPricingSnapshot(&topUp)
	if err != nil || snapshot.Version != parent.PricingVersion || snapshot.Digest != parent.PricingDigest ||
		topUp.PaymentProvider != parent.PaymentProvider || snapshot.Currency != parent.Currency ||
		snapshot.BaseAmount != fixedFinancialAmount(parent.GrossAmount) ||
		snapshot.ChargedAmount != fixedFinancialAmount(parent.ExpectedProviderGrossAmount()) ||
		snapshot.HandlingAmount != fixedFinancialAmount(parent.HandlingFeeAmount) {
		return nil, nil, ErrTopUpPricingConflict
	}
	return &topUp, snapshot, nil
}

func fixedFinancialAmount(value string) string {
	parsed, err := parseFinancialDecimal(value, 6)
	if err != nil {
		return ""
	}
	return parsed.StringFixed(6)
}

// topUpProviderGrossToBusinessGross removes the immutable platform handling
// share from a provider debit/credit. A full charged effect always closes to
// the exact base; partial effects use currency-scale HALF_UP allocation.
func topUpProviderGrossToBusinessGross(snapshot *TopUpPricingSnapshot, providerGross decimal.Decimal) (decimal.Decimal, error) {
	if snapshot == nil || providerGross.IsZero() {
		if providerGross.IsZero() {
			return decimal.Zero, nil
		}
		return decimal.Zero, ErrTopUpPricingConflict
	}
	base, baseErr := parseFinancialDecimal(snapshot.BaseAmount, 6)
	charged, chargedErr := parseFinancialDecimal(snapshot.ChargedAmount, 6)
	if baseErr != nil || chargedErr != nil || !base.IsPositive() || !charged.IsPositive() || base.GreaterThan(charged) {
		return decimal.Zero, ErrTopUpPricingConflict
	}
	magnitude := providerGross.Abs()
	if magnitude.GreaterThan(charged) {
		return decimal.Zero, ErrTopUpPricingConflict
	}
	scale, err := topUpCurrencyScale(snapshot.Currency)
	if err != nil {
		return decimal.Zero, err
	}
	business := magnitude.Mul(base).Div(charged).Round(scale)
	if magnitude.Equal(charged) {
		business = base
	}
	if business.GreaterThan(base) {
		return decimal.Zero, ErrTopUpPricingConflict
	}
	if providerGross.IsNegative() {
		business = business.Neg()
	}
	return business, nil
}

func topUpRefundBusinessGrossTx(
	tx *gorm.DB,
	topUp *TopUp,
	snapshot *TopUpPricingSnapshot,
	provider, providerRefundReference string,
	providerGross decimal.Decimal,
	requireAllocation bool,
) (decimal.Decimal, error) {
	if tx == nil || topUp == nil || snapshot == nil || !providerGross.IsNegative() {
		return decimal.Zero, ErrTopUpPricingConflict
	}
	var refund TopUpRefund
	err := tx.Where(
		"top_up_id = ? AND payment_provider = ? AND provider_refund_reference = ?",
		topUp.Id, provider, providerRefundReference,
	).First(&refund).Error
	if errors.Is(err, gorm.ErrRecordNotFound) && !requireAllocation {
		return topUpProviderGrossToBusinessGross(snapshot, providerGross)
	}
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return decimal.Zero, ErrTopUpRefundConflict
		}
		return decimal.Zero, err
	}
	charged, chargedErr := parseFinancialDecimal(refund.ChargedRefundAmount, 6)
	base, baseErr := parseFinancialDecimal(refund.BaseRefundAmount, 6)
	if chargedErr != nil || baseErr != nil || refund.Status != TopUpRefundStatusSucceeded ||
		refund.PricingVersion != snapshot.Version || refund.PricingDigest != snapshot.Digest ||
		refund.Currency != snapshot.Currency || !charged.Equal(providerGross.Abs()) || base.IsNegative() {
		return decimal.Zero, ErrTopUpRefundConflict
	}
	return base.Neg(), nil
}

func projectTopUpProviderAdjustmentTx(
	tx *gorm.DB,
	parent *AgentPaymentReconciliation,
	category, providerObjectID string,
	providerGross, providerFee decimal.Decimal,
	requireRefundAllocation bool,
) (agentPaymentEffectAmounts, int, error) {
	providerNet := providerGross.Sub(providerFee)
	if parent == nil || parent.FxRate == nil {
		return agentPaymentEffectAmounts{}, 0, ErrAgentPaymentPeriodConflict
	}
	fxRate, fxErr := parseFinancialDecimal(*parent.FxRate, 8)
	if fxErr != nil || !fxRate.IsPositive() {
		return agentPaymentEffectAmounts{}, 0, ErrAgentPaymentPeriodConflict
	}
	if parent.PricingVersion == 0 {
		return agentPaymentEffectAmounts{
			gross: providerGross, fee: providerFee, net: providerNet,
			normalized: providerNet.Div(fxRate).Round(6),
		}, 0, nil
	}
	topUp, snapshot, err := lockVersionedTopUpForAdjustmentTx(tx, parent)
	if err != nil {
		return agentPaymentEffectAmounts{}, 0, err
	}
	businessGross := providerGross
	if !providerGross.IsZero() {
		switch category {
		case AgentProviderEffectRefund:
			if providerGross.IsNegative() {
				businessGross, err = topUpRefundBusinessGrossTx(
					tx, topUp, snapshot, parent.PaymentProvider, providerObjectID,
					providerGross, requireRefundAllocation,
				)
			} else {
				businessGross, err = topUpProviderGrossToBusinessGross(snapshot, providerGross)
			}
		case AgentProviderEffectChargeback:
			businessGross, err = topUpProviderGrossToBusinessGross(snapshot, providerGross)
		case AgentProviderEffectFee:
			return agentPaymentEffectAmounts{}, 0, ErrTopUpPricingConflict
		default:
			return agentPaymentEffectAmounts{}, 0, ErrTopUpPricingConflict
		}
		if err != nil {
			return agentPaymentEffectAmounts{}, 0, err
		}
	}
	businessNet := businessGross.Sub(providerFee)
	return agentPaymentEffectAmounts{
		gross: businessGross, fee: providerFee, net: businessNet,
		normalized: businessNet.Div(fxRate).Round(6),
	}, agentPaymentBusinessEffectVersion, nil
}

func validateProviderAndBusinessEffects(value *AgentPaymentSignedAdjustment) error {
	if value == nil {
		return ErrAgentPaymentPeriodConflict
	}
	providerGross, grossErr := parseFinancialDecimal(value.ProviderGrossEffect, 6)
	providerFee, feeErr := parseFinancialDecimal(value.ProviderFeeEffect, 6)
	providerNet, netErr := parseFinancialDecimal(value.ProviderNetEffect, 6)
	providerNormalized, normalizedErr := parseFinancialDecimal(value.NormalizedUEffect, 6)
	fxRate, fxErr := parseFinancialDecimal(value.FxRate, 8)
	if grossErr != nil || feeErr != nil || netErr != nil || normalizedErr != nil || fxErr != nil || !fxRate.IsPositive() ||
		!providerGross.Sub(providerFee).Equal(providerNet) || !providerNet.Div(fxRate).Round(6).Equal(providerNormalized) {
		return fmt.Errorf("%w: provider signed effects are invalid", ErrAgentPaymentPeriodConflict)
	}
	business, err := agentPaymentSignedBusinessEffects(value)
	if err != nil || !business.net.Div(fxRate).Round(6).Equal(business.normalized) {
		return fmt.Errorf("%w: business signed effects are invalid", ErrAgentPaymentPeriodConflict)
	}
	return nil
}
