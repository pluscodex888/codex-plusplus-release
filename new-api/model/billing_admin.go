package model

import (
	"math/big"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/shopspring/decimal"
)

// BillingQuotaInt64 keeps arithmetic exact in Go while forcing every raw
// quota value to cross the JSON boundary as a canonical decimal string.
type BillingQuotaInt64 int64

func (value BillingQuotaInt64) MarshalJSON() ([]byte, error) {
	return []byte(strconv.Quote(strconv.FormatInt(int64(value), 10))), nil
}

type BillingMoneyTotal struct {
	Currency          string `json:"currency"`
	PaidAmount        string `json:"paid_amount"`
	BaseAmount        string `json:"base_amount"`
	HandlingFeeAmount string `json:"handling_fee_amount"`
	RefundedAmount    string `json:"refunded_amount"`
}

type BillingGiftDistribution struct {
	SourceType string            `json:"source_type"`
	GrantCount int64             `json:"grant_count"`
	UserCount  int64             `json:"user_count"`
	Quota      BillingQuotaInt64 `json:"quota"`
}

type BillingGiftDistributionAverage struct {
	SourceType string  `json:"source_type"`
	GrantCount float64 `json:"grant_count"`
	UserCount  float64 `json:"user_count"`
	Quota      string  `json:"quota"`
}

type BillingDailyStats struct {
	Date                           string                    `json:"date"`
	RegisteredUsers                int64                     `json:"registered_users"`
	DeviceBindings                 int64                     `json:"device_bindings"`
	RedemptionCount                int64                     `json:"redemption_count"`
	TopUpOrderCount                int64                     `json:"topup_order_count"`
	TopUpSuccessCount              int64                     `json:"topup_success_count"`
	TopUpPendingCount              int64                     `json:"topup_pending_count"`
	TopUpFailedCount               int64                     `json:"topup_failed_count"`
	TopUpExpiredCount              int64                     `json:"topup_expired_count"`
	UniquePayingUsers              int64                     `json:"unique_paying_users"`
	PaidQuota                      BillingQuotaInt64         `json:"paid_quota"`
	CashTopUpBaseCNYAmount         string                    `json:"cash_topup_base_cny_amount"`
	CashTopUpReceivedCNYAmount     string                    `json:"cash_topup_received_cny_amount"`
	CashTopUpRawQuota              BillingQuotaInt64         `json:"cash_topup_raw_quota"`
	EnterpriseTransferCNYAmount    BillingQuotaInt64         `json:"enterprise_transfer_cny_amount"`
	EnterpriseTransferRawQuota     BillingQuotaInt64         `json:"enterprise_transfer_raw_quota"`
	OtherPaidCreditRawQuota        BillingQuotaInt64         `json:"other_paid_credit_raw_quota"`
	EnterpriseFXCorrectionRawQuota BillingQuotaInt64         `json:"enterprise_fx_correction_raw_quota"`
	GiftGrantCount                 int64                     `json:"gift_grant_count"`
	GiftUserCount                  int64                     `json:"gift_user_count"`
	GiftQuota                      BillingQuotaInt64         `json:"gift_quota"`
	ConsumedQuota                  BillingQuotaInt64         `json:"consumed_quota"`
	GiftDistribution               []BillingGiftDistribution `json:"gift_distribution"`
	MoneyTotals                    []BillingMoneyTotal       `json:"money_totals"`
}

type BillingDailyAverage struct {
	RegisteredUsers                float64                          `json:"registered_users"`
	DeviceBindings                 float64                          `json:"device_bindings"`
	RedemptionCount                float64                          `json:"redemption_count"`
	TopUpOrderCount                float64                          `json:"topup_order_count"`
	TopUpSuccessCount              float64                          `json:"topup_success_count"`
	TopUpPendingCount              float64                          `json:"topup_pending_count"`
	TopUpFailedCount               float64                          `json:"topup_failed_count"`
	TopUpExpiredCount              float64                          `json:"topup_expired_count"`
	UniquePayingUsers              float64                          `json:"unique_paying_users"`
	PaidQuota                      string                           `json:"paid_quota"`
	CashTopUpBaseCNYAmount         string                           `json:"cash_topup_base_cny_amount"`
	CashTopUpReceivedCNYAmount     string                           `json:"cash_topup_received_cny_amount"`
	CashTopUpRawQuota              string                           `json:"cash_topup_raw_quota"`
	EnterpriseTransferCNYAmount    string                           `json:"enterprise_transfer_cny_amount"`
	EnterpriseTransferRawQuota     string                           `json:"enterprise_transfer_raw_quota"`
	OtherPaidCreditRawQuota        string                           `json:"other_paid_credit_raw_quota"`
	EnterpriseFXCorrectionRawQuota string                           `json:"enterprise_fx_correction_raw_quota"`
	GiftGrantCount                 float64                          `json:"gift_grant_count"`
	GiftUserCount                  float64                          `json:"gift_user_count"`
	GiftQuota                      string                           `json:"gift_quota"`
	ConsumedQuota                  string                           `json:"consumed_quota"`
	GiftDistribution               []BillingGiftDistributionAverage `json:"gift_distribution"`
	MoneyTotals                    []BillingMoneyTotal              `json:"money_totals"`
}

