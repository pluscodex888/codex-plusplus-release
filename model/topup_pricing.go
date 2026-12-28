package model

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

const (
	TopUpPricingVersion            = 1
	TopUpHandlingFeeBasisPoints    = 500
	TopUpHandlingFeeBasisPointsEnv = "TOPUP_HANDLING_FEE_BPS"
	TopUpHandlingFeeRoleEnv        = "TOPUP_HANDLING_FEE_ROLE"
	defaultTopUpHandlingFeeRole    = "platform"
	topUpPricingReferenceSeparator = "~tp1."
	topUpPricingBindingPrefix      = "tp1."
	TopUpRefundStatusSucceeded     = "succeeded"
)

var topUpHandlingFeeRolePattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

var (
	ErrTopUpPricingRequired = errors.New("versioned top-up pricing snapshot is required")
	ErrTopUpPricingConflict = errors.New("top-up pricing snapshot conflicts with payment evidence")
	ErrTopUpRefundConflict  = errors.New("top-up refund conflicts with the immutable pricing snapshot")
)

// TopUpPricingSnapshot is the exact immutable checkout contract. All amounts
// are major-unit fixed-point values. The handling fee is platform revenue and
// is deliberately separate from both wallet quota and the provider's actual
// processing fee.
type TopUpPricingSnapshot struct {
	Version         int
	BaseAmount      string
	HandlingAmount  string
	ChargedAmount   string
	Currency        string
	BasisPoints     int
	HandlingFeeRole string
	Digest          string
}

// TopUpRefund is an idempotent allocation of a provider refund between the
// original business base and the platform handling fee. Recording it does not
// change user quota; quota recovery is a separate, explicitly authorized
// business operation.
type TopUpRefund struct {
	ID                      int64  `json:"id" gorm:"primaryKey;autoIncrement"`
	TopUpID                 int    `json:"topup_id" gorm:"not null;index;uniqueIndex:ux_topup_refund_provider,priority:1"`
	TradeNo                 string `json:"trade_no" gorm:"type:varchar(255);not null;index"`
	PaymentProvider         string `json:"payment_provider" gorm:"type:varchar(50);not null;uniqueIndex:ux_topup_refund_provider,priority:2"`
	ProviderRefundReference string `json:"provider_refund_reference" gorm:"type:varchar(128);not null;uniqueIndex:ux_topup_refund_provider,priority:3"`
	PricingVersion          int    `json:"pricing_version" gorm:"not null"`
	PricingDigest           string `json:"pricing_digest" gorm:"type:char(64);not null"`
	Currency                string `json:"currency" gorm:"type:varchar(16);not null"`
	ChargedRefundAmount     string `json:"charged_refund_amount" gorm:"type:decimal(24,6);not null"`
	BaseRefundAmount        string `json:"base_refund_amount" gorm:"type:decimal(24,6);not null"`
	HandlingFeeRefundAmount string `json:"handling_fee_refund_amount" gorm:"type:decimal(24,6);not null"`
	EvidenceDigest          string `json:"evidence_digest" gorm:"type:char(64);not null;uniqueIndex"`
	Status                  string `json:"status" gorm:"type:varchar(24);not null;index"`
	RefundedAt              string `json:"refunded_at" gorm:"type:varchar(40);not null;index"`
	CreatedAt               int64  `json:"created_at" gorm:"not null;index"`
}

func (TopUpRefund) TableName() string { return "topup_refunds" }

func topUpHandlingFeePolicy() (int, string, error) {
	bps := TopUpHandlingFeeBasisPoints
	if raw := strings.TrimSpace(os.Getenv(TopUpHandlingFeeBasisPointsEnv)); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value != TopUpHandlingFeeBasisPoints {
			return 0, "", fmt.Errorf("%s must be exactly %d", TopUpHandlingFeeBasisPointsEnv, TopUpHandlingFeeBasisPoints)
		}
		bps = value
	}
	role := strings.ToLower(strings.TrimSpace(os.Getenv(TopUpHandlingFeeRoleEnv)))
	if role == "" {
		role = defaultTopUpHandlingFeeRole
	}
	if !topUpHandlingFeeRolePattern.MatchString(role) {
		return 0, "", fmt.Errorf("%s is invalid", TopUpHandlingFeeRoleEnv)
	}
	return bps, role, nil
}

