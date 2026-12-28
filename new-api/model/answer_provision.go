package model

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const answerProvisionDefaultTokenName = "Codex汉化增强版福利中转"

type AnswerProvisionInput struct {
	ExternalUserID string
	Username       string
	DisplayName    string
	Email          string
	Status         int
	Role           int
	Group          string
	UserQuota      int
	TokenName      string
	TokenQuota     int
	TokenUnlimited bool
	ClientIP       string
}

const AnswerIdentityProvider = answerIdentityProvider

func GetAnswerManagedToken(userID int) (*Token, error) {
	token := &Token{}
	err := DB.Where("user_id = ? AND name = ?", userID, answerProvisionDefaultTokenName).First(token).Error
	if err == nil {
		return token, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	legacyToken := &Token{}
	err = DB.Where("user_id = ? AND name IN ?", userID, []string{"default-client-api", "default relay"}).Order("id ASC").First(legacyToken).Error
	if err != nil {
		return nil, err
	}
	return legacyToken, nil
}

func UpdateAnswerManagedTokenGroup(token *Token, group string) error {
	if token == nil {
		return errors.New("managed token is required")
	}
	if err := DB.Model(token).Update("group", group).Error; err != nil {
		return err
	}
	token.Group = group
	if err := cacheAnswerProvisionToken(token); err != nil {
		common.SysLog("failed to update answer managed token cache: " + err.Error())
	}
	return nil
}

type AnswerProvisionCredential struct {
	APIKey    string `json:"api_key"`
	TokenName string `json:"token_name"`
	UserID    int    `json:"user_id"`
	TokenID   int    `json:"token_id"`
}

type AnswerRelayBalance struct {
	PointsEnabled       bool    `json:"points_enabled"`
	PointsBalance       string  `json:"points_balance,omitempty"`
	VoucherBalance      string  `json:"voucher_balance,omitempty"`
	WelfareUnitVouchers string  `json:"welfare_unit_vouchers,omitempty"`
	ExternalUserID      string  `json:"external_user_id"`
	Email               string  `json:"email"`
	UserID              int     `json:"user_id"`
	Quota               int     `json:"quota"`
	PaidQuota           int     `json:"paid_quota"`
	GiftQuota           int     `json:"gift_quota"`
	UsedQuota           int     `json:"used_quota"`
	QuotaPerUnit        float64 `json:"quota_per_unit"`
	AvailableAmount     float64 `json:"available_amount"`
	PaidAmount          float64 `json:"paid_amount"`
	GiftAmount          float64 `json:"gift_amount"`
	UsedAmount          float64 `json:"used_amount"`
	// Currency is explicit because Answer welfare values are RMB amounts.
	Currency            string `json:"currency"`
	UpdatedAt           int64  `json:"updated_at"`
	TokenID             int    `json:"token_id,omitempty"`
	TokenName           string `json:"token_name,omitempty"`
	TokenRemainQuota    int    `json:"token_remain_quota,omitempty"`
	TokenUnlimitedQuota bool   `json:"token_unlimited_quota,omitempty"`
	TokenUsedQuota      int    `json:"token_used_quota,omitempty"`
}

type AnswerWelfareCreditInput struct {
	Provision     AnswerProvisionInput
	BizKey        string
	Quota         int
	WelfareAmount int64
	Description   string
	CallerIP      string
}

type AnswerWelfareRedemptionInput struct {
	Provision AnswerProvisionInput
	Code      string
}

type AnswerWelfareRedemption struct {
	Amount  int64               `json:"amount"`
	Quota   int64               `json:"quota"`
	Balance *AnswerRelayBalance `json:"balance"`
}

type AnswerWelfareLedgerItem struct {
	VoucherAmount       string  `json:"voucher_amount,omitempty"`
	VoucherBalanceAfter string  `json:"voucher_balance_after,omitempty"`
	Id                  int     `json:"id"`
	CreatedAt           int64   `json:"created_at"`
	Amount              float64 `json:"amount"`
	BalanceAfter        float64 `json:"balance_after"`
	Currency            string  `json:"currency"`
	Action              string  `json:"action"`
	SourceType          string  `json:"source_type"`
	SourceKey           string  `json:"source_key"`
	Description         string  `json:"description"`
	QuotaAmount         int     `json:"quota_amount"`
	RemainingQuota      int     `json:"remaining_quota"`
	ExpiresAt           int64   `json:"expires_at"`
	CreditStatus        string  `json:"credit_status"`
}

type AnswerWelfareLedgerPage struct {
	Items []*AnswerWelfareLedgerItem `json:"items"`
	Total int64                      `json:"total"`
}

type AnswerMobileGiftCreditDetail struct {
	ID                      string `json:"id"`
	SourceType              string `json:"source_type"`
	OriginalAmount          string `json:"original_amount"`
	RemainingAmount         string `json:"remaining_amount"`
	ConsumedAmount          string `json:"consumed_amount"`
	ExpiredUnusedAmount     string `json:"expired_unused_amount"`
	ExpiresAt               int64  `json:"expires_at"`
	Status                  string `json:"status"`
	AllocationPolicyVersion string `json:"allocation_policy_version"`
	CreatedAt               int64  `json:"created_at"`
}

type AnswerMobileWalletDetails struct {
	PaidAmount     string                         `json:"paid_amount"`
	GiftAmount     string                         `json:"gift_amount"`
	Currency       string                         `json:"currency"`
	NextGiftExpiry int64                          `json:"next_gift_expiry"`
	GiftCredits    []AnswerMobileGiftCreditDetail `json:"gift_credits"`
	Page           int                            `json:"page"`
	PageSize       int                            `json:"page_size"`
	Total          int64                          `json:"total"`
}

type AnswerMobilePaidOrder struct {
	ID              string `json:"id"`
	TradeNo         string `json:"trade_no"`
	TopUpAmount     string `json:"topup_amount"`
	ChargedAmount   string `json:"charged_amount"`
	Currency        string `json:"currency"`
	PaymentMethod   string `json:"payment_method"`
	PaymentProvider string `json:"payment_provider"`
	Status          string `json:"status"`
	CreatedAt       int64  `json:"created_at"`
	CompletedAt     int64  `json:"completed_at"`
}

type AnswerMobilePaidOrderPage struct {
	Items    []AnswerMobilePaidOrder `json:"items"`
	Page     int                     `json:"page"`
	PageSize int                     `json:"page_size"`
	Total    int64                   `json:"total"`
}

var answerWelfareLedgerSources = []string{
	RewardTypeNewUser,
	"answer_provision",
	RewardTypeDevice,
	"redemption",
	"answer_welfare",
}

func EnsureAnswerProvisionDefaultCredential(input AnswerProvisionInput) (*AnswerProvisionCredential, error) {
	input = normalizeAnswerProvisionInput(input)
	if input.ExternalUserID == "" {
		return nil, fmt.Errorf("external_user_id is required")
	}
	var existingCount int64
	if err := DB.Model(&User{}).Where("identity_provider = ? AND external_user_id = ?", answerIdentityProvider, input.ExternalUserID).Count(&existingCount).Error; err != nil {
		return nil, err
	}
	requestedQuota := input.UserQuota
	if requestedQuota <= 0 {
		input.UserQuota = 0
	}

	user, err := ensureAnswerProvisionUser(input)
	if err != nil {
		return nil, err
	}
	if existingCount == 0 && requestedQuota <= 0 && common.NewUserRewardEnabled && common.NewUserRewardAmount > 0 {
		if _, rewardErr := GrantNewUserRewardForIP(user.Id, input.ClientIP); rewardErr != nil &&
			!errors.Is(rewardErr, ErrRewardClaimed) &&
			!errors.Is(rewardErr, ErrRewardDisabled) &&
			!errors.Is(rewardErr, ErrRewardDailyLimit) &&
			!errors.Is(rewardErr, ErrRewardIPLimit) &&
			!errors.Is(rewardErr, ErrRewardIPRequired) {
			return nil, rewardErr
		}
	}

	token, err := ensureAnswerProvisionToken(user.Id, input)
	if err != nil {
		return nil, err
	}

	return &AnswerProvisionCredential{
		APIKey:    formatAnswerProvisionAPIKey(token.Key),
		TokenName: token.Name,
		UserID:    user.Id,
		TokenID:   token.Id,
	}, nil
}

func GetAnswerRelayBalance(input AnswerProvisionInput) (*AnswerRelayBalance, error) {
	input = normalizeAnswerProvisionInput(input)
	if input.ExternalUserID == "" {
		return nil, fmt.Errorf("external_user_id is required")
	}
	user, err := ensureAnswerProvisionUser(input)
	if err != nil {
		return nil, err
	}
	return answerRelayBalanceFromUser(user.Id, input.TokenName)
}

func RedeemAnswerWelfareCode(input AnswerWelfareRedemptionInput) (*AnswerWelfareRedemption, error) {
	input.Provision = normalizeAnswerProvisionInput(input.Provision)
	input.Code = strings.TrimSpace(input.Code)
	if input.Provision.ExternalUserID == "" {
		return nil, fmt.Errorf("external_user_id is required")
	}
	if input.Code == "" {
		return nil, fmt.Errorf("redemption code is required")
	}
	user, err := ensureAnswerProvisionUser(input.Provision)
	if err != nil {
		return nil, err
	}
	quota, err := Redeem(input.Code, user.Id)
	if err != nil {
		return nil, err
	}
	balance, err := answerRelayBalanceFromUser(user.Id, input.Provision.TokenName)
	if err != nil {
		return nil, err
	}
	amount := answerWelfareDisplayAmountFloat(quota)
	return &AnswerWelfareRedemption{Amount: int64(math.Round(amount)), Quota: int64(quota), Balance: balance}, nil
}

func GetAnswerMobileWalletDetails(input AnswerProvisionInput, page, pageSize int) (*AnswerMobileWalletDetails, error) {
	balance, err := GetAnswerRelayBalance(input)
	if err != nil {
		return nil, err
	}
	details, err := GetUserWalletDetails(balance.UserID, page, pageSize)
	if err != nil {
		return nil, err
	}
	credits := make([]AnswerMobileGiftCreditDetail, 0, len(details.GiftCredits))
	for i := range details.GiftCredits {
		original, err := answerMobileQuotaAmount(details.GiftCredits[i].OriginalQuota)
		if err != nil {
			return nil, err
		}
		remaining, err := answerMobileQuotaAmount(details.GiftCredits[i].RemainingQuota)
		if err != nil {
			return nil, err
		}
		consumed, err := answerMobileQuotaAmount(details.GiftCredits[i].ConsumedQuota)
		if err != nil {
			return nil, err
		}
		expired, err := answerMobileQuotaAmount(details.GiftCredits[i].ExpiredUnusedQuota)
		if err != nil {
			return nil, err
		}
		credits = append(credits, AnswerMobileGiftCreditDetail{
			ID:                      details.GiftCredits[i].ID,
			SourceType:              details.GiftCredits[i].SourceType,
			OriginalAmount:          original,
			RemainingAmount:         remaining,
			ConsumedAmount:          consumed,
			ExpiredUnusedAmount:     expired,
			ExpiresAt:               details.GiftCredits[i].ExpiresAt,
			Status:                  details.GiftCredits[i].Status,
			AllocationPolicyVersion: details.GiftCredits[i].AllocationPolicyVersion,
			CreatedAt:               details.GiftCredits[i].CreatedAt,
		})
	}
	return &AnswerMobileWalletDetails{
		PaidAmount:     strconv.FormatFloat(balance.PaidAmount, 'f', 2, 64),
		GiftAmount:     strconv.FormatFloat(balance.GiftAmount, 'f', 2, 64),
		Currency:       balance.Currency,
		NextGiftExpiry: details.NextGiftExpiry,
		GiftCredits:    credits,
		Page:           details.Page,
		PageSize:       details.PageSize,
		Total:          details.Total,
	}, nil
}

func GetAnswerMobilePaidOrders(input AnswerProvisionInput, page, pageSize int) (*AnswerMobilePaidOrderPage, error) {
	balance, err := GetAnswerRelayBalance(input)
	if err != nil {
		return nil, err
	}
	if page < 1 {
		page = 1
	}
	if pageSize < 1 {
		pageSize = 20
	}
	if pageSize > 100 {
		pageSize = 100
	}
	query := DB.Model(&TopUp{}).
		Where("user_id = ? AND payment_provider IN ?", balance.UserID, cashTopUpPaymentProviders)
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, err
	}
	rows := make([]TopUp, 0, pageSize)
	if err := query.Order("create_time DESC, id DESC").
		Offset((page - 1) * pageSize).Limit(pageSize).Find(&rows).Error; err != nil {
		return nil, err
	}
	items := make([]AnswerMobilePaidOrder, 0, len(rows))
	for i := range rows {
		chargedAmount := strconv.FormatFloat(rows[i].Money, 'f', 2, 64)
		currency := "CNY"
		if rows[i].PricingVersion == TopUpPricingVersion {
			chargedAmount = fixedFinancialAmount(rows[i].ChargedAmount)
			if strings.TrimSpace(rows[i].PricingCurrency) != "" {
				currency = strings.TrimSpace(rows[i].PricingCurrency)
			}
		}
		items = append(items, AnswerMobilePaidOrder{
			ID:              "topup:" + rows[i].TradeNo,
			TradeNo:         rows[i].TradeNo,
			TopUpAmount:     strconv.FormatInt(rows[i].Amount, 10),
			ChargedAmount:   chargedAmount,
			Currency:        currency,
			PaymentMethod:   rows[i].PaymentMethod,
			PaymentProvider: rows[i].PaymentProvider,
			Status:          rows[i].Status,
			CreatedAt:       rows[i].CreateTime,
			CompletedAt:     rows[i].CompleteTime,
		})
	}
	return &AnswerMobilePaidOrderPage{Items: items, Page: page, PageSize: pageSize, Total: total}, nil
}

