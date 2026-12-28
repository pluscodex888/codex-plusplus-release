package model

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
)

// WalletLogUsage is a read-only denomination of settled wallet debits. Missing
// historical attribution is explicit; nominal log cost never guesses a split.
type WalletLogUsage struct {
	Status   string `json:"status"`
	Points   string `json:"points"`
	Vouchers string `json:"vouchers"`
}

func EnrichLogsWithWalletUsage(logs []*Log) error {
	rate, err := WalletQuotaPerCNY()
	if err != nil {
		return err
	}
	keys := []string{}
	for _, log := range logs {
		if log.Type != LogTypeConsume {
			continue
		}
		log.WalletUsage = &WalletLogUsage{Status: "unavailable", Points: "0", Vouchers: "0"}
		if log.Quota == 0 {
			log.WalletUsage.Status = "settled"
		} else if log.RequestId != "" {
			keys = append(keys, log.RequestId)
		}
	}
	if len(keys) == 0 {
		return nil
	}
	// A pool stage uses its own immutable billing reference. Ordinary wallet
	// settlement uses the request ID. Read all references in two bounded queries.
	var stages []PoolBillingStage
	if err := DB.Select("request_id", "billing_reference").Where("request_id IN ?", keys).Find(&stages).Error; err != nil {
		return err
	}
	refs := make(map[string]string)
	for _, key := range keys {
		refs[key] = key
	}
	for _, stage := range stages {
		refs[stage.BillingReference] = stage.RequestID
		keys = append(keys, stage.BillingReference)
	}
	var debits []QuotaDebit
	if err := DB.Select("user_id", "source_key", "paid_quota", "gift_quota", "refunded_paid_quota", "refunded_gift_quota").Where("source_key IN ?", keys).Find(&debits).Error; err != nil {
		return err
	}
	type identity struct {
		user    int
		request string
	}
	type split struct{ paid, gift int64 }
	totals := make(map[identity]split)
	for _, debit := range debits {
		id := identity{debit.UserId, refs[debit.SourceKey]}
		value := totals[id]
		value.paid += int64(debit.PaidQuota) - int64(debit.RefundedPaidQuota)
		value.gift += int64(debit.GiftQuota) - int64(debit.RefundedGiftQuota)
		totals[id] = value
	}
	unit := rate.Mul(decimal.New(7, -3))
	for _, log := range logs {
		if log.WalletUsage == nil || log.Quota <= 0 {
			continue
		}
		value, ok := totals[identity{log.UserId, log.RequestId}]
		if !ok || value.paid < 0 || value.gift < 0 || value.paid+value.gift != int64(log.Quota) {
			continue
		}
		log.WalletUsage = &WalletLogUsage{Status: "settled", Points: decimal.NewFromInt(value.paid).DivRound(unit, 12).String(), Vouchers: decimal.NewFromInt(value.gift).DivRound(unit, 12).String()}
	}
	return nil
}

// Public usage logs contain the result and wallet deduction only. Price/debug,
// token identity and timing fields are not sent to ordinary users.
func PublicWalletLogs(logs []*Log) []map[string]interface{} {
	rows := make([]map[string]interface{}, 0, len(logs))
	for _, log := range logs {
		var usage struct {
			CacheTokens *int `json:"cache_tokens"`
		}
		if err := common.UnmarshalJsonStr(log.Other, &usage); err != nil || (usage.CacheTokens != nil && *usage.CacheTokens < 0) {
			usage.CacheTokens = nil
		}
		rows = append(rows, map[string]interface{}{"id": log.Id, "user_id": log.UserId, "created_at": log.CreatedAt, "type": log.Type, "model_name": log.ModelName, "prompt_tokens": log.PromptTokens, "completion_tokens": log.CompletionTokens, "cache_read_tokens": usage.CacheTokens, "wallet_usage": log.WalletUsage})
	}
	return rows
}

func AttachWalletLogUsage(logs []*Log) {
	if err := EnrichLogsWithWalletUsage(logs); err != nil {
		// Never break the original log viewer or invent a charge on lookup failure.
		common.SysError("wallet log attribution lookup failed")
	}
}