func topUpCurrencyScale(currency string) (int32, error) {
	currency = strings.ToUpper(strings.TrimSpace(currency))
	if !paymentCurrencyPattern.MatchString(currency) {
		return 0, errors.New("top-up pricing currency is invalid")
	}
	if zeroDecimalPaymentCurrency(currency) {
		return 0, nil
	}
	if threeDecimalPaymentCurrency(currency) {
		return 3, nil
	}
	return 2, nil
}

func TopUpCurrencyScale(currency string) (int32, error) { return topUpCurrencyScale(currency) }

// CalculateTopUpCharge applies the production-gated fixed handling policy
// without creating an order. It is used by amount preview endpoints.
func CalculateTopUpCharge(baseAmount, currency string) (base string, handling string, charged string, err error) {
	bps, _, err := topUpHandlingFeePolicy()
	if err != nil {
		return "", "", "", err
	}
	currency = strings.ToUpper(strings.TrimSpace(currency))
	scale, err := topUpCurrencyScale(currency)
	if err != nil {
		return "", "", "", err
	}
	baseValue, err := parseFinancialDecimal(strings.TrimSpace(baseAmount), 6)
	if err != nil || !baseValue.IsPositive() {
		return "", "", "", errors.New("top-up base amount must be a positive decimal")
	}
	baseValue = baseValue.Round(scale)
	if !baseValue.IsPositive() {
		return "", "", "", errors.New("top-up base amount rounds to zero")
	}
	handlingValue := baseValue.Mul(decimal.NewFromInt(int64(bps))).Div(decimal.NewFromInt(10000)).Round(scale)
	chargedValue := baseValue.Add(handlingValue)
	if !handlingValue.IsPositive() || !chargedValue.GreaterThan(baseValue) {
		return "", "", "", errors.New("top-up handling fee rounds to zero")
	}
	return baseValue.StringFixed(6), handlingValue.StringFixed(6), chargedValue.StringFixed(6), nil
}

// PrepareTopUpPricing calculates B + HALF_UP(B*5%) and freezes the result on
// a not-yet-inserted TopUp. baseAmount must be a major-unit decimal string.
func PrepareTopUpPricing(topUp *TopUp, baseAmount, currency string) (*TopUpPricingSnapshot, error) {
	if topUp == nil || topUp.UserId <= 0 || strings.TrimSpace(topUp.TradeNo) == "" ||
		!agentCommissionPaymentProvider(topUp.PaymentProvider) {
		return nil, ErrTopUpPricingRequired
	}
	bps, role, err := topUpHandlingFeePolicy()
	if err != nil {
		return nil, err
	}
	currency = strings.ToUpper(strings.TrimSpace(currency))
	baseText, handlingText, chargedText, err := CalculateTopUpCharge(baseAmount, currency)
	if err != nil {
		return nil, err
	}
	base, _ := parseFinancialDecimal(baseText, 6)
	handling, _ := parseFinancialDecimal(handlingText, 6)
	charged, _ := parseFinancialDecimal(chargedText, 6)

	snapshot := &TopUpPricingSnapshot{
		Version: TopUpPricingVersion, BaseAmount: base.StringFixed(6),
		HandlingAmount: handling.StringFixed(6), ChargedAmount: charged.StringFixed(6),
		Currency: currency, BasisPoints: bps, HandlingFeeRole: role,
	}
	snapshot.Digest = topUpPricingDigest(topUp, snapshot)
	topUp.PricingVersion = snapshot.Version
	topUp.BaseAmount = snapshot.BaseAmount
	topUp.HandlingFeeAmount = snapshot.HandlingAmount
	topUp.ChargedAmount = snapshot.ChargedAmount
	topUp.PricingCurrency = snapshot.Currency
	topUp.HandlingFeeBasisPoints = snapshot.BasisPoints
	topUp.HandlingFeeRole = snapshot.HandlingFeeRole
	topUp.PricingDigest = snapshot.Digest
	topUp.Money = charged.InexactFloat64()
	topUp.RefundedBaseAmount = decimal.Zero.StringFixed(6)
	topUp.RefundedHandlingAmount = decimal.Zero.StringFixed(6)
	topUp.RefundedChargedAmount = decimal.Zero.StringFixed(6)
	return snapshot, nil
}