func answerMobileQuotaAmount(raw string) (string, error) {
	quota, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil || quota < 0 {
		return "", fmt.Errorf("invalid wallet quota amount")
	}
	if common.QuotaPerUnit <= 0 || math.IsNaN(common.QuotaPerUnit) || math.IsInf(common.QuotaPerUnit, 0) {
		return "", fmt.Errorf("invalid quota per unit")
	}
	rate := operation_setting.USDExchangeRate
	if rate <= 0 || math.IsNaN(rate) || math.IsInf(rate, 0) {
		return "", fmt.Errorf("invalid USD exchange rate")
	}
	amount := float64(quota) / common.QuotaPerUnit * rate
	return strconv.FormatFloat(math.Round(amount*100)/100, 'f', 2, 64), nil
}

// GetAnswerWelfareLedgers returns only promotional credit events that the
// Answer welfare center recognizes. Cash top-ups, administrative adjustments,
// refunds, expirations, and usage debits are intentionally excluded.
func GetAnswerWelfareLedgers(input AnswerProvisionInput, page, pageSize int) (*AnswerWelfareLedgerPage, error) {
	input = normalizeAnswerProvisionInput(input)
	if input.ExternalUserID == "" {
		return nil, fmt.Errorf("external_user_id is required")
	}
	if page <= 0 {
		page = 1
	}
	if pageSize <= 0 || pageSize > 200 {
		pageSize = 10
	}
	user := &User{}
	err := DB.Where("identity_provider = ? AND external_user_id = ?", answerIdentityProvider, input.ExternalUserID).First(user).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return &AnswerWelfareLedgerPage{Items: []*AnswerWelfareLedgerItem{}}, nil
	}
	if err != nil {
		return nil, err
	}
	query := DB.Model(&QuotaTransaction{}).
		Where("user_id = ?", user.Id).
		Where("account_type = ? AND event_type = ? AND quota_delta > 0", QuotaAccountGift, QuotaEventCredit).
		Where("source_type IN ?", answerWelfareLedgerSources)
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, err
	}
	transactions := make([]QuotaTransaction, 0, pageSize)
	if err := query.Order("id DESC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&transactions).Error; err != nil {
		return nil, err
	}
	creditIDs := make([]int, 0, len(transactions))
	for i := range transactions {
		if transactions[i].GiftCreditId > 0 {
			creditIDs = append(creditIDs, transactions[i].GiftCreditId)
		}
	}
	creditsByID := make(map[int]GiftCredit, len(creditIDs))
	if len(creditIDs) > 0 {
		credits := make([]GiftCredit, 0, len(creditIDs))
		if err := DB.Where("id IN ?", creditIDs).Find(&credits).Error; err != nil {
			return nil, err
		}
		for i := range credits {
			creditsByID[credits[i].Id] = credits[i]
		}
	}
	items := make([]*AnswerWelfareLedgerItem, 0, len(transactions))
	for i := range transactions {
		action, description := answerWelfareLedgerSourceLabel(transactions[i].SourceType)
		item := &AnswerWelfareLedgerItem{
			Id:           transactions[i].Id,
			CreatedAt:    transactions[i].CreatedAt,
			Amount:       answerWelfareDisplayAmountFloat(transactions[i].QuotaDelta),
			BalanceAfter: answerWelfareDisplayAmountFloat(transactions[i].TotalQuotaAfter),
			Currency:     "CNY",
			Action:       action,
			SourceType:   transactions[i].SourceType,
			SourceKey:    transactions[i].SourceKey,
			Description:  description,
			QuotaAmount:  transactions[i].QuotaDelta,
			ExpiresAt:    transactions[i].ExpiresAt,
		}
		if credit, ok := creditsByID[transactions[i].GiftCreditId]; ok {
			item.RemainingQuota = credit.RemainingQuota
			item.ExpiresAt = credit.ExpiresAt
			item.CreditStatus = credit.Status
		}
		if WalletPointsEnabled() {
			var err error
			item.VoucherAmount, err = answerVoucherUnits(transactions[i].QuotaDelta)
			if err != nil {
				return nil, err
			}
			item.VoucherBalanceAfter, err = answerVoucherUnits(transactions[i].GiftQuotaAfter)
			if err != nil {
				return nil, err
			}
		}
		items = append(items, item)
	}
	return &AnswerWelfareLedgerPage{Items: items, Total: total}, nil
}