type BillingBalanceTotals struct {
	PaidQuota               BillingQuotaInt64 `json:"paid_quota"`
	GiftQuota               BillingQuotaInt64 `json:"gift_quota"`
	TotalQuota              BillingQuotaInt64 `json:"total_quota"`
	GiftExpiringInSevenDays BillingQuotaInt64 `json:"gift_expiring_in_seven_days"`
}

type BillingAdminSummary struct {
	Days                  int                  `json:"days"`
	TimezoneOffsetMinutes int                  `json:"timezone_offset_minutes"`
	GeneratedAt           int64                `json:"generated_at"`
	Daily                 []BillingDailyStats  `json:"daily"`
	PastThirtyDayAverage  BillingDailyAverage  `json:"past_thirty_day_average"`
	Balances              BillingBalanceTotals `json:"balances"`
}

type billingMoneyAccumulator struct {
	paid     decimal.Decimal
	base     decimal.Decimal
	fee      decimal.Decimal
	refunded decimal.Decimal
}

type billingGiftAverageAccumulator struct {
	grantCount float64
	userCount  float64
	quota      *big.Int
}

func addBillingQuota(total *big.Int, value BillingQuotaInt64) {
	total.Add(total, big.NewInt(int64(value)))
}

func averageBillingQuota(total *big.Int, divisor int64) string {
	if total == nil || divisor <= 0 || total.Sign() == 0 {
		return "0"
	}
	q := new(big.Int)
	r := new(big.Int)
	q.QuoRem(total, big.NewInt(divisor), r)
	absR := new(big.Int).Abs(r)
	if absR.Lsh(absR, 1).Cmp(big.NewInt(divisor)) >= 0 {
		if total.Sign() > 0 {
			q.Add(q, big.NewInt(1))
		} else {
			q.Sub(q, big.NewInt(1))
		}
	}
	return q.String()
}

func billingLocation(offsetMinutes int) *time.Location {
	if offsetMinutes < -14*60 || offsetMinutes > 14*60 {
		offsetMinutes = 8 * 60
	}
	return time.FixedZone("billing-admin", offsetMinutes*60)
}

func billingDayKey(timestamp int64, location *time.Location) string {
	return time.Unix(timestamp, 0).In(location).Format("2006-01-02")
}

func billingDayStart(now time.Time, location *time.Location) time.Time {
	local := now.In(location)
	return time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, location)
}

func decimalValue(value string) decimal.Decimal {
	parsed, err := decimal.NewFromString(strings.TrimSpace(value))
	if err != nil {
		return decimal.Zero
	}
	return parsed
}

func topUpCurrency(item *TopUp) string {
	if currency := strings.ToUpper(strings.TrimSpace(item.PricingCurrency)); currency != "" {
		return currency
	}
	if currency := strings.ToUpper(strings.TrimSpace(item.PaidCurrency)); currency != "" {
		return currency
	}
	if item.PaymentProvider == PaymentProviderEpay {
		return "CNY"
	}
	switch item.PaymentProvider {
	case PaymentProviderStripe, PaymentProviderCreem, PaymentProviderWaffo, PaymentProviderWaffoPancake:
		return "USD"
	default:
		return "UNKNOWN"
	}
}

// fallbackTopUpCreditedQuota reconstructs the quota credited by legacy
// successful orders that predate the append-only quota ledger. It is used for
// aggregate reporting only and never writes a synthetic accounting entry.
func fallbackTopUpCreditedQuota(item *TopUp) int64 {
	if item == nil || item.Amount <= 0 {
		return 0
	}
	if item.PaymentProvider == PaymentProviderCreem {
		return item.Amount
	}

	quotaAmount := decimal.NewFromInt(item.Amount)
	if item.PaymentProvider == PaymentProviderEpay &&
		operation_setting.GetQuotaDisplayType() == operation_setting.QuotaDisplayTypeCNY {
		if operation_setting.USDExchangeRate <= 0 {
			return 0
		}
		quotaAmount = quotaAmount.Div(decimal.NewFromFloat(operation_setting.USDExchangeRate))
	}
	quota := quotaAmount.Mul(decimal.NewFromFloat(common.QuotaPerUnit)).IntPart()
	if quota <= 0 {
		return 0
	}
	return quota
}