// PrepareTopUpPricingFromChargedAmount supports immutable catalog providers
// such as Creem. The catalog price is the exact provider charge; this function
// finds the currency-unit base whose fixed 5% HALF_UP fee closes to that total.
// It never silently treats the charged total as commission/rank base.
func PrepareTopUpPricingFromChargedAmount(topUp *TopUp, chargedAmount, currency string) (*TopUpPricingSnapshot, error) {
	bps, _, err := topUpHandlingFeePolicy()
	if err != nil {
		return nil, err
	}
	currency = strings.ToUpper(strings.TrimSpace(currency))
	scale, err := topUpCurrencyScale(currency)
	if err != nil {
		return nil, err
	}
	charged, err := parseFinancialDecimal(strings.TrimSpace(chargedAmount), 6)
	if err != nil || !charged.IsPositive() || !charged.Equal(charged.Round(scale)) {
		return nil, errors.New("top-up charged amount must be a positive currency-unit decimal")
	}
	minorUnit := decimal.New(1, -scale)
	approximateBase := charged.Mul(decimal.NewFromInt(10000)).
		Div(decimal.NewFromInt(int64(10000 + bps))).Round(scale)
	for offset := int64(-2); offset <= 2; offset++ {
		candidate := approximateBase.Add(minorUnit.Mul(decimal.NewFromInt(offset)))
		if !candidate.IsPositive() {
			continue
		}
		_, _, candidateCharged, calculateErr := CalculateTopUpCharge(candidate.StringFixed(scale), currency)
		if calculateErr != nil {
			continue
		}
		candidateChargedValue, parseErr := parseFinancialDecimal(candidateCharged, 6)
		if parseErr == nil && candidateChargedValue.Equal(charged) {
			return PrepareTopUpPricing(topUp, candidate.StringFixed(scale), currency)
		}
	}
	return nil, errors.New("top-up charged amount cannot be split under the fixed handling-fee policy")
}

func topUpPricingDigest(topUp *TopUp, snapshot *TopUpPricingSnapshot) string {
	canonical := fmt.Sprintf(
		"topup-pricing-v1\nprovider=%s\ntrade_no=%s\nuser_id=%d\nquota_amount=%d\nbase=%s\nhandling=%s\ncharged=%s\ncurrency=%s\nbps=%d\nrole=%s\n",
		strings.ToLower(strings.TrimSpace(topUp.PaymentProvider)), strings.TrimSpace(topUp.TradeNo),
		topUp.UserId, topUp.Amount, snapshot.BaseAmount, snapshot.HandlingAmount,
		snapshot.ChargedAmount, snapshot.Currency, snapshot.BasisPoints, snapshot.HandlingFeeRole,
	)
	digest := sha256.Sum256([]byte(canonical))
	return hex.EncodeToString(digest[:])
}

func validatedTopUpPricingSnapshot(topUp *TopUp) (*TopUpPricingSnapshot, error) {
	if topUp == nil || topUp.PricingVersion != TopUpPricingVersion ||
		topUp.HandlingFeeBasisPoints != TopUpHandlingFeeBasisPoints ||
		!topUpHandlingFeeRolePattern.MatchString(topUp.HandlingFeeRole) ||
		!lowerHexSHA256Pattern.MatchString(topUp.PricingDigest) {
		return nil, ErrTopUpPricingRequired
	}
	if _, _, err := topUpHandlingFeePolicy(); err != nil {
		return nil, err
	}
	scale, err := topUpCurrencyScale(topUp.PricingCurrency)
	if err != nil {
		return nil, ErrTopUpPricingConflict
	}
	base, baseErr := parseFinancialDecimal(topUp.BaseAmount, 6)
	handling, handlingErr := parseFinancialDecimal(topUp.HandlingFeeAmount, 6)
	charged, chargedErr := parseFinancialDecimal(topUp.ChargedAmount, 6)
	if baseErr != nil || handlingErr != nil || chargedErr != nil || !base.IsPositive() ||
		!handling.IsPositive() || !charged.Equal(base.Add(handling)) ||
		!handling.Equal(base.Mul(decimal.NewFromInt(TopUpHandlingFeeBasisPoints)).Div(decimal.NewFromInt(10000)).Round(scale)) {
		return nil, ErrTopUpPricingConflict
	}
	snapshot := &TopUpPricingSnapshot{
		Version: topUp.PricingVersion, BaseAmount: base.StringFixed(6),
		HandlingAmount: handling.StringFixed(6), ChargedAmount: charged.StringFixed(6),
		Currency:    strings.ToUpper(strings.TrimSpace(topUp.PricingCurrency)),
		BasisPoints: topUp.HandlingFeeBasisPoints, HandlingFeeRole: topUp.HandlingFeeRole,
		Digest: topUp.PricingDigest,
	}
	if topUpPricingDigest(topUp, snapshot) != snapshot.Digest {
		return nil, ErrTopUpPricingConflict
	}
	return snapshot, nil
}