func answerWelfareLedgerSourceLabel(source string) (string, string) {
	switch source {
	case RewardTypeNewUser, "answer_provision":
		return "registration_reward", "新用户注册赠送"
	case RewardTypeDevice:
		return "device_reward", "新设备赠送"
	case "redemption":
		return "channel_activation_reward", "渠道激活赠送"
	case "answer_welfare":
		return "exchange_received", "创作币兑换点券"
	default:
		return "", ""
	}
}

func answerWelfareDisplayAmountFloat(quota int) float64 {
	if common.QuotaPerUnit <= 0 {
		return float64(quota)
	}
	return float64(quota) / common.QuotaPerUnit
}

func CreditAnswerWelfareQuota(input AnswerWelfareCreditInput) (*AnswerRelayBalance, error) {
	input.Provision = normalizeAnswerProvisionInput(input.Provision)
	input.BizKey = strings.TrimSpace(input.BizKey)
	input.Description = strings.TrimSpace(input.Description)
	if input.Provision.ExternalUserID == "" {
		return nil, fmt.Errorf("external_user_id is required")
	}
	if input.BizKey == "" {
		return nil, fmt.Errorf("biz_key is required")
	}
	if input.Quota <= 0 && input.WelfareAmount > 0 {
		input.Quota = int(float64(input.WelfareAmount) * common.QuotaPerUnit)
	}
	if input.Quota <= 0 {
		return nil, fmt.Errorf("quota must be greater than zero")
	}

	user, err := ensureAnswerProvisionUser(input.Provision)
	if err != nil {
		return nil, err
	}

	var credited bool
	if err := DB.Transaction(func(tx *gorm.DB) error {
		topUp := &TopUp{}
		lockCol := answerProvisionTradeNoColumn()
		err := topUpForUpdateTx(tx).Where(lockCol+" = ?", input.BizKey).First(topUp).Error
		if err == nil {
			return validateAnswerWelfareTopUp(topUp, user.Id, input.Quota)
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}

		now := common.GetTimestamp()
		topUp = &TopUp{
			UserId:          user.Id,
			Amount:          int64(input.Quota),
			Money:           0,
			TradeNo:         input.BizKey,
			PaymentMethod:   "answer_welfare",
			PaymentProvider: "answer_welfare",
			CreateTime:      now,
			CompleteTime:    now,
			Status:          common.TopUpStatusSuccess,
		}
		if err := tx.Create(topUp).Error; err != nil {
			if isAnswerProvisionDuplicate(err) {
				dup := &TopUp{}
				if findErr := topUpForUpdateTx(tx).Where(lockCol+" = ?", input.BizKey).First(dup).Error; findErr != nil {
					return findErr
				}
				return validateAnswerWelfareTopUp(dup, user.Id, input.Quota)
			}
			return err
		}
		if _, err := CreditGiftQuotaTx(tx, user.Id, input.Quota, "answer_welfare", input.BizKey, giftQuotaExpiry(now)); err != nil {
			return err
		}
		credited = true
		return nil
	}); err != nil {
		return nil, err
	}

	if credited {
		refreshUserQuotaCache(user.Id)
		content := input.Description
		if content == "" {
			content = fmt.Sprintf("Answer 福利兑换入账 %s", logger.LogQuota(input.Quota))
		}
		RecordTopupLog(user.Id, content, input.CallerIP, "answer_welfare", "answer_welfare")
	}

	return answerRelayBalanceFromUser(user.Id, input.Provision.TokenName)
}

