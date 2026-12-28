package service

import (
	"errors"
	"math"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/poolwire"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/shopspring/decimal"
)

// Freeze the existing configured rates at stage authorization. Receipt values
// contain execution counts only; the provider cannot choose a price or currency.
func poolToolPriceSnapshot(modelName string) map[string]float64 {
	prices := map[string]float64{}
	for _, name := range []string{"web_search", "web_search_preview", "file_search"} {
		prices[name] = operation_setting.GetToolPriceForModel(name, modelName) / 1000
	}
	for _, quality := range []string{"low", "medium", "high"} {
		for _, size := range []string{"1024x1024", "1024x1536", "1536x1024"} {
			prices["image_generation:"+quality+":"+size] = operation_setting.GetGPTImage1PriceOnceCall(quality, size)
		}
	}
	prices["image_generation:default"] = operation_setting.GetGPTImage1PriceOnceCall("", "")
	return prices
}

func poolToolSurcharge(frozen poolStagePrice, usage *poolwire.Usage) (decimal.Decimal, error) {
	amount := decimal.Zero
	if usage == nil {
		return amount, nil
	}
	if usage.WebSearch < 0 || usage.WebSearch > 512 || usage.WebSearchPreview < 0 || usage.WebSearchPreview > 512 || usage.FileSearch < 0 || usage.FileSearch > 512 || len(usage.Images) > 512 {
		return amount, errors.New("pool_stage_tool_usage_out_of_range")
	}
	counts := map[string]int64{"web_search": usage.WebSearch, "web_search_preview": usage.WebSearchPreview, "file_search": usage.FileSearch}
	for _, item := range usage.Images {
		if len(item.Quality) > 16 || len(item.Size) > 32 {
			return amount, errors.New("pool_stage_tool_usage_out_of_range")
		}
		key := "image_generation:" + item.Quality + ":" + item.Size
		if _, ok := frozen.ToolPrices[key]; !ok {
			key = "image_generation:default"
		}
		counts[key]++
	}
	for name, count := range counts {
		if count == 0 {
			continue
		}
		price, ok := frozen.ToolPrices[name]
		if !ok || price < 0 || math.IsNaN(price) || math.IsInf(price, 0) {
			return amount, errors.New("pool_stage_tool_price_unknown")
		}
		amount = amount.Add(decimal.NewFromFloat(price).Mul(decimal.NewFromInt(count)))
	}
	return amount.Mul(decimal.NewFromFloat(frozen.QuotaPerUnit)).Mul(decimal.NewFromFloat(frozen.PriceData.GroupRatioInfo.GroupRatio)), nil
}

// The durable signed receipt already exists before the terminal response is
// released. Reuse it for the usage log, including tools in a failed stream that
// could not be replayed. Ordinary relay billing remains unchanged.
func poolStageToolSummary(info *relaycommon.RelayInfo, summary *textQuotaSummary) (decimal.Decimal, bool) {
	owner, ok := info.Billing.(*PoolStageBillingSettler)
	if !ok {
		return decimal.Zero, false
	}
	owner.mu.Lock()
	requestID, stage, confirmed := owner.request.RequestID, owner.stage, owner.confirmed
	owner.mu.Unlock()
	if !confirmed {
		return decimal.Zero, false
	}
	row, err := model.GetPoolBillingStage(requestID, stage)
	if err != nil || !row.HasBillableReceipt() && row.State != "settled" {
		return decimal.Zero, false
	}
	var frozen poolStagePrice
	var receipt poolwire.Claims
	if common.UnmarshalJsonStr(row.PriceSnapshotJSON, &frozen) != nil || common.UnmarshalJsonStr(row.ReceiptJSON, &receipt) != nil {
		return decimal.Zero, false
	}
	if frozen.DedicatedImage {
		quota, err := deliveredImageQuota(frozen, receipt.Usage)
		if err == nil {
			summary.dedicatedImageQuota = &quota
		}
		return decimal.Zero, true
	}
	amount, err := poolToolSurcharge(frozen, receipt.Usage)
	if err != nil {
		return decimal.Zero, false
	}
	if usage := receipt.Usage; usage != nil {
		summary.WebSearchCallCount = int(usage.WebSearch + usage.WebSearchPreview)
		summary.WebSearchPrice = frozen.ToolPrices["web_search"] * 1000
		if usage.WebSearchPreview > 0 && usage.WebSearch == 0 {
			summary.WebSearchPrice = frozen.ToolPrices["web_search_preview"] * 1000
		}
		summary.FileSearchCallCount = int(usage.FileSearch)
		summary.FileSearchPrice = frozen.ToolPrices["file_search"] * 1000
		for _, image := range usage.Images {
			price, exists := frozen.ToolPrices["image_generation:"+image.Quality+":"+image.Size]
			if !exists {
				price = frozen.ToolPrices["image_generation:default"]
			}
			summary.ImageGenerationCallPrice += price
		}
	}
	return amount, true
}