// ValidateTopUpPricing is exported for checkout/callback guards and tests.
func ValidateTopUpPricing(topUp *TopUp) error {
	_, err := validatedTopUpPricingSnapshot(topUp)
	return err
}

func TopUpPricingMetadata(topUp *TopUp) (map[string]string, error) {
	snapshot, err := validatedTopUpPricingSnapshot(topUp)
	if err != nil {
		return nil, err
	}
	return map[string]string{
		"topup_pricing_version":     strconv.Itoa(snapshot.Version),
		"topup_base_amount":         snapshot.BaseAmount,
		"topup_handling_fee_amount": snapshot.HandlingAmount,
		"topup_charged_amount":      snapshot.ChargedAmount,
		"topup_currency":            snapshot.Currency,
		"topup_handling_fee_bps":    strconv.Itoa(snapshot.BasisPoints),
		"topup_handling_fee_role":   snapshot.HandlingFeeRole,
		"topup_pricing_digest":      snapshot.Digest,
	}, nil
}

func TopUpChargedMinorUnits(topUp *TopUp) (int64, error) {
	snapshot, err := validatedTopUpPricingSnapshot(topUp)
	if err != nil {
		return 0, err
	}
	scale, err := topUpCurrencyScale(snapshot.Currency)
	if err != nil {
		return 0, err
	}
	charged, err := parseFinancialDecimal(snapshot.ChargedAmount, 6)
	if err != nil {
		return 0, err
	}
	minor := charged.Shift(scale)
	if !minor.IsInteger() || !minor.IsPositive() || minor.GreaterThan(decimal.NewFromInt(math.MaxInt64)) {
		return 0, errors.New("top-up charge cannot be represented in provider minor units")
	}
	return minor.IntPart(), nil
}

func ValidateTopUpPricingMetadata(topUp *TopUp, metadata map[string]string) (string, error) {
	expected, err := TopUpPricingMetadata(topUp)
	if err != nil {
		return "", err
	}
	for key, value := range expected {
		if strings.TrimSpace(metadata[key]) != value {
			return "", ErrTopUpPricingConflict
		}
	}
	return expected["topup_pricing_digest"], nil
}

func TopUpPricingBinding(topUp *TopUp) (string, error) {
	snapshot, err := validatedTopUpPricingSnapshot(topUp)
	if err != nil {
		return "", err
	}
	return topUpPricingBindingPrefix + snapshot.Digest, nil
}

func ParseTopUpPricingBinding(value string) (string, error) {
	value = strings.TrimSpace(value)
	if !strings.HasPrefix(value, topUpPricingBindingPrefix) {
		return "", ErrTopUpPricingConflict
	}
	digest := strings.TrimPrefix(value, topUpPricingBindingPrefix)
	if !lowerHexSHA256Pattern.MatchString(digest) {
		return "", ErrTopUpPricingConflict
	}
	return digest, nil
}

func TopUpPricingProviderReference(topUp *TopUp) (string, error) {
	binding, err := TopUpPricingBinding(topUp)
	if err != nil {
		return "", err
	}
	value := strings.TrimSpace(topUp.TradeNo) + "~" + binding
	if len(value) > 255 {
		return "", errors.New("top-up provider pricing reference is too long")
	}
	return value, nil
}