func answerRelayBalanceFromUser(userID int, tokenName string) (*AnswerRelayBalance, error) {
	user := &User{}
	quotaChanged := false
	if err := DB.Transaction(func(tx *gorm.DB) error {
		now := common.GetTimestamp()
		expired, err := expireGiftQuotaTx(tx, userID, now)
		if err != nil {
			return err
		}
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(user, "id = ?", userID).Error; err != nil {
			return err
		}
		reconciled, err := reconcileGiftQuotaLedgerTx(tx, user, now)
		if err != nil {
			return err
		}
		quotaChanged = expired > 0 || reconciled
		return nil
	}); err != nil {
		return nil, err
	}
	if quotaChanged {
		refreshUserQuotaCache(userID)
	}

	// The authoritative available balance is permanent paid quota plus the
	// unexpired gift-credit buckets. Do not expose the legacy total aggregate:
	// older rows can be stale until the gift ledger is reconciled above.
	totalQuota := user.PaidQuota + user.GiftQuota
	totalAmount, err := answerRelayDisplayAmountCNY(totalQuota)
	if err != nil {
		return nil, err
	}
	paidAmount, err := answerRelayDisplayAmountCNY(user.PaidQuota)
	if err != nil {
		return nil, err
	}
	giftAmount, err := answerRelayDisplayAmountCNY(user.GiftQuota)
	if err != nil {
		return nil, err
	}
	usedAmount, err := answerRelayDisplayAmountCNY(user.UsedQuota)
	if err != nil {
		return nil, err
	}
	balance := &AnswerRelayBalance{
		UserID:          user.Id,
		Email:           user.Email,
		Quota:           totalQuota,
		PaidQuota:       user.PaidQuota,
		GiftQuota:       user.GiftQuota,
		UsedQuota:       user.UsedQuota,
		QuotaPerUnit:    common.QuotaPerUnit,
		AvailableAmount: totalAmount,
		PaidAmount:      paidAmount,
		GiftAmount:      giftAmount,
		UsedAmount:      usedAmount,
		Currency:        "CNY",
		UpdatedAt:       common.GetTimestamp(),
	}
	if user.ExternalUserID != nil {
		balance.ExternalUserID = *user.ExternalUserID
	}

	tokenName = strings.TrimSpace(tokenName)
	if tokenName != "" {
		token := &Token{}
		if err := DB.Where("user_id = ? AND name = ?", user.Id, tokenName).First(token).Error; err == nil {
			balance.TokenID = token.Id
			balance.TokenName = token.Name
			balance.TokenRemainQuota = token.RemainQuota
			balance.TokenUnlimitedQuota = token.UnlimitedQuota
			// An unlimited token has no remaining cap. Its historical debit
			// counter may be negative; keep that storage value out of the
			// non-negative quota response contract without changing the ledger.
			if token.UnlimitedQuota && balance.TokenRemainQuota < 0 {
				balance.TokenRemainQuota = 0
			}
			balance.TokenUsedQuota = token.UsedQuota
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
	}
	if err := populateAnswerWalletUnits(balance); err != nil {
		return nil, err
	}
	return balance, nil
}

func validateAnswerWelfareTopUp(topUp *TopUp, userID int, quota int) error {
	if topUp == nil {
		return fmt.Errorf("answer welfare topup not found")
	}
	if topUp.UserId != userID {
		return fmt.Errorf("biz_key belongs to another user")
	}
	if topUp.PaymentProvider != "answer_welfare" || topUp.PaymentMethod != "answer_welfare" {
		return fmt.Errorf("biz_key belongs to another payment provider")
	}
	if topUp.Status != common.TopUpStatusSuccess {
		return fmt.Errorf("biz_key topup status is not success")
	}
	if topUp.Amount != int64(quota) {
		return fmt.Errorf("biz_key amount mismatch")
	}
	return nil
}

func answerRelayDisplayAmountCNY(quota int) (float64, error) {
	if quota < 0 {
		return 0, fmt.Errorf("relay quota cannot be negative")
	}
	if common.QuotaPerUnit <= 0 || math.IsNaN(common.QuotaPerUnit) || math.IsInf(common.QuotaPerUnit, 0) {
		return 0, fmt.Errorf("invalid quota per unit")
	}
	rate := operation_setting.USDExchangeRate
	if rate <= 0 || math.IsNaN(rate) || math.IsInf(rate, 0) {
		return 0, fmt.Errorf("invalid USD exchange rate")
	}
	amount := float64(quota) / common.QuotaPerUnit * rate
	return math.Round(amount*100) / 100, nil
}

func answerProvisionTradeNoColumn() string {
	if common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		return `"trade_no"`
	}
	return "`trade_no`"
}