func appendMoneyTotals(items map[string]*billingMoneyAccumulator) []BillingMoneyTotal {
	keys := make([]string, 0, len(items))
	for currency := range items {
		keys = append(keys, currency)
	}
	sort.Strings(keys)
	result := make([]BillingMoneyTotal, 0, len(keys))
	for _, currency := range keys {
		item := items[currency]
		result = append(result, BillingMoneyTotal{
			Currency: currency, PaidAmount: item.paid.StringFixed(6), BaseAmount: item.base.StringFixed(6),
			HandlingFeeAmount: item.fee.StringFixed(6), RefundedAmount: item.refunded.StringFixed(6),
		})
	}
	return result
}

func dailyAverage(items []BillingDailyStats) BillingDailyAverage {
	if len(items) == 0 {
		return BillingDailyAverage{
			PaidQuota:                      "0",
			CashTopUpBaseCNYAmount:         "0.000000",
			CashTopUpReceivedCNYAmount:     "0.000000",
			CashTopUpRawQuota:              "0",
			EnterpriseTransferCNYAmount:    "0",
			EnterpriseTransferRawQuota:     "0",
			OtherPaidCreditRawQuota:        "0",
			EnterpriseFXCorrectionRawQuota: "0",
			GiftQuota:                      "0",
			ConsumedQuota:                  "0",
			GiftDistribution:               []BillingGiftDistributionAverage{},
			MoneyTotals:                    []BillingMoneyTotal{},
		}
	}
	result := BillingDailyAverage{
		GiftDistribution: []BillingGiftDistributionAverage{},
		MoneyTotals:      []BillingMoneyTotal{},
	}
	moneyTotals := make(map[string]*billingMoneyAccumulator)
	giftTotals := make(map[string]*billingGiftAverageAccumulator)
	paidQuota := new(big.Int)
	cashTopUpRawQuota := new(big.Int)
	enterpriseTransferCNYAmount := new(big.Int)
	enterpriseTransferRawQuota := new(big.Int)
	otherPaidCreditRawQuota := new(big.Int)
	enterpriseFXCorrectionRawQuota := new(big.Int)
	giftQuota := new(big.Int)
	consumedQuota := new(big.Int)
	cashTopUpBaseCNYAmount := decimal.Zero
	cashTopUpReceivedCNYAmount := decimal.Zero
	for _, item := range items {
		result.RegisteredUsers += float64(item.RegisteredUsers)
		result.DeviceBindings += float64(item.DeviceBindings)
		result.RedemptionCount += float64(item.RedemptionCount)
		result.TopUpOrderCount += float64(item.TopUpOrderCount)
		result.TopUpSuccessCount += float64(item.TopUpSuccessCount)
		result.TopUpPendingCount += float64(item.TopUpPendingCount)
		result.TopUpFailedCount += float64(item.TopUpFailedCount)
		result.TopUpExpiredCount += float64(item.TopUpExpiredCount)
		result.UniquePayingUsers += float64(item.UniquePayingUsers)
		addBillingQuota(paidQuota, item.PaidQuota)
		addBillingQuota(cashTopUpRawQuota, item.CashTopUpRawQuota)
		addBillingQuota(enterpriseTransferCNYAmount, item.EnterpriseTransferCNYAmount)
		addBillingQuota(enterpriseTransferRawQuota, item.EnterpriseTransferRawQuota)
		addBillingQuota(otherPaidCreditRawQuota, item.OtherPaidCreditRawQuota)
		addBillingQuota(enterpriseFXCorrectionRawQuota, item.EnterpriseFXCorrectionRawQuota)
		cashTopUpBaseCNYAmount = cashTopUpBaseCNYAmount.Add(decimalValue(item.CashTopUpBaseCNYAmount))
		cashTopUpReceivedCNYAmount = cashTopUpReceivedCNYAmount.Add(decimalValue(item.CashTopUpReceivedCNYAmount))
		result.GiftGrantCount += float64(item.GiftGrantCount)
		result.GiftUserCount += float64(item.GiftUserCount)
		addBillingQuota(giftQuota, item.GiftQuota)
		addBillingQuota(consumedQuota, item.ConsumedQuota)
		for _, money := range item.MoneyTotals {
			acc := moneyTotals[money.Currency]
			if acc == nil {
				acc = &billingMoneyAccumulator{}
				moneyTotals[money.Currency] = acc
			}
			acc.paid = acc.paid.Add(decimalValue(money.PaidAmount))
			acc.base = acc.base.Add(decimalValue(money.BaseAmount))
			acc.fee = acc.fee.Add(decimalValue(money.HandlingFeeAmount))
			acc.refunded = acc.refunded.Add(decimalValue(money.RefundedAmount))
		}
		for _, gift := range item.GiftDistribution {
			acc := giftTotals[gift.SourceType]
			if acc == nil {
				acc = &billingGiftAverageAccumulator{quota: new(big.Int)}
				giftTotals[gift.SourceType] = acc
			}
			acc.grantCount += float64(gift.GrantCount)
			acc.userCount += float64(gift.UserCount)
			addBillingQuota(acc.quota, gift.Quota)
		}
	}
	divisor := float64(len(items))
	result.RegisteredUsers /= divisor
	result.DeviceBindings /= divisor
	result.RedemptionCount /= divisor
	result.TopUpOrderCount /= divisor
	result.TopUpSuccessCount /= divisor
	result.TopUpPendingCount /= divisor
	result.TopUpFailedCount /= divisor
	result.TopUpExpiredCount /= divisor
	result.UniquePayingUsers /= divisor
	result.GiftGrantCount /= divisor
	result.GiftUserCount /= divisor
	decimalDivisor := decimal.NewFromInt(int64(len(items)))
	result.PaidQuota = averageBillingQuota(paidQuota, int64(len(items)))
	result.CashTopUpBaseCNYAmount = cashTopUpBaseCNYAmount.Div(decimalDivisor).StringFixed(6)
	result.CashTopUpReceivedCNYAmount = cashTopUpReceivedCNYAmount.Div(decimalDivisor).StringFixed(6)
	result.CashTopUpRawQuota = averageBillingQuota(cashTopUpRawQuota, int64(len(items)))
	result.EnterpriseTransferCNYAmount = averageBillingQuota(enterpriseTransferCNYAmount, int64(len(items)))
	result.EnterpriseTransferRawQuota = averageBillingQuota(enterpriseTransferRawQuota, int64(len(items)))
	result.OtherPaidCreditRawQuota = averageBillingQuota(otherPaidCreditRawQuota, int64(len(items)))
	result.EnterpriseFXCorrectionRawQuota = averageBillingQuota(enterpriseFXCorrectionRawQuota, int64(len(items)))
	result.GiftQuota = averageBillingQuota(giftQuota, int64(len(items)))
	result.ConsumedQuota = averageBillingQuota(consumedQuota, int64(len(items)))
	for _, acc := range moneyTotals {
		acc.paid = acc.paid.Div(decimalDivisor)
		acc.base = acc.base.Div(decimalDivisor)
		acc.fee = acc.fee.Div(decimalDivisor)
		acc.refunded = acc.refunded.Div(decimalDivisor)
	}
	result.MoneyTotals = appendMoneyTotals(moneyTotals)
	for sourceType, acc := range giftTotals {
		result.GiftDistribution = append(result.GiftDistribution, BillingGiftDistributionAverage{
			SourceType: sourceType,
			GrantCount: acc.grantCount / divisor,
			UserCount:  acc.userCount / divisor,
			Quota:      averageBillingQuota(acc.quota, int64(len(items))),
		})
	}
	sort.Slice(result.GiftDistribution, func(i, j int) bool {
		left, _ := new(big.Int).SetString(result.GiftDistribution[i].Quota, 10)
		right, _ := new(big.Int).SetString(result.GiftDistribution[j].Quota, 10)
		return left.Cmp(right) > 0
	})
	return result
}