func ParseTopUpPricingProviderReference(value string) (string, string, error) {
	value = strings.TrimSpace(value)
	index := strings.LastIndex(value, topUpPricingReferenceSeparator)
	if index <= 0 {
		return "", "", ErrTopUpPricingConflict
	}
	tradeNo := value[:index]
	digest, err := ParseTopUpPricingBinding(value[index+1:])
	if err != nil {
		return "", "", err
	}
	return tradeNo, digest, nil
}

func BindTopUpPricingCompletion(completion AuthoritativePaymentCompletion, digest string) (AuthoritativePaymentCompletion, error) {
	digest = strings.ToLower(strings.TrimSpace(digest))
	if !lowerHexSHA256Pattern.MatchString(digest) {
		return AuthoritativePaymentCompletion{}, ErrTopUpPricingConflict
	}
	completion.TopUpPricingDigest = digest
	return completion, nil
}

func validateTopUpPricingCompletion(topUp *TopUp, completion AuthoritativePaymentCompletion) (*TopUpPricingSnapshot, error) {
	snapshot, err := validatedTopUpPricingSnapshot(topUp)
	if err != nil {
		return nil, err
	}
	paid, paidErr := parseFinancialDecimal(completion.GrossAmount, 6)
	charged, chargedErr := parseFinancialDecimal(snapshot.ChargedAmount, 6)
	if paidErr != nil || chargedErr != nil || completion.Provider != topUp.PaymentProvider ||
		completion.Currency != snapshot.Currency || !paid.Equal(charged) ||
		completion.TopUpPricingDigest != snapshot.Digest {
		return nil, ErrTopUpPricingConflict
	}
	return snapshot, nil
}

// RecordAuthoritativeTopUpRefund persistently splits a verified provider
// refund. Repeated delivery of the same provider reference is idempotent.
func RecordAuthoritativeTopUpRefund(tradeNo, provider, providerRefundReference, chargedRefundAmount, currency string, refundedAt time.Time) (*TopUpRefund, error) {
	var result *TopUpRefund
	err := DB.Transaction(func(tx *gorm.DB) error {
		row, err := recordAuthoritativeTopUpRefundTx(tx, tradeNo, provider, providerRefundReference, chargedRefundAmount, currency, refundedAt)
		result = row
		return err
	})
	return result, err
}