func normalizeAnswerProvisionInput(input AnswerProvisionInput) AnswerProvisionInput {
	input.ExternalUserID = strings.TrimSpace(input.ExternalUserID)
	input.Username = strings.TrimSpace(input.Username)
	input.DisplayName = strings.TrimSpace(input.DisplayName)
	input.Email = NormalizeEmail(input.Email)
	input.Group = strings.TrimSpace(input.Group)
	if input.Group == "" {
		input.Group = "default"
	}
	input.TokenName = strings.TrimSpace(input.TokenName)
	input.ClientIP = strings.TrimSpace(input.ClientIP)
	if input.TokenName == "" {
		input.TokenName = answerProvisionDefaultTokenName
	}
	if input.Status == 0 {
		input.Status = common.UserStatusEnabled
	}
	if input.Role == 0 {
		input.Role = common.RoleCommonUser
	}
	return input
}

func ensureAnswerProvisionUser(input AnswerProvisionInput) (*User, error) {
	provider := answerIdentityProvider
	user := &User{}
	err := DB.Where("identity_provider = ? AND external_user_id = ?", provider, input.ExternalUserID).First(user).Error
	if err == nil {
		updated, updateErr := updateAnswerProvisionUser(user, input)
		if updateErr == nil {
			updateErr = ensureAnswerProvisionProjection(updated)
		}
		return updated, updateErr
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}

	user = &User{
		Username:         answerProvisionUsername(input, 0),
		Password:         "",
		DisplayName:      answerProvisionDisplayName(input),
		Role:             input.Role,
		Status:           input.Status,
		Email:            claimableAnswerIdentityEmail(input.Email, 0),
		Group:            input.Group,
		Quota:            0,
		PaidQuota:        0,
		GiftQuota:        0,
		IdentityProvider: &provider,
		ExternalUserID:   &input.ExternalUserID,
		ExternalRoleID:   input.Role,
		ExternalSyncedAt: time.Now().Unix(),
		RegisterClientIP: input.ClientIP,
	}
	user.SetSetting(dto.UserSetting{})
	if err := DB.Transaction(func(tx *gorm.DB) error {
		if err := user.InsertWithTx(tx, 0); err != nil {
			return err
		}
		if input.UserQuota <= 0 {
			return nil
		}
		_, err := CreditGiftQuotaTx(
			tx,
			user.Id,
			input.UserQuota,
			"answer_provision",
			fmt.Sprintf("answer-provision:%s", input.ExternalUserID),
			giftQuotaExpiry(common.GetTimestamp()),
		)
		return err
	}); err != nil {
		if isAnswerProvisionDuplicate(err) {
			refetched := &User{}
			refetchErr := DB.Where("identity_provider = ? AND external_user_id = ?", provider, input.ExternalUserID).First(refetched).Error
			if refetchErr == nil {
				updated, updateErr := updateAnswerProvisionUser(refetched, input)
				if updateErr == nil {
					updateErr = ensureAnswerProvisionProjection(updated)
				}
				return updated, updateErr
			}
		}
		return nil, err
	}
	if err := DB.First(user, "id = ?", user.Id).Error; err != nil {
		return nil, err
	}
	if err := updateUserCache(*user); err != nil {
		return nil, err
	}
	if err := ensureAnswerProvisionProjection(user); err != nil {
		return nil, err
	}
	if DB.Migrator().HasTable(&Team{}) {
		if err := EnsureDefaultTeamsForUser(user.Id); err != nil {
			return nil, err
		}
	}
	return user, nil
}

