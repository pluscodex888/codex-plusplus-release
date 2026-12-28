package model

import (
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
)

func answerVoucherUnits(quota int) (string, error) {
	rate, err := WalletQuotaPerCNY()
	if err != nil {
		return "", err
	}
	return decimal.NewFromInt(int64(quota)).DivRound(rate.Mul(decimal.New(7, -3)), 6).StringFixed(6), nil
}

// Reuse the authoritative wallet projection, including fractional carries.
// Legacy CNY fields keep their unit; available quota excludes store-only vouchers.
func populateAnswerWalletUnits(balance *AnswerRelayBalance) error {
	if !WalletPointsEnabled() {
		return nil
	}
	wallet, err := GetUserWalletDetails(balance.UserID, 1, 1)
	if err != nil {
		return err
	}
	rate, err := WalletQuotaPerCNY()
	if err != nil {
		return err
	}
	paid, err := strconv.Atoi(wallet.PaidQuota)
	if err != nil {
		return err
	}
	gift, err := strconv.Atoi(wallet.GiftQuota)
	if err != nil {
		return err
	}
	balance.PointsEnabled = true
	balance.PointsBalance = wallet.PointsBalance
	balance.VoucherBalance = wallet.VoucherBalance
	balance.WelfareUnitVouchers = decimal.NewFromFloat(common.QuotaPerUnit).DivRound(rate.Mul(decimal.New(7, -3)), 12).StringFixed(12)
	balance.PaidQuota, balance.GiftQuota = paid, gift
	balance.PaidAmount, err = answerRelayDisplayAmountCNY(paid)
	if err != nil {
		return err
	}
	balance.GiftAmount, err = answerRelayDisplayAmountCNY(gift)
	if err != nil {
		return err
	}
	balance.Quota = paid + gift
	if wallet.VoucherStoreOnly {
		balance.Quota = paid
	}
	balance.AvailableAmount, err = answerRelayDisplayAmountCNY(balance.Quota)
	return err
}