func GetBillingAdminSummary(days, timezoneOffsetMinutes int) (*BillingAdminSummary, error) {
	if days <= 0 || days > 366 {
		days = 30
	}
	location := billingLocation(timezoneOffsetMinutes)
	todayStart := billingDayStart(time.Now(), location)
	windowStart := todayStart.AddDate(0, 0, -days+1)
	windowEnd := todayStart.AddDate(0, 0, 1)
	baselineStart := todayStart.AddDate(0, 0, -30)
	queryStart := windowStart
	if baselineStart.Before(queryStart) {
		queryStart = baselineStart
	}

	dailyByDate := make(map[string]*BillingDailyStats, days+30)
	for day := queryStart; day.Before(windowEnd); day = day.AddDate(0, 0, 1) {
		key := day.Format("2006-01-02")
		dailyByDate[key] = &BillingDailyStats{
			Date: key, CashTopUpBaseCNYAmount: "0.000000", CashTopUpReceivedCNYAmount: "0.000000",
			GiftDistribution: []BillingGiftDistribution{}, MoneyTotals: []BillingMoneyTotal{},
		}
	}

	users := make([]User, 0)
	if err := DB.Select("id", "created_at").Where("created_at >= ? AND created_at < ?", queryStart.Unix(), windowEnd.Unix()).Find(&users).Error; err != nil {
		return nil, err
	}
	for i := range users {
		if daily := dailyByDate[billingDayKey(users[i].CreatedAt, location)]; daily != nil {
			daily.RegisteredUsers++
		}
	}

	deviceBindings := make([]DeviceBinding, 0)
	if err := DB.Select("user_id", "created_at").Where("created_at >= ? AND created_at < ?", queryStart.Unix(), windowEnd.Unix()).Find(&deviceBindings).Error; err != nil {
		return nil, err
	}
	for i := range deviceBindings {
		if daily := dailyByDate[billingDayKey(deviceBindings[i].CreatedAt, location)]; daily != nil {
			daily.DeviceBindings++
		}
	}

	redemptions := make([]Redemption, 0)
	if err := DB.Select("used_user_id", "redeemed_time").Where("status = ? AND redeemed_time >= ? AND redeemed_time < ?", common.RedemptionCodeStatusUsed, queryStart.Unix(), windowEnd.Unix()).Find(&redemptions).Error; err != nil {
		return nil, err
	}
	for i := range redemptions {
		if daily := dailyByDate[billingDayKey(redemptions[i].RedeemedTime, location)]; daily != nil {
			daily.RedemptionCount++
		}
	}

	topUps := make([]TopUp, 0)
	if err := DB.Where("payment_provider IN ? AND ((create_time >= ? AND create_time < ?) OR (status = ? AND complete_time >= ? AND complete_time < ?))",
		cashTopUpPaymentProviders, queryStart.Unix(), windowEnd.Unix(), common.TopUpStatusSuccess, queryStart.Unix(), windowEnd.Unix()).Find(&topUps).Error; err != nil {
		return nil, err
	}
	payers := make(map[string]map[int]struct{})
	moneyByDate := make(map[string]map[string]*billingMoneyAccumulator)
	for i := range topUps {
		item := &topUps[i]
		createKey := billingDayKey(item.CreateTime, location)
		createdDaily := dailyByDate[createKey]
		if createdDaily != nil {
			createdDaily.TopUpOrderCount++
		}
		switch item.Status {
		case common.TopUpStatusSuccess:
			completedAt := item.CompleteTime
			if completedAt <= 0 {
				completedAt = item.CreateTime
			}
			key := billingDayKey(completedAt, location)
			daily := dailyByDate[key]
			if daily == nil {
				continue
			}
			daily.TopUpSuccessCount++
			if payers[key] == nil {
				payers[key] = make(map[int]struct{})
			}
			payers[key][item.UserId] = struct{}{}
			currency := topUpCurrency(item)
			if moneyByDate[key] == nil {
				moneyByDate[key] = make(map[string]*billingMoneyAccumulator)
			}
			acc := moneyByDate[key][currency]
			if acc == nil {
				acc = &billingMoneyAccumulator{}
				moneyByDate[key][currency] = acc
			}
			if item.PaidAmount != nil {
				acc.paid = acc.paid.Add(decimalValue(*item.PaidAmount))
			} else if item.PricingVersion > 0 {
				acc.paid = acc.paid.Add(decimalValue(item.ChargedAmount))
			} else {
				acc.paid = acc.paid.Add(decimal.NewFromFloat(item.Money))
			}
			acc.base = acc.base.Add(decimalValue(item.BaseAmount))
			acc.fee = acc.fee.Add(decimalValue(item.HandlingFeeAmount))
			acc.refunded = acc.refunded.Add(decimalValue(item.RefundedChargedAmount))
		case common.TopUpStatusPending:
			if createdDaily != nil {
				createdDaily.TopUpPendingCount++
			}
		case common.TopUpStatusFailed:
			if createdDaily != nil {
				createdDaily.TopUpFailedCount++
			}
		case common.TopUpStatusExpired:
			if createdDaily != nil {
				createdDaily.TopUpExpiredCount++
			}
		}
	}
	for key, users := range payers {
		dailyByDate[key].UniquePayingUsers = int64(len(users))
	}
	for key, totals := range moneyByDate {
		daily := dailyByDate[key]
		daily.MoneyTotals = appendMoneyTotals(totals)
		if cny := totals[EnterpriseCurrency]; cny != nil {
			daily.CashTopUpBaseCNYAmount = cny.base.StringFixed(6)
			daily.CashTopUpReceivedCNYAmount = cny.paid.StringFixed(6)
		}
	}

	transfers := make([]EnterpriseQuotaTransfer, 0)
	if err := DB.Select("credit_units", "converted_quota", "committed_at").
		Where("status = ? AND committed_at >= ? AND committed_at < ?", "SUCCEEDED", queryStart.Unix(), windowEnd.Unix()).
		Find(&transfers).Error; err != nil {
		return nil, err
	}
	for i := range transfers {
		if daily := dailyByDate[billingDayKey(transfers[i].CommittedAt, location)]; daily != nil {
			daily.EnterpriseTransferCNYAmount += BillingQuotaInt64(transfers[i].CreditUnits)
			daily.EnterpriseTransferRawQuota += BillingQuotaInt64(transfers[i].ConvertedQuota)
		}
	}

	credits := make([]GiftCredit, 0)
	if err := DB.Where("created_at >= ? AND created_at < ?", queryStart.Unix(), windowEnd.Unix()).Find(&credits).Error; err != nil {
		return nil, err
	}
	giftUsers := make(map[string]map[int]struct{})
	distribution := make(map[string]map[string]*BillingGiftDistribution)
	distributionUsers := make(map[string]map[string]map[int]struct{})
	for i := range credits {
		key := billingDayKey(credits[i].CreatedAt, location)
		daily := dailyByDate[key]
		if daily == nil {
			continue
		}
		daily.GiftGrantCount++
		daily.GiftQuota += BillingQuotaInt64(credits[i].OriginalQuota)
		if giftUsers[key] == nil {
			giftUsers[key] = make(map[int]struct{})
		}
		giftUsers[key][credits[i].UserId] = struct{}{}
		if distribution[key] == nil {
			distribution[key] = make(map[string]*BillingGiftDistribution)
		}
		if distributionUsers[key] == nil {
			distributionUsers[key] = make(map[string]map[int]struct{})
		}
		if distributionUsers[key][credits[i].SourceType] == nil {
			distributionUsers[key][credits[i].SourceType] = make(map[int]struct{})
		}
		distributionUsers[key][credits[i].SourceType][credits[i].UserId] = struct{}{}
		entry := distribution[key][credits[i].SourceType]
		if entry == nil {
			entry = &BillingGiftDistribution{SourceType: credits[i].SourceType}
			distribution[key][credits[i].SourceType] = entry
		}
		entry.GrantCount++
		entry.Quota += BillingQuotaInt64(credits[i].OriginalQuota)
	}
	for key, users := range giftUsers {
		dailyByDate[key].GiftUserCount = int64(len(users))
	}
	for key, values := range distribution {
		items := make([]BillingGiftDistribution, 0, len(values))
		for source, item := range values {
			item.UserCount = int64(len(distributionUsers[key][source]))
			items = append(items, *item)
		}
		sort.Slice(items, func(i, j int) bool { return items[i].Quota > items[j].Quota })
		dailyByDate[key].GiftDistribution = items
	}

	paidTransactions := make([]QuotaTransaction, 0)
	if err := DB.Select("quota_delta", "source_type", "source_key", "created_at").Where("account_type = ? AND event_type = ? AND quota_delta > 0 AND created_at >= ? AND created_at < ?", QuotaAccountPaid, QuotaEventCredit, queryStart.Unix(), windowEnd.Unix()).Find(&paidTransactions).Error; err != nil {
		return nil, err
	}
	recordedTopUps := make(map[string]struct{})
	for i := range paidTransactions {
		if paidTransactions[i].SourceType == "topup" && paidTransactions[i].SourceKey != "" {
			recordedTopUps[paidTransactions[i].SourceKey] = struct{}{}
		}
		if daily := dailyByDate[billingDayKey(paidTransactions[i].CreatedAt, location)]; daily != nil {
			quota := BillingQuotaInt64(paidTransactions[i].QuotaDelta)
			daily.PaidQuota += quota
			switch paidTransactions[i].SourceType {
			case "topup":
				daily.CashTopUpRawQuota += quota
			case "enterprise_transfer":
				// The transfer table is the authority for both CNY and raw
				// transfer totals; do not double count its quota ledger row.
			default:
				daily.OtherPaidCreditRawQuota += quota
			}
		}
	}
	fxCorrections := make([]QuotaTransaction, 0)
	if err := DB.Select("quota_delta", "created_at").Where(
		"account_type = ? AND event_type = ? AND source_type = ? AND quota_delta < 0 AND created_at >= ? AND created_at < ?",
		QuotaAccountPaid, QuotaEventDebit, "enterprise_fx_correction", queryStart.Unix(), windowEnd.Unix(),
	).Find(&fxCorrections).Error; err != nil {
		return nil, err
	}
	for i := range fxCorrections {
		if daily := dailyByDate[billingDayKey(fxCorrections[i].CreatedAt, location)]; daily != nil {
			daily.EnterpriseFXCorrectionRawQuota += BillingQuotaInt64(fxCorrections[i].QuotaDelta)
		}
	}
	consumptionTransactions := make([]QuotaTransaction, 0)
	if err := DB.Select("quota_delta", "source_type", "created_at").Where(
		"event_type = ? AND quota_delta < 0 AND source_type <> ? AND created_at >= ? AND created_at < ?",
		QuotaEventDebit, "enterprise_fx_correction", queryStart.Unix(), windowEnd.Unix(),
	).Find(&consumptionTransactions).Error; err != nil {
		return nil, err
	}
	for i := range consumptionTransactions {
		if daily := dailyByDate[billingDayKey(consumptionTransactions[i].CreatedAt, location)]; daily != nil {
			daily.ConsumedQuota += BillingQuotaInt64(-consumptionTransactions[i].QuotaDelta)
		}
	}
	for i := range topUps {
		item := &topUps[i]
		if item.Status != common.TopUpStatusSuccess {
			continue
		}
		if _, ok := recordedTopUps[item.TradeNo]; ok {
			continue
		}
		completedAt := item.CompleteTime
		if completedAt <= 0 {
			completedAt = item.CreateTime
		}
		if daily := dailyByDate[billingDayKey(completedAt, location)]; daily != nil {
			quota := BillingQuotaInt64(fallbackTopUpCreditedQuota(item))
			daily.PaidQuota += quota
			daily.CashTopUpRawQuota += quota
		}
	}

	daily := make([]BillingDailyStats, 0, days)
	for day := windowStart; day.Before(windowEnd); day = day.AddDate(0, 0, 1) {
		daily = append(daily, *dailyByDate[day.Format("2006-01-02")])
	}
	baseline := make([]BillingDailyStats, 0, 30)
	for day := baselineStart; day.Before(todayStart); day = day.AddDate(0, 0, 1) {
		baseline = append(baseline, *dailyByDate[day.Format("2006-01-02")])
	}

	var balances BillingBalanceTotals
	var paidBalance int64
	if err := DB.Model(&User{}).Select("COALESCE(SUM(paid_quota), 0)").Scan(&paidBalance).Error; err != nil {
		return nil, err
	}
	balances.PaidQuota = BillingQuotaInt64(paidBalance)
	now := time.Now()
	var giftBalance int64
	if err := DB.Model(&GiftCredit{}).
		Where("status = ? AND remaining_quota > 0 AND expires_at > ?", GiftCreditStatusActive, now.Unix()).
		Select("COALESCE(SUM(remaining_quota), 0)").Scan(&giftBalance).Error; err != nil {
		return nil, err
	}
	balances.GiftQuota = BillingQuotaInt64(giftBalance)
	balances.TotalQuota = balances.PaidQuota + balances.GiftQuota
	var expiringGiftBalance int64
	if err := DB.Model(&GiftCredit{}).
		Where("status = ? AND remaining_quota > 0 AND expires_at > ? AND expires_at <= ?", GiftCreditStatusActive, now.Unix(), now.Add(7*24*time.Hour).Unix()).
		Select("COALESCE(SUM(remaining_quota), 0)").Scan(&expiringGiftBalance).Error; err != nil {
		return nil, err
	}
	balances.GiftExpiringInSevenDays = BillingQuotaInt64(expiringGiftBalance)
	return &BillingAdminSummary{
		Days: days, TimezoneOffsetMinutes: timezoneOffsetMinutes, GeneratedAt: common.GetTimestamp(),
		Daily: daily, PastThirtyDayAverage: dailyAverage(baseline), Balances: balances,
	}, nil
}