func ensureAnswerProvisionProjection(user *User) error {
	if user == nil || user.IdentityProvider == nil || *user.IdentityProvider != answerIdentityProvider || user.ExternalUserID == nil || *user.ExternalUserID == "" {
		return nil
	}
	var state EnterpriseMemberProjectionState
	if err := DB.Where("id = ? AND status = ?", 1, "ACTIVE").First(&state).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		return err
	}
	row := EnterpriseMemberProjection{AnswerAccountID: *user.ExternalUserID, MembershipStatus: "UNKNOWN", Generation: state.ActiveGeneration, UpdatedAt: common.GetTimestamp()}
	if err := DB.Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error; err != nil {
		return err
	}
	if EnterpriseMemberProvisionResolver != nil {
		if err := EnterpriseMemberProvisionResolver(*user.ExternalUserID); err != nil {
			// Provisioning remains available while the fail-closed UNKNOWN row
			// hides the Agent entry. A later provision/reconciliation retries the
			// authoritative point query.
			common.SysLog("enterprise member context point query failed")
		}
	}
	return nil
}

func updateAnswerProvisionUser(user *User, input AnswerProvisionInput) (*User, error) {
	updates := map[string]any{
		"display_name":       answerProvisionDisplayName(input),
		"status":             input.Status,
		"group":              input.Group,
		"identity_provider":  answerIdentityProvider,
		"external_user_id":   input.ExternalUserID,
		"external_role_id":   input.Role,
		"external_synced_at": time.Now().Unix(),
	}
	if user.RegisterClientIP == "" && input.ClientIP != "" {
		updates["register_client_ip"] = input.ClientIP
	}
	if email := claimableAnswerIdentityEmail(input.Email, user.Id); email != "" {
		updates["email"] = email
	}
	if username := answerProvisionUsername(input, user.Id); username != "" && username != user.Username {
		updates["username"] = username
	}
	if err := DB.Model(user).Updates(updates).Error; err != nil {
		return nil, err
	}
	if err := DB.First(user, "id = ?", user.Id).Error; err != nil {
		return nil, err
	}
	if err := updateUserCache(*user); err != nil {
		return nil, err
	}
	return user, nil
}

