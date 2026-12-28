package model

import (
	"sort"
	"strings"

	"github.com/QuantumNous/new-api/common"
)

type WalletTransaction struct {
	Id                        string  `json:"id"`
	UserId                    int     `json:"user_id"`
	Email                     string  `json:"email,omitempty"`
	Username                  string  `json:"username,omitempty"`
	DisplayName               string  `json:"display_name,omitempty"`
	TransactionType           string  `json:"transaction_type"`
	Amount                    float64 `json:"amount"`
	Money                     float64 `json:"money"`
	TradeNo                   string  `json:"trade_no"`
	PaymentMethod             string  `json:"payment_method"`
	PaymentProvider           string  `json:"payment_provider"`
	CreateTime                int64   `json:"create_time"`
	CompleteTime              int64   `json:"complete_time"`
	Status                    string  `json:"status"`
	PricingVersion            int     `json:"pricing_version"`
	BaseAmount                string  `json:"base_amount,omitempty"`
	HandlingFeeAmount         string  `json:"handling_fee_amount,omitempty"`
	ChargedAmount             string  `json:"charged_amount,omitempty"`
	PricingCurrency           string  `json:"pricing_currency,omitempty"`
	HandlingFeeBasisPoints    int     `json:"handling_fee_basis_points"`
	HandlingFeeRole           string  `json:"handling_fee_role,omitempty"`
	RefundedBaseAmount        string  `json:"refunded_base_amount,omitempty"`
	RefundedHandlingFeeAmount string  `json:"refunded_handling_fee_amount,omitempty"`
	RefundedChargedAmount     string  `json:"refunded_charged_amount,omitempty"`
	LastReconciliationID      string  `json:"last_reconciliation_id,omitempty"`
	LastReconciliationStatus  string  `json:"last_reconciliation_status,omitempty"`
	LastReconciliationAt      string  `json:"last_reconciliation_at,omitempty"`
	LastReconciliationMessage string  `json:"last_reconciliation_message,omitempty"`
}

func GetUserWalletTransactions(userId int, keyword string, pageInfo *common.PageInfo) ([]*WalletTransaction, int64, error) {
	return getWalletTransactions(userId, false, keyword, pageInfo)
}

func GetAllWalletTransactions(keyword string, pageInfo *common.PageInfo) ([]*WalletTransaction, int64, error) {
	return getWalletTransactions(0, true, keyword, pageInfo)
}