type QuotaTransactionPage struct {
	Items []*BillingQuotaTransaction `json:"items"`
	Total int64                      `json:"total"`
}

// BillingQuotaTransaction is the admin-report projection of the immutable
// quota ledger. Raw quota integers are encoded as strings so browsers never
// round balances above JavaScript's safe integer range.
type BillingQuotaTransaction struct {
	ID              int    `json:"id"`
	UserID          int    `json:"user_id"`
	Username        string `json:"username,omitempty"`
	DisplayName     string `json:"display_name,omitempty"`
	AccountType     string `json:"account_type"`
	EventType       string `json:"event_type"`
	QuotaDelta      string `json:"quota_delta"`
	PaidQuotaAfter  string `json:"paid_quota_after"`
	GiftQuotaAfter  string `json:"gift_quota_after"`
	TotalQuotaAfter string `json:"total_quota_after"`
	SourceType      string `json:"source_type"`
	SourceKey       string `json:"source_key"`
	GiftCreditID    int    `json:"gift_credit_id"`
	QuotaDebitID    int    `json:"quota_debit_id"`
	ExpiresAt       int64  `json:"expires_at"`
	CreatedAt       int64  `json:"created_at"`
}

func billingQuotaTransactionView(item *QuotaTransaction) *BillingQuotaTransaction {
	return &BillingQuotaTransaction{
		ID: item.Id, UserID: item.UserId, Username: item.Username, DisplayName: item.DisplayName,
		AccountType: item.AccountType, EventType: item.EventType,
		QuotaDelta:      strconv.FormatInt(int64(item.QuotaDelta), 10),
		PaidQuotaAfter:  strconv.FormatInt(int64(item.PaidQuotaAfter), 10),
		GiftQuotaAfter:  strconv.FormatInt(int64(item.GiftQuotaAfter), 10),
		TotalQuotaAfter: strconv.FormatInt(int64(item.TotalQuotaAfter), 10),
		SourceType:      item.SourceType, SourceKey: item.SourceKey,
		GiftCreditID: item.GiftCreditId, QuotaDebitID: item.QuotaDebitId,
		ExpiresAt: item.ExpiresAt, CreatedAt: item.CreatedAt,
	}
}

