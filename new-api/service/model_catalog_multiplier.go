package service

import (
	"math"
	"sort"
	"time"

	"github.com/QuantumNous/new-api/dto"
)

// AttachModelPriceMultipliers is additive discovery metadata, not billing.
// The common quota-to-points denomination cancels in cost / median(cost), so
// there is no second hard-coded money/points conversion here. Token models
// compare ordinary uncached 1M input; per-call models use a separate median.
// Pool metadata already includes the effective GPT virtual-pool discount.
func AttachModelPriceMultipliers(models []dto.OpenAIModels) error {
	prices := make(map[string]PoolModelPrice, len(models))
	for start := 0; start < len(models); start += PoolPriceCatalogMaxModels {
		end := min(start+PoolPriceCatalogMaxModels, len(models))
		names := make([]string, 0, end-start)
		for _, m := range models[start:end] {
			names = append(names, m.Id)
		}
		snapshot, err := GetPoolPriceCatalog(names, time.Now())
		if err != nil {
			return err
		}
		for _, price := range snapshot.Models {
			prices[price.Model] = price
		}
	}
	attachModelPriceMultipliers(models, prices)
	return nil
}

func attachModelPriceMultipliers(models []dto.OpenAIModels, prices map[string]PoolModelPrice) {
	type costRange struct {
		low, high float64
		unit      string
	}
	costs := make(map[string]costRange)
	samples := make(map[string][]float64)
	for _, m := range models {
		p, ok := prices[m.Id]
		if !ok || !p.PriceKnown {
			continue
		}
		var base float64
		var unit string
		switch {
		case p.PriceType == "token" && p.Raw.ModelRatio != nil:
			base, unit = *p.Raw.ModelRatio*1e6, "input_1m_median"
		case p.PriceType == "per_call" && p.Raw.ModelPrice != nil:
			// QuotaPerUnit is common to this separate per-call population.
			base, unit = *p.Raw.ModelPrice, "per_call_median"
		default:
			continue
		}
		if !validCatalogCost(base) {
			continue
		}
		low, high := math.Inf(1), float64(0)
		for _, pool := range m.Pools {
			factor, known := m.PoolRatios[pool]
			if !known || !m.PoolEnabled[pool] || !validCatalogCost(factor) {
				continue
			}
			cost := base * factor
			if !validCatalogCost(cost) {
				continue
			}
			low, high = math.Min(low, cost), math.Max(high, cost)
		}
		if math.IsInf(low, 1) {
			continue
		}
		if _, duplicate := costs[m.Id]; duplicate {
			continue
		}
		costs[m.Id] = costRange{low, high, unit}
		// Free models must not move the paid comparison baseline to zero.
		if low > 0 {
			samples[unit] = append(samples[unit], low)
		}
	}
	medians := make(map[string]float64)
	for unit, values := range samples {
		sort.Float64s(values)
		n := len(values)
		medians[unit] = values[(n-1)/2]/2 + values[n/2]/2
	}
	for i := range models {
		models[i].PriceMultiplier, models[i].PriceMultiplierMax = nil, nil
		models[i].PriceMultiplierBasis = ""
		cost, known := costs[models[i].Id]
		if !known {
			continue
		}
		median := medians[cost.unit]
		if median <= 0 {
			continue
		}
		low, high := cost.low/median, cost.high/median
		if !validCatalogCost(low) || !validCatalogCost(high) {
			continue
		}
		models[i].PriceMultiplier = &low
		models[i].PriceMultiplierBasis = cost.unit
		if high != low {
			models[i].PriceMultiplierMax = &high
		}
	}
}

func validCatalogCost(value float64) bool {
	return value >= 0 && !math.IsNaN(value) && !math.IsInf(value, 0)
}
