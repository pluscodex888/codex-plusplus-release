package service

import (
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/require"
	"math"
	"testing"
)

func TestTeamUsagePriceAcceptsNormalTokenSentinel(t *testing.T) {
	price := types.PriceData{UsePrice: false, ModelPrice: -1, ModelRatio: .35, CompletionRatio: 5, CacheRatio: .142857, CacheCreationRatio: 1, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: .11}, OtherRatios: map[string]float64{"reasoning_effort": 1.5}}
	require.True(t, validTeamUsagePrice(price))
	for _, change := range []func(*types.PriceData){
		func(p *types.PriceData) { p.UsePrice = true }, func(p *types.PriceData) { p.ModelPrice = -2 },
		func(p *types.PriceData) { p.ModelPrice = math.NaN() }, func(p *types.PriceData) { p.ModelPrice = math.Inf(1) },
		func(p *types.PriceData) { p.ModelRatio = -1 }, func(p *types.PriceData) { p.CompletionRatio = -1 },
		func(p *types.PriceData) { p.GroupRatioInfo.GroupRatio = -1 },
	} {
		bad := price
		change(&bad)
		require.False(t, validTeamUsagePrice(bad))
	}
	request := types.PriceData{UsePrice: true, ModelPrice: .0014, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}}
	require.True(t, validTeamUsagePrice(request))
}