func ensureAnswerProvisionToken(userID int, input AnswerProvisionInput) (*Token, error) {
	token := &Token{}
	err := DB.Where("user_id = ? AND name = ?", userID, input.TokenName).First(token).Error
	if err == nil {
		// A relay-pool switch is authoritative for the existing managed token.
		// Routine Answer provisioning still sends the default group, so do not
		// silently undo an explicit non-default pool selection on refresh.
		group := input.Group
		if token.Group != "" && token.Group != "default" && group == "default" {
			group = token.Group
		}
		oldKey := token.Key
		if strings.TrimSpace(token.Key) == "" {
			key, genErr := common.GenerateKey()
			if genErr != nil {
				return nil, genErr
			}
			token.Key = key
		}
		token.Status = common.TokenStatusEnabled
		token.ExpiredTime = -1
		token.RemainQuota = input.TokenQuota
		token.UnlimitedQuota = input.TokenUnlimited
		token.ModelLimitsEnabled = false
		token.ModelLimits = ""
		token.Group = group
		token.CrossGroupRetry = true
		if err := DB.Model(token).Select("key", "status", "expired_time", "remain_quota", "unlimited_quota", "model_limits_enabled", "model_limits", "group", "cross_group_retry").Updates(token).Error; err != nil {
			return nil, err
		}
		if common.RedisEnabled && oldKey != "" && oldKey != token.Key {
			_ = cacheDeleteToken(oldKey)
		}
		if err := cacheAnswerProvisionToken(token); err != nil {
			common.SysLog("failed to update answer provision token cache: " + err.Error())
		}
		return token, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}

	key, err := common.GenerateKey()
	if err != nil {
		return nil, err
	}
	now := time.Now().Unix()
	allowIPs := ""
	token = &Token{
		UserId:             userID,
		Key:                key,
		Status:             common.TokenStatusEnabled,
		Name:               input.TokenName,
		CreatedTime:        now,
		AccessedTime:       now,
		ExpiredTime:        -1,
		RemainQuota:        input.TokenQuota,
		UnlimitedQuota:     input.TokenUnlimited,
		ModelLimitsEnabled: false,
		ModelLimits:        "",
		AllowIps:           &allowIPs,
		UsedQuota:          0,
		Group:              input.Group,
		CrossGroupRetry:    true,
	}
	if err := DB.Create(token).Error; err != nil {
		if isAnswerProvisionDuplicate(err) {
			existing := &Token{}
			if findErr := DB.Where("user_id = ? AND name = ?", userID, input.TokenName).First(existing).Error; findErr == nil {
				return existing, nil
			}
		}
		return nil, err
	}
	if err := cacheAnswerProvisionToken(token); err != nil {
		common.SysLog("failed to cache answer provision token: " + err.Error())
	}
	return token, nil
}

