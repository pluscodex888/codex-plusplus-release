package controller

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
)

type topUpPricingPreview struct {
	BaseAmount        string `json:"base_amount"`
	HandlingFeeAmount string `json:"handling_fee_amount"`
	ChargedAmount     string `json:"charged_amount"`
	Currency          string `json:"currency"`
	BasisPoints       int    `json:"handling_fee_basis_points"`
}

func topUpBaseText(value float64) string {
	return strconv.FormatFloat(value, 'f', -1, 64)
}

func prepareTopUpPricing(topUp *model.TopUp, base float64, currency string) error {
	_, err := model.PrepareTopUpPricing(topUp, topUpBaseText(base), currency)
	return err
}

func previewTopUpCharge(base float64, currency string) (float64, error) {
	preview, err := previewTopUpPricing(base, currency)
	if err != nil {
		return 0, err
	}
	value, err := decimal.NewFromString(preview.ChargedAmount)
	if err != nil {
		return 0, err
	}
	return value.InexactFloat64(), nil
}

func previewTopUpPricing(base float64, currency string) (*topUpPricingPreview, error) {
	baseAmount, handlingFeeAmount, chargedAmount, err := model.CalculateTopUpCharge(topUpBaseText(base), currency)
	if err != nil {
		return nil, err
	}
	return &topUpPricingPreview{
		BaseAmount: baseAmount, HandlingFeeAmount: handlingFeeAmount,
		ChargedAmount: chargedAmount, Currency: strings.ToUpper(strings.TrimSpace(currency)),
		BasisPoints: model.TopUpHandlingFeeBasisPoints,
	}, nil
}

func topUpPricingDisplayAmount(pricing *topUpPricingPreview) (string, error) {
	if pricing == nil {
		return "", model.ErrTopUpPricingRequired
	}
	value, err := decimal.NewFromString(pricing.ChargedAmount)
	if err != nil {
		return "", err
	}
	scale, err := model.TopUpCurrencyScale(pricing.Currency)
	if err != nil {
		return "", err
	}
	return value.StringFixed(scale), nil
}

func topUpPricingMetadataJSON(topUp *model.TopUp) (string, error) {
	metadata, err := model.TopUpPricingMetadata(topUp)
	if err != nil {
		return "", err
	}
	payload, err := common.Marshal(metadata)
	if err != nil {
		return "", err
	}
	return string(payload), nil
}

func parseTopUpPricingMetadataJSON(topUp *model.TopUp, raw string) (string, error) {
	var metadata map[string]string
	if strings.TrimSpace(raw) == "" || common.Unmarshal([]byte(raw), &metadata) != nil {
		return "", model.ErrTopUpPricingConflict
	}
	return model.ValidateTopUpPricingMetadata(topUp, metadata)
}

func topUpPricingDescriptor(topUp *model.TopUp) (string, error) {
	binding, err := model.TopUpPricingBinding(topUp)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("topup:%s", binding), nil
}

func parseTopUpPricingDescriptor(value string) (string, error) {
	value = strings.TrimSpace(value)
	if !strings.HasPrefix(value, "topup:") {
		return "", model.ErrTopUpPricingConflict
	}
	return model.ParseTopUpPricingBinding(strings.TrimPrefix(value, "topup:"))
}