func GetQuotaTransactions(page, pageSize, userId int, accountType, eventType, sourceType string, startAt, endAt int64) (*QuotaTransactionPage, error) {
	if page <= 0 {
		page = 1
	}
	if pageSize <= 0 || pageSize > 200 {
		pageSize = 50
	}
	query := DB.Model(&QuotaTransaction{})
	if userId > 0 {
		query = query.Where("user_id = ?", userId)
	}
	if accountType = strings.TrimSpace(accountType); accountType != "" {
		query = query.Where("account_type = ?", accountType)
	}
	if eventType = strings.TrimSpace(eventType); eventType != "" {
		query = query.Where("event_type = ?", eventType)
	}
	if sourceType = strings.TrimSpace(sourceType); sourceType != "" {
		query = query.Where("source_type = ?", sourceType)
	}
	if startAt > 0 {
		query = query.Where("created_at >= ?", startAt)
	}
	if endAt > 0 {
		query = query.Where("created_at < ?", endAt)
	}
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, err
	}
	items := make([]*QuotaTransaction, 0)
	if err := query.Order("id DESC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&items).Error; err != nil {
		return nil, err
	}
	userIDs := make([]int, 0, len(items))
	seenUsers := make(map[int]struct{}, len(items))
	for _, item := range items {
		if _, ok := seenUsers[item.UserId]; ok {
			continue
		}
		seenUsers[item.UserId] = struct{}{}
		userIDs = append(userIDs, item.UserId)
	}
	if len(userIDs) > 0 {
		users := make([]User, 0, len(userIDs))
		if err := DB.Select("id", "username", "display_name").Where("id IN ?", userIDs).Find(&users).Error; err != nil {
			return nil, err
		}
		userByID := make(map[int]User, len(users))
		for _, user := range users {
			userByID[user.Id] = user
		}
		for _, item := range items {
			if user, ok := userByID[item.UserId]; ok {
				item.Username = user.Username
				item.DisplayName = user.DisplayName
			}
		}
	}
	views := make([]*BillingQuotaTransaction, 0, len(items))
	for _, item := range items {
		views = append(views, billingQuotaTransactionView(item))
	}
	return &QuotaTransactionPage{Items: views, Total: total}, nil
}
