package service

import (
	"bytes"
	"encoding/json"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/gin-gonic/gin"
)

// ObserveTeamGeminiProviderUsage records only reported usageMetadata fields.
// It does not change Gemini's ordinary DTO conversion, estimation or billing.
func ObserveTeamGeminiProviderUsage(c *gin.Context, raw []byte) {
	if c == nil || c.Request == nil {
		return
	}
	o := TeamPlannerRelayFromContext(c.Request.Context())
	if role := TeamRoleRelayFromContext(c.Request.Context()); role != nil {
		o = &role.Billing
	}
	if o == nil {
		return
	}
	var envelope map[string]json.RawMessage
	if len(raw) > dto.TeamContextByteBudget || common.Unmarshal(raw, &envelope) != nil {
		return
	}
	metadata := envelope["usageMetadata"]
	var fields map[string]json.RawMessage
	if len(metadata) == 0 || len(metadata) > 64<<10 || common.ValidateJSONNoDuplicateObjectKeys(metadata) != nil || common.Unmarshal(metadata, &fields) != nil || fields == nil {
		return
	}
	safe := map[string]any{}
	for _, key := range []string{"promptTokenCount", "toolUsePromptTokenCount", "candidatesTokenCount", "thoughtsTokenCount", "totalTokenCount", "cachedContentTokenCount"} {
		if n := teamUsageGeminiCounter(fields[key]); n != nil {
			safe[key] = *n
		}
	}
	for _, key := range []string{"promptTokensDetails", "toolUsePromptTokensDetails", "candidatesTokensDetails", "cacheTokensDetails"} {
		var details []map[string]json.RawMessage
		if common.Unmarshal(fields[key], &details) != nil {
			continue
		}
		counts := map[string]int64{}
		for _, detail := range details {
			n := teamUsageGeminiCounter(detail["tokenCount"])
			if n == nil {
				continue
			}
			var modality string
			_ = common.Unmarshal(detail["modality"], &modality)
			switch modality {
			case "TEXT", "IMAGE", "AUDIO", "VIDEO":
				// Repeated detail entries must not let a later zero hide a
				// positive modality. These counts are evidence, not billing.
				if prior, ok := counts[modality]; !ok || *n > prior {
					counts[modality] = *n
				}
			default:
				if *n > 0 {
					counts["unknown_nontext"] = 1
				}
			}
		}
		if len(counts) != 0 {
			safe[key] = counts
		}
	}
	if len(safe) == 0 {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.usage == nil {
		o.usage = &dto.TeamUsageMeasurement{Schema: "team-usage/v1", Semantic: "openai", InputIncludesCache: true, ReasoningIncludedInOutput: true}
	}
	merged := mergeTeamUsageFields(o.usage.RawUsage, safe)
	var mergedFields map[string]json.RawMessage
	_ = common.Unmarshal(merged, &mergedFields)
	// Gemini prompt includes cache; tool-use prompt and thinking are separate
	// components. Omission cannot be interpreted as a reported zero, and total
	// is never used to invent a missing input/output component.
	sum := func(first, second string) *int64 {
		a, b := teamUsageGeminiCounter(mergedFields[first]), teamUsageGeminiCounter(mergedFields[second])
		if a == nil || b == nil || *a > teamUsageMaxInteger-*b {
			return nil
		}
		n := *a + *b
		return &n
	}
	o.usage.Tokens = dto.TeamUsageTokens{
		Input:     sum("promptTokenCount", "toolUsePromptTokenCount"),
		Output:    sum("candidatesTokenCount", "thoughtsTokenCount"),
		CacheRead: teamUsageGeminiCounter(mergedFields["cachedContentTokenCount"]),
		Reasoning: teamUsageGeminiCounter(mergedFields["thoughtsTokenCount"]),
	}
	o.usage.Source = "provider_gemini_usage_metadata"
	// RawUsage is merged, allowlisted evidence (including modality maps), not
	// an untouched provider packet. The provider SHA names the latest segment.
	o.usage.RawUsage = merged
	o.usage.RawUsageSHA256 = TeamBytesDigest(merged)
	o.usage.ProviderUsageSHA256 = TeamBytesDigest(metadata)
	o.usage.Actual = true
}

func teamUsageGeminiCounter(raw json.RawMessage) *int64 {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return nil
	}
	var n int64
	if common.Unmarshal(raw, &n) != nil || n < 0 || n > 1<<52 {
		return nil
	}
	return &n
}

// Only the sanitized fixed-key modality maps are read here. Unknown positive
// provider modalities were retained as unknown_nontext, never silently erased.
func teamUsageGeminiHasNonText(raw json.RawMessage) bool {
	var fields map[string]json.RawMessage
	if common.Unmarshal(raw, &fields) != nil {
		return false
	}
	for _, key := range []string{"promptTokensDetails", "toolUsePromptTokensDetails", "candidatesTokensDetails", "cacheTokensDetails"} {
		var counts map[string]json.RawMessage
		if common.Unmarshal(fields[key], &counts) != nil {
			continue
		}
		for modality, rawCount := range counts {
			if n := teamUsageGeminiCounter(rawCount); modality != "TEXT" && n != nil && *n > 0 {
				return true
			}
		}
	}
	return false
}