func recordAuthoritativeTopUpRefundTx(tx *gorm.DB, tradeNo, provider, providerRefundReference, chargedRefundAmount, currency string, refundedAt time.Time) (*TopUpRefund, error) {
	if tx == nil {
		return nil, errors.New("top-up refund transaction is required")
	}
	tradeNo = strings.TrimSpace(tradeNo)
	provider = strings.ToLower(strings.TrimSpace(provider))
	providerRefundReference = strings.TrimSpace(providerRefundReference)
	if tradeNo == "" || !agentCommissionPaymentProvider(provider) || !validProviderReference(providerRefundReference) {
		return nil, ErrTopUpRefundConflict
	}
	var topUp TopUp
	query := topUpForUpdateTx(tx).Where("trade_no = ?", tradeNo)
	if err := query.First(&topUp).Error; err != nil {
		return nil, err
	}
	if topUp.PaymentProvider != provider || topUp.Status != common.TopUpStatusSuccess {
		return nil, ErrTopUpRefundConflict
	}
	snapshot, err := validatedTopUpPricingSnapshot(&topUp)
	if err != nil {
		return nil, err
	}
	currency = strings.ToUpper(strings.TrimSpace(currency))
	if currency != snapshot.Currency {
		return nil, ErrTopUpRefundConflict
	}
	scale, _ := topUpCurrencyScale(currency)
	refund, refundErr := parseFinancialDecimal(chargedRefundAmount, 6)
	if refundErr != nil || !refund.IsPositive() || !refund.Equal(refund.Round(scale)) {
		return nil, ErrTopUpRefundConflict
	}

	var existing TopUpRefund
	existingErr := tx.Where("top_up_id = ? AND payment_provider = ? AND provider_refund_reference = ?", topUp.Id, provider, providerRefundReference).First(&existing).Error
	if existingErr == nil {
		existingAmount, parseErr := parseFinancialDecimal(existing.ChargedRefundAmount, 6)
		if parseErr != nil || !existingAmount.Equal(refund) || existing.Currency != currency || existing.PricingDigest != snapshot.Digest {
			return nil, ErrTopUpRefundConflict
		}
		return &existing, nil
	}
	if !errors.Is(existingErr, gorm.ErrRecordNotFound) {
		return nil, existingErr
	}

	base, _ := parseFinancialDecimal(snapshot.BaseAmount, 6)
	handling, _ := parseFinancialDecimal(snapshot.HandlingAmount, 6)
	charged, _ := parseFinancialDecimal(snapshot.ChargedAmount, 6)
	oldBase, oldBaseErr := parseFinancialDecimal(topUp.RefundedBaseAmount, 6)
	oldHandling, oldHandlingErr := parseFinancialDecimal(topUp.RefundedHandlingAmount, 6)
	oldCharged, oldChargedErr := parseFinancialDecimal(topUp.RefundedChargedAmount, 6)
	if oldBaseErr != nil || oldHandlingErr != nil || oldChargedErr != nil || oldBase.IsNegative() ||
		oldHandling.IsNegative() || oldCharged.IsNegative() || !oldBase.Add(oldHandling).Equal(oldCharged) {
		return nil, ErrTopUpRefundConflict
	}
	newCharged := oldCharged.Add(refund)
	if newCharged.GreaterThan(charged) {
		return nil, ErrTopUpRefundConflict
	}
	newBase := newCharged.Mul(base).Div(charged).Round(scale)
	if newCharged.Equal(charged) {
		newBase = base
	}
	if newBase.GreaterThan(base) {
		newBase = base
	}
	newHandling := newCharged.Sub(newBase)
	if newHandling.GreaterThan(handling) {
		newHandling = handling
		newBase = newCharged.Sub(newHandling)
	}
	baseRefund := newBase.Sub(oldBase)
	handlingRefund := newHandling.Sub(oldHandling)
	if baseRefund.IsNegative() || handlingRefund.IsNegative() || !baseRefund.Add(handlingRefund).Equal(refund) {
		return nil, ErrTopUpRefundConflict
	}
	if refundedAt.IsZero() {
		refundedAt = time.Now().UTC()
	}
	refundedAt = refundedAt.UTC().Truncate(time.Microsecond)
	evidenceCanonical := fmt.Sprintf("topup-refund-v1\ntrade_no=%s\nprovider=%s\nprovider_refund=%s\npricing_digest=%s\ncharged=%s\nbase=%s\nhandling=%s\ncurrency=%s\nrefunded_at=%s\n",
		tradeNo, provider, providerRefundReference, snapshot.Digest, refund.StringFixed(6),
		baseRefund.StringFixed(6), handlingRefund.StringFixed(6), currency, refundedAt.Format(time.RFC3339Nano))
	evidenceHash := sha256.Sum256([]byte(evidenceCanonical))
	row := &TopUpRefund{
		TopUpID: topUp.Id, TradeNo: tradeNo, PaymentProvider: provider,
		ProviderRefundReference: providerRefundReference, PricingVersion: snapshot.Version,
		PricingDigest: snapshot.Digest, Currency: currency,
		ChargedRefundAmount: refund.StringFixed(6), BaseRefundAmount: baseRefund.StringFixed(6),
		HandlingFeeRefundAmount: handlingRefund.StringFixed(6),
		EvidenceDigest:          hex.EncodeToString(evidenceHash[:]), Status: TopUpRefundStatusSucceeded,
		RefundedAt: refundedAt.Format(time.RFC3339Nano), CreatedAt: common.GetTimestamp(),
	}
	if err := tx.Create(row).Error; err != nil {
		return nil, err
	}
	updates := map[string]any{
		"refunded_base_amount":     newBase.StringFixed(6),
		"refunded_handling_amount": newHandling.StringFixed(6),
		"refunded_charged_amount":  newCharged.StringFixed(6),
	}
	updated := tx.Model(&TopUp{}).Where("id = ? AND pricing_digest = ?", topUp.Id, snapshot.Digest).Updates(updates)
	if updated.Error != nil {
		return nil, updated.Error
	}
	if updated.RowsAffected != 1 {
		return nil, ErrTopUpRefundConflict
	}
	return row, nil
}
