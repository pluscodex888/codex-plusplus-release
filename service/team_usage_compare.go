package service

import (
	"context"
	"encoding/json"
	"math"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

type TeamUsagePriceResolver func(model, group, effort string) (types.PriceData, string, error)

// This is a read-only counterfactual, never a BillingSession or quota mutation.
// Unsupported rows remain visible in the coverage denominator.
func (s TeamUsageService) Compare(ctx context.Context, userID int, teamID int64, f TeamUsageFilter, models []string, resolve TeamUsagePriceResolver) (*dto.TeamUsageCompareResult, error) {
	if len(models) < 1 || len(models) > 5 {
		return nil, teamProtocolError("team_usage_models_invalid", 400, "select between one and five comparison models")
	}
	seen := map[string]bool{}
	for _, name := range models {
		// Model catalog names are not team identifiers: provider/model is legal.
		if name == "" || strings.TrimSpace(name) != name || !utf8.ValidString(name) || len(name) > 128 || strings.ContainsFunc(name, func(r rune) bool { return r < 32 || r == 127 }) || seen[name] {
			return nil, teamProtocolError("team_usage_models_invalid", 400, "invalid or duplicate comparison model")
		}
		seen[name] = true
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	rows, err := s.rows(ctx, userID, teamID, f)
	if err != nil {
		return nil, err
	}
	return compareTeamUsageRows(teamID, f, models, rows, resolve)
}

func compareTeamUsageRows(teamID int64, f TeamUsageFilter, models []string, rows []dto.TeamUsageStep, resolve TeamUsagePriceResolver) (*dto.TeamUsageCompareResult, error) {
	var err error
	result := &dto.TeamUsageCompareResult{TeamID: teamID, Start: f.Start, End: f.End, AsOf: time.Now().Unix(), TotalSteps: len(rows), EstimateOnly: true, Assumption: "same reported token quantities and reasoning effort; current target price and unambiguous enabled target billing group; excludes unverified inputs, extra tools and modalities; no promise of equal tokenizer, output quality, cache hits or token-specific permissions", Comparisons: []dto.TeamUsageComparison{}}
	for _, name := range models {
		c := dto.TeamUsageComparison{Model: name, Exclusions: map[string]int{}, Prices: []dto.TeamUsageSnapshot{}, Components: map[string]int64{}}
		prices := map[string]types.PriceData{}
		targetGroups := map[string]string{}
		failed := map[string]bool{}
		digests := map[string]bool{}
		var estimated, source int64
		for _, row := range rows {
			reason, usage := teamUsageComparable(row)
			if reason != "" {
				c.Exclusions[reason]++
				c.ExcludedSteps++
				continue
			}
			key := row.Snapshot.Group + "\n" + row.ReasoningEffort
			price, ok := prices[key]
			if !ok && !failed[key] {
				var targetGroup string
				price, targetGroup, err = resolve(name, row.Snapshot.Group, row.ReasoningEffort)
				if err != nil {
					failed[key] = true
				} else {
					prices[key] = price
					targetGroups[key] = targetGroup
				}
			}
			if failed[key] {
				c.Exclusions["target_price_unavailable_or_unsupported"]++
				c.ExcludedSteps++
				continue
			}
			if strings.Contains(name, "search-preview") || !validTeamUsagePrice(price) {
				c.Exclusions["unsupported_target_price"]++
				c.ExcludedSteps++
				continue
			}
			if !price.UsePrice && (row.Usage.Tokens.CacheRead == nil && price.CacheRatio != 1 || row.Usage.Tokens.CacheWrite == nil && price.CacheCreationRatio != 1) {
				c.Exclusions["cache_measurement_missing"]++
				c.ExcludedSteps++
				continue
			}
			info := &relaycommon.RelayInfo{OriginModelName: name, PriceData: price, ReasoningEffort: row.ReasoningEffort, StartTime: time.Now()}
			value := int64(calculateTextQuotaSummary(&gin.Context{}, info, &usage).Quota)
			if value < 0 || value >= math.MaxInt32 || estimated > teamUsageMaxInteger-value || source > teamUsageMaxInteger-row.RecordedQuota {
				return nil, teamProtocolError("team_usage_estimate_too_large", 422, "comparison exceeds supported exact quota bounds")
			}
			estimated += value
			source += row.RecordedQuota
			c.MatchedSteps++
			if price.UsePrice {
				c.Components["per_call_quota"] += value
			} else {
				c.Components["token_quota"] += value
			}
			raw, e := common.Marshal(price)
			if e != nil {
				return nil, e
			}
			digest := TeamBytesDigest(raw)
			if !digests[key+digest] {
				digests[key+digest] = true
				c.Prices = append(c.Prices, dto.TeamUsageSnapshot{Schema: "team-usage-price/v1", Model: name, ReasoningEffort: row.ReasoningEffort, Group: targetGroups[key], Price: raw, PriceDigest: digest, QuotaPerUnit: common.QuotaPerUnit, CapturedAt: result.AsOf})
			}
		}
		if c.MatchedSteps > 0 {
			delta := estimated - source
			c.EstimatedQuota = &estimated
			c.SourceQuota = &source
			c.DifferenceQuota = &delta
		}
		result.Comparisons = append(result.Comparisons, c)
	}
	return result, nil
}
func validTeamUsagePrice(p types.PriceData) bool {
	// Normal token pricing uses -1 for the inactive per-request price.
	// It is not a negative active charge and must survive snapshot validation.
	if math.IsNaN(p.ModelPrice) || math.IsInf(p.ModelPrice, 0) || (p.ModelPrice < 0 && (p.UsePrice || p.ModelPrice != -1)) {
		return false
	}
	for _, n := range []float64{p.ModelRatio, p.CompletionRatio, p.CacheRatio, p.CacheCreationRatio, p.CacheCreation5mRatio, p.CacheCreation1hRatio, p.GroupRatioInfo.GroupRatio} {
		if n < 0 || math.IsNaN(n) || math.IsInf(n, 0) {
			return false
		}
	}
	for _, n := range p.OtherRatios {
		if n <= 0 || math.IsNaN(n) || math.IsInf(n, 0) {
			return false
		}
	}
	return true
}
func teamUsageComparable(d dto.TeamUsageStep) (string, dto.Usage) {
	var usage dto.Usage
	if d.ModelAttempt == nil || !*d.ModelAttempt {
		return "not_a_verified_model_attempt", usage
	}
	if d.Settlement != "settled" || d.Snapshot == nil {
		return "settlement_or_snapshot_unknown", usage
	}
	if d.Usage == nil || !d.Usage.Actual || d.Usage.Tokens.Input == nil || d.Usage.Tokens.Output == nil || len(d.Usage.BillingUsage) == 0 {
		return "actual_usage_missing", usage
	}
	if common.Unmarshal(d.Usage.BillingUsage, &usage) != nil {
		return "billing_usage_invalid", usage
	}
	if d.RoleKey == "art" || teamUsageRawHasNonText(d.Usage.RawUsage) || usage.PromptTokensDetails.ImageTokens > 0 || usage.PromptTokensDetails.AudioTokens > 0 || usage.CompletionTokenDetails.AudioTokens > 0 || usage.CompletionTokenDetails.ImageTokens > 0 {
		return "modality_not_comparable", usage
	}
	if !d.Usage.InputIncludesCache && (d.Usage.Tokens.CacheRead == nil || d.Usage.Tokens.CacheWrite == nil) {
		return "cache_measurement_missing", usage
	}
	// Canonical split values can be adaptor inference. Until the original TTL
	// is retained with field-presence proof, do not invent a cross-provider TTL.
	if usage.ClaudeCacheCreation5mTokens > 0 || usage.ClaudeCacheCreation1hTokens > 0 || (!d.Usage.InputIncludesCache && d.Usage.Tokens.CacheWrite != nil && *d.Usage.Tokens.CacheWrite > 0) {
		return "cache_ttl_not_verified", usage
	}
	if d.Snapshot.QuotaPerUnit != common.QuotaPerUnit {
		return "quota_unit_changed", usage
	}
	if *d.Usage.Tokens.Input > math.MaxInt32 || *d.Usage.Tokens.Output > math.MaxInt32 {
		return "token_count_too_large", usage
	}
	// Reconstruct only from observed counters. Reasoning is already a subset
	// of output and must never be added a second time.
	usage.PromptTokens = int(*d.Usage.Tokens.Input)
	usage.CompletionTokens = int(*d.Usage.Tokens.Output)
	usage.TotalTokens = usage.PromptTokens + usage.CompletionTokens
	usage.UsageSemantic = d.Usage.Semantic
	if d.Usage.Tokens.CacheRead != nil {
		usage.PromptTokensDetails.CachedTokens = int(*d.Usage.Tokens.CacheRead)
	}
	if d.Usage.Tokens.CacheWrite != nil {
		usage.PromptTokensDetails.CachedCreationTokens = int(*d.Usage.Tokens.CacheWrite)
	}
	var price types.PriceData
	raw := d.Usage.BillingPrice
	if len(raw) == 0 {
		return "actual_billing_price_missing", usage
	}
	if common.Unmarshal(raw, &price) != nil || !validTeamUsagePrice(price) {
		return "actual_billing_price_invalid", usage
	}
	if !price.UsePrice && (d.Usage.Tokens.CacheRead == nil && price.CacheRatio != 1 || d.Usage.Tokens.CacheWrite == nil && price.CacheCreationRatio != 1) {
		return "cache_measurement_missing", usage
	}
	info := &relaycommon.RelayInfo{OriginModelName: d.Model, PriceData: price, StartTime: time.Now()}
	// A mismatch means missing charge inputs (tools, audio, policy fees, legacy
	// cache derivation, etc.). Do not claim a full-cost comparison for that row.
	if int64(calculateTextQuotaSummary(&gin.Context{}, info, &usage).Quota) != d.RecordedQuota {
		return "unreconciled_extra_charge_inputs", usage
	}
	return "", usage
}

// Responses adaptors may omit modality details from their canonical billing
// DTO. Raw allowlisted provider evidence must still exclude non-text repricing.
func teamUsageRawHasNonText(raw json.RawMessage) bool {
	if teamUsageGeminiHasNonText(raw) {
		return true
	}
	var fields map[string]json.RawMessage
	if common.Unmarshal(raw, &fields) != nil {
		return false
	}
	for _, key := range []string{"input_tokens_details", "prompt_tokens_details", "output_tokens_details", "completion_tokens_details"} {
		var detail struct {
			Image int64 `json:"image_tokens"`
			Audio int64 `json:"audio_tokens"`
		}
		if common.Unmarshal(fields[key], &detail) == nil && (detail.Image > 0 || detail.Audio > 0) {
			return true
		}
	}
	return false
}
