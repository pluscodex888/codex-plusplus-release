package ratio_setting

import (
	"math"
	"strings"
)

// GPTLongContextPriceThresholdTokens is the exclusive input-context boundary
// for the GPT long-context surcharge.  A request with exactly 272,000 input
// tokens remains on the normal price; only a larger context is doubled.
const GPTLongContextPriceThresholdTokens int64 = 272000

// GPTLongContextPriceMultiplier is applied to token billing when the input
// context crosses GPTLongContextPriceThresholdTokens.
const GPTLongContextPriceMultiplier = 2.0

// IsGPTModel identifies the GPT family for the long-context policy.  Other
// OpenAI families such as o1/o3 are intentionally not included.
func IsGPTModel(modelName string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(modelName)), "gpt-")
}

// GPTLongContextMultiplier returns the multiplier for an input context.  The
// caller must only use this for token-based billing; fixed per-request prices
// do not have an input-token price to double.
func GPTLongContextMultiplier(modelName string, inputContextTokens int64) float64 {
	if IsGPTModel(modelName) && inputContextTokens > GPTLongContextPriceThresholdTokens {
		return GPTLongContextPriceMultiplier
	}
	return 1
}

// officialMapValue resolves the exact default entry first, then the wildcard
// entries used by the built-in catalog (for example gpt-4-gizmo-*).
func officialMapValue(values map[string]float64, modelName string) (float64, bool) {
	name := FormatMatchingModelName(strings.TrimSpace(modelName))
	if value, ok := values[name]; ok {
		return value, true
	}
	for pattern, value := range values {
		if strings.HasSuffix(pattern, "*") && strings.HasPrefix(name, strings.TrimSuffix(pattern, "*")) {
			return value, true
		}
	}
	return 0, false
}

// OfficialTokenPricing exposes the built-in provider baseline for comparison
// on the pricing page.  It never uses administrator overrides, so the UI can
// show the live configured price alongside the official API baseline.
func OfficialTokenPricing(modelName string) (modelRatio, completionRatio, cacheRatio, createCacheRatio float64, ok bool) {
	// Standard public API prices checked 2026-10-28. Comparison only;
	// never change configured billing ratios through this catalog.
	// Sources: developers.openai.com/api/docs/pricing and
	// platform.claude.com/docs/en/about-claude/pricing.
	if price, found := officialComparisonPrices[strings.TrimSuffix(modelName, "-thinking")]; found {
		return price[0] / 2, price[1] / price[0], price[2] / price[0], price[3] / price[0], true
	}
	modelRatio, ok = officialMapValue(defaultModelRatio, modelName)
	if !ok {
		return 0, 0, 0, 0, false
	}
	completionRatio, completionOK := officialMapValue(defaultCompletionRatio, modelName)
	if !completionOK {
		completionRatio, _ = getHardcodedCompletionModelRatio(FormatMatchingModelName(modelName))
	}
	if math.IsNaN(completionRatio) || math.IsInf(completionRatio, 0) {
		return 0, 0, 0, 0, false
	}
	cacheRatio, _ = officialMapValue(defaultCacheRatio, modelName)
	createCacheRatio, _ = officialMapValue(defaultCreateCacheRatio, modelName)
	return modelRatio, completionRatio, cacheRatio, createCacheRatio, true
}

// USD per million tokens: input, output, cache read, cache write.
var officialComparisonPrices = map[string][4]float64{
	"gpt-6.2-astra":             {8, 40, .4, 10},
	"gpt-6.2-sol":               {2, 10, .1, 2.5},
	"gpt-5.6-luna":              {.2, 1.2, .02, .25},
	"gpt-6-astra":               {10, 50, 1, 12.5},
	"gpt-6-sol":                 {2, 10, .2, 2.5},
	"gpt-6.1-sol":               {2, 10, .1, 2.5},
	"gpt-6-luna":                {.1, .5, .01, .125},
	"gpt-5.6-sol":               {4, 20, .4, 5},
	"gpt-5.6-terra":             {2, 12, .2, 2.5},
	"claude-fable-5-1":          {10, 50, .25, 12.5},
	"claude-opus-5-5":           {4, 20, .2, 5},
	"claude-opus-5":             {5, 25, .5, 6.25},
	"claude-opus-4-8":           {5, 25, .5, 6.25},
	"claude-opus-4-7":           {5, 25, .5, 6.25},
	"claude-opus-4-6":           {5, 25, .5, 6.25},
	"claude-sonnet-5-5":         {2, 10, .1, 2.5},
	"claude-sonnet-5":           {2, 10, .2, 2.5},
	"claude-sonnet-4-6":         {3, 15, .3, 3.75},
	"claude-haiku-4-5":          {1, 5, .1, 1.25},
	"claude-haiku-4-5-20251001": {1, 5, .1, 1.25},
}

func OfficialLongContextMultipliers(modelName string) map[string]float64 {
	if _, ok := officialComparisonPrices[modelName]; ok && IsGPTModel(modelName) {
		return map[string]float64{"input": 2, "output": 1.5, "cache": 2, "create_cache": 2}
	}
	return nil
}

// OfficialModelPrice returns the built-in per-request provider baseline when
// one exists.  Token models should use OfficialTokenPricing instead.
func OfficialModelPrice(modelName string) (float64, bool) {
	return officialMapValue(defaultModelPrice, modelName)
}