func cacheAnswerProvisionToken(token *Token) error {
	if !common.RedisEnabled || token == nil {
		return nil
	}
	return cacheSetToken(*token)
}

func answerProvisionUsername(input AnswerProvisionInput, excludeUserID int) string {
	base := trimRunes(strings.TrimSpace(input.Username), UserNameMaxLength)
	if base != "" && answerIdentityUsernameAvailable(base, excludeUserID) {
		return base
	}
	sum := sha256.Sum256([]byte(input.ExternalUserID))
	fallback := trimRunes("answer"+hex.EncodeToString(sum[:])[:14], UserNameMaxLength)
	if fallback != "" && answerIdentityUsernameAvailable(fallback, excludeUserID) {
		return fallback
	}
	for i := 1; i <= 99; i++ {
		suffix := fmt.Sprintf("%02d", i)
		candidate := trimRunes(fallback, UserNameMaxLength-len(suffix)) + suffix
		if answerIdentityUsernameAvailable(candidate, excludeUserID) {
			return candidate
		}
	}
	return fallback
}

func answerProvisionDisplayName(input AnswerProvisionInput) string {
	displayName := strings.TrimSpace(input.DisplayName)
	if displayName == "" {
		displayName = strings.TrimSpace(input.Username)
	}
	if displayName == "" {
		displayName = NormalizeEmail(input.Email)
	}
	if displayName == "" {
		displayName = "Answer User"
	}
	return trimRunes(displayName, 20)
}

func formatAnswerProvisionAPIKey(key string) string {
	key = strings.TrimSpace(key)
	if key == "" || strings.HasPrefix(key, "sk-") {
		return key
	}
	return "sk-" + key
}

func isAnswerProvisionDuplicate(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "unique constraint") ||
		strings.Contains(msg, "duplicate") ||
		strings.Contains(msg, "duplicated key")
}