func getWalletTransactions(userId int, allUsers bool, keyword string, pageInfo *common.PageInfo) ([]*WalletTransaction, int64, error) {
	topUpQuery := DB.Model(&TopUp{})
	includeRewards := !allUsers
	if allUsers {
		topUpQuery = topUpQuery.Where("payment_provider IN ?", cashTopUpPaymentProviders)
	} else {
		topUpQuery = topUpQuery.Where("payment_provider <> ?", "new_user_reward")
	}
	rewardQuery := DB.Model(&RewardGrant{}).Where("status = ?", RewardStatusPaid)
	if !allUsers {
		cutoff := topUpQueryCutoff()
		topUpQuery = topUpQuery.Where("user_id = ? AND create_time >= ?", userId, cutoff)
		rewardQuery = rewardQuery.Where("user_id = ? AND created_at >= ?", userId, cutoff)
	}
	if strings.TrimSpace(keyword) != "" {
		pattern, err := sanitizeLikePattern(keyword)
		if err != nil {
			return nil, 0, err
		}
		// Resolve registered emails before pagination so both paid and pending
		// orders are searchable without loading the whole order table.
		userIDsByEmail := DB.Model(&User{}).
			Select("id").
			Where("email LIKE ? ESCAPE '!'", pattern)
		topUpQuery = topUpQuery.Where("trade_no LIKE ? ESCAPE '!' OR user_id IN (?)", pattern, userIDsByEmail)
		if includeRewards {
			rewardQuery = rewardQuery.Where("biz_key LIKE ? ESCAPE '!'", pattern)
		}
	}
	var topUpCount, rewardCount int64
	if err := topUpQuery.Count(&topUpCount).Error; err != nil {
		return nil, 0, err
	}
	if includeRewards {
		if err := rewardQuery.Count(&rewardCount).Error; err != nil {
			return nil, 0, err
		}
	}
	fetchLimit := pageInfo.GetStartIdx() + pageInfo.GetPageSize()
	var topUps []*TopUp
	if err := topUpQuery.Order("create_time DESC, id DESC").Limit(fetchLimit).Find(&topUps).Error; err != nil {
		return nil, 0, err
	}
	var rewards []*RewardGrant
	if includeRewards {
		if err := rewardQuery.Order("created_at DESC, id DESC").Limit(fetchLimit).Find(&rewards).Error; err != nil {
			return nil, 0, err
		}
	}
	epayTradeNos := make([]string, 0, len(topUps))
	for _, item := range topUps {
		if item.PaymentProvider == PaymentProviderEpay {
			epayTradeNos = append(epayTradeNos, item.TradeNo)
		}
	}
	latestReconciliations, err := LatestEpayOrderReconciliations(epayTradeNos)
	if err != nil {
		return nil, 0, err
	}
	items := make([]*WalletTransaction, 0, len(topUps)+len(rewards))
	for _, item := range topUps {
		baseAmount, handlingFeeAmount, chargedAmount := item.BaseAmount, item.HandlingFeeAmount, item.ChargedAmount
		refundedBaseAmount, refundedHandlingAmount, refundedChargedAmount := item.RefundedBaseAmount, item.RefundedHandlingAmount, item.RefundedChargedAmount
		if item.PricingVersion == TopUpPricingVersion {
			// SQL DECIMAL drivers do not agree on whether trailing zeroes are
			// retained when scanning into strings. The wallet API is a financial
			// display contract, so always expose the persisted split at scale 6.
			baseAmount = fixedFinancialAmount(baseAmount)
			handlingFeeAmount = fixedFinancialAmount(handlingFeeAmount)
			chargedAmount = fixedFinancialAmount(chargedAmount)
			refundedBaseAmount = fixedFinancialAmount(refundedBaseAmount)
			refundedHandlingAmount = fixedFinancialAmount(refundedHandlingAmount)
			refundedChargedAmount = fixedFinancialAmount(refundedChargedAmount)
		}
		transaction := &WalletTransaction{
			Id: "topup:" + item.TradeNo, UserId: item.UserId, TransactionType: "topup",
			Amount: float64(item.Amount), Money: item.Money, TradeNo: item.TradeNo,
			PaymentMethod: item.PaymentMethod, PaymentProvider: item.PaymentProvider,
			CreateTime: item.CreateTime, CompleteTime: item.CompleteTime, Status: item.Status,
			PricingVersion: item.PricingVersion, BaseAmount: baseAmount,
			HandlingFeeAmount: handlingFeeAmount, ChargedAmount: chargedAmount,
			PricingCurrency: item.PricingCurrency, HandlingFeeBasisPoints: item.HandlingFeeBasisPoints,
			HandlingFeeRole: item.HandlingFeeRole, RefundedBaseAmount: refundedBaseAmount,
			RefundedHandlingFeeAmount: refundedHandlingAmount,
			RefundedChargedAmount:     refundedChargedAmount,
		}
		if reconciliation, ok := latestReconciliations[item.TradeNo]; ok {
			transaction.LastReconciliationID = reconciliation.ReconciliationID
			transaction.LastReconciliationStatus = reconciliation.ResultStatus
			transaction.LastReconciliationAt = reconciliation.QueriedAt
			transaction.LastReconciliationMessage = reconciliation.ProviderMessage
		}
		items = append(items, transaction)
	}
	for _, item := range rewards {
		kind := "new_user_reward"
		if item.RewardType == RewardTypeDevice {
			kind = "device_reward"
		}
		items = append(items, &WalletTransaction{Id: "reward:" + item.BizKey, UserId: item.UserId, TransactionType: kind, Amount: item.Amount, TradeNo: item.BizKey, PaymentMethod: kind, PaymentProvider: "reward", CreateTime: item.CreatedAt, CompleteTime: item.CreatedAt, Status: common.TopUpStatusSuccess})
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
		if err := DB.Select("id", "email", "username", "display_name").Where("id IN ?", userIDs).Find(&users).Error; err != nil {
			return nil, 0, err
		}
		userByID := make(map[int]User, len(users))
		for _, user := range users {
			userByID[user.Id] = user
		}
		for _, item := range items {
			if user, ok := userByID[item.UserId]; ok {
				item.Email = user.Email
				item.Username = user.Username
				item.DisplayName = user.DisplayName
			}
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].CreateTime > items[j].CreateTime })
	start := pageInfo.GetStartIdx()
	if start >= len(items) {
		return []*WalletTransaction{}, topUpCount + rewardCount, nil
	}
	end := start + pageInfo.GetPageSize()
	if end > len(items) {
		end = len(items)
	}
	return items[start:end], topUpCount + rewardCount, nil
}
