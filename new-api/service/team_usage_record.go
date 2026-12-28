package service

import (
	"bytes"
	"encoding/json"
	"math"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
)

func teamUsageSnapshot(info *relaycommon.RelayInfo, role, name, purpose string) (*model.TeamDocument, error) {
	price, err := common.Marshal(info.PriceData)
	if err != nil {
		return nil, err
	}
	value := dto.TeamUsageSnapshot{Schema: "team-usage-price/v1", RoleKey: role, RoleName: name, Purpose: purpose, Model: info.OriginModelName, ReasoningEffort: info.ReasoningEffort, Price: price, PriceDigest: TeamBytesDigest(price), QuotaPerUnit: common.QuotaPerUnit, Group: info.UsingGroup, CapturedAt: time.Now().Unix()}
	body, err := common.Marshal(value)
	if err != nil {
		return nil, err
	}
	doc := model.TeamDocument(body)
	return &doc, nil
}

func teamUsageRoleName(run model.TeamRun, role string) string {
	var names map[string]string
	if common.Unmarshal([]byte(run.LabelsJSON), &names) == nil && names[role] != "" {
		return names[role]
	}
	return role
}

// Observe only the usage envelope, never a prompt, tool result or credential.
// Canonical terminal responses are explicitly labelled rather than advertised
// as an untouched supplier response. Unknown/absent details stay nil.
func (o *TeamPlannerRelay) observeTeamUsageEnvelope(response []byte, source string) {
	var envelope map[string]json.RawMessage
	if len(response) > dto.TeamContextByteBudget || common.Unmarshal(response, &envelope) != nil {
		return
	}
	raw := envelope["usage"]
	if len(raw) == 0 && envelope["response"] != nil {
		var response map[string]json.RawMessage
		if common.Unmarshal(envelope["response"], &response) == nil {
			raw = response["usage"]
		}
	}
	o.observeTeamUsageFields(raw, source)
}

// Image payloads can exceed the context limit. Their already decoded usage
// member has its own small budget and never includes image/prompt bytes.
func (o *TeamPlannerRelay) observeTeamUsageFields(raw []byte, source string) {
	var fields map[string]json.RawMessage
	if len(raw) == 0 || len(raw) > 64<<10 || common.ValidateJSONNoDuplicateObjectKeys(raw) != nil || common.Unmarshal(raw, &fields) != nil || fields == nil {
		return
	}
	read := func(parent map[string]json.RawMessage, key string) *int64 {
		v, ok := parent[key]
		v = bytes.TrimSpace(v)
		if !ok || len(v) == 0 || bytes.Equal(v, []byte("null")) {
			return nil
		}
		var n int64
		if common.Unmarshal(v, &n) != nil || n < 0 || n > 1<<52 {
			return nil
		}
		return &n
	}
	child := func(key string) map[string]json.RawMessage {
		var m map[string]json.RawMessage
		_ = common.Unmarshal(fields[key], &m)
		return m
	}
	input := read(fields, "input_tokens")
	if input == nil {
		input = read(fields, "prompt_tokens")
	}
	output := read(fields, "output_tokens")
	if output == nil {
		output = read(fields, "completion_tokens")
	}
	details := child("input_tokens_details")
	if details == nil {
		details = child("prompt_tokens_details")
	}
	readCache := read(details, "cached_tokens")
	if readCache == nil {
		readCache = read(fields, "prompt_cache_hit_tokens")
	}
	if readCache == nil {
		readCache = read(fields, "cache_read_input_tokens")
	}
	writeCache := read(details, "cached_creation_tokens")
	if writeCache == nil {
		writeCache = read(fields, "cache_creation_input_tokens")
	}
	outDetails := child("output_tokens_details")
	if outDetails == nil {
		outDetails = child("completion_tokens_details")
	}
	reasoning := read(outDetails, "reasoning_tokens")
	// Keep only known numeric fields and their exact numbers, not untrusted
	// arbitrary usage extensions; the full envelope is identified by SHA.
	safe := map[string]any{}
	for _, key := range []string{"input_tokens", "output_tokens", "prompt_tokens", "completion_tokens", "total_tokens", "prompt_cache_hit_tokens", "cache_read_input_tokens", "cache_creation_input_tokens"} {
		if n := read(fields, key); n != nil {
			safe[key] = *n
		}
	}
	for _, key := range []string{"input_tokens_details", "prompt_tokens_details", "output_tokens_details", "completion_tokens_details"} {
		m := map[string]int64{}
		p := child(key)
		for _, k := range []string{"cached_tokens", "cached_creation_tokens", "reasoning_tokens", "text_tokens", "audio_tokens", "image_tokens"} {
			if n := read(p, k); n != nil {
				m[k] = *n
			}
		}
		if len(m) > 0 {
			safe[key] = m
		}
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.usage == nil {
		o.usage = &dto.TeamUsageMeasurement{Schema: "team-usage/v1", Semantic: "openai", InputIncludesCache: true, ReasoningIncludedInOutput: true}
	}
	o.usage.Source = source
	safeRaw := mergeTeamUsageFields(o.usage.RawUsage, safe)
	o.usage.RawUsage = safeRaw
	o.usage.RawUsageSHA256 = TeamBytesDigest(safeRaw)
	// This SHA identifies the latest raw provider segment. RawUsageSHA256
	// identifies the merged allowlisted evidence, not an invented final frame.
	o.usage.ProviderUsageSHA256 = TeamBytesDigest(raw)
	for _, pair := range []struct {
		target   **int64
		observed *int64
	}{
		{&o.usage.Tokens.Input, input}, {&o.usage.Tokens.Output, output}, {&o.usage.Tokens.CacheRead, readCache},
		{&o.usage.Tokens.CacheWrite, writeCache}, {&o.usage.Tokens.Reasoning, reasoning},
	} {
		if pair.observed != nil {
			*pair.target = pair.observed
		}
	}
	o.usage.Actual = true
}

// Provider stream counters are cumulative snapshots, not deltas. Merge only
// already validated numeric leaves; an absent/null/empty later frame cannot
// erase earlier cache or modality evidence. Callers supply a bounded allowlist.
func mergeTeamUsageFields(previous json.RawMessage, observed map[string]any) json.RawMessage {
	merged := map[string]json.RawMessage{}
	_ = common.Unmarshal(previous, &merged)
	if merged == nil {
		merged = map[string]json.RawMessage{}
	}
	for key, value := range observed {
		raw, err := common.Marshal(value)
		if err != nil {
			continue
		}
		if len(raw) > 0 && raw[0] == '{' {
			var current, next map[string]json.RawMessage
			_ = common.Unmarshal(merged[key], &current)
			if common.Unmarshal(raw, &next) == nil {
				if current == nil {
					current = map[string]json.RawMessage{}
				}
				for field, v := range next {
					current[field] = v
				}
				raw, _ = common.Marshal(current)
			}
		}
		merged[key] = raw
	}
	raw, _ := common.Marshal(merged)
	return raw
}

func ObserveTeamProviderUsage(ctx *gin.Context, raw []byte) {
	if ctx == nil || ctx.Request == nil {
		return
	}
	o := TeamPlannerRelayFromContext(ctx.Request.Context())
	if role := TeamRoleRelayFromContext(ctx.Request.Context()); role != nil {
		o = &role.Billing
	}
	if o == nil {
		return
	}
	o.observeTeamUsageEnvelope(raw, "provider_usage_envelope")
}

// Called only at the existing ordinary billing boundary. No team context =>
// no allocations or storage, and ordinary/direct billing is untouched.
func observeTeamBillingUsage(ctx *gin.Context, info *relaycommon.RelayInfo, usage *dto.Usage) {
	if ctx == nil || ctx.Request == nil || usage == nil {
		return
	}
	o := TeamPlannerRelayFromContext(ctx.Request.Context())
	if role := TeamRoleRelayFromContext(ctx.Request.Context()); role != nil {
		o = &role.Billing
	}
	if o == nil {
		return
	}
	copyUsage := *usage
	copyUsage.Cost = 0 // arbitrary provider extension is not a usage counter
	switch cost := usage.Cost.(type) {
	case float64:
		if !math.IsNaN(cost) && !math.IsInf(cost, 0) && cost >= 0 {
			copyUsage.Cost = cost
		}
	case int:
		if cost >= 0 {
			copyUsage.Cost = cost
		}
	}
	raw, err := common.Marshal(copyUsage)
	if err != nil {
		return
	}
	price, err := common.Marshal(info.PriceData)
	if err != nil {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.usage == nil {
		o.usage = &dto.TeamUsageMeasurement{Schema: "team-usage/v1", Source: "billing_dto_without_field_presence", ReasoningIncludedInOutput: true}
	}
	o.usage.BillingUsage = raw
	o.usage.Semantic = usageSemanticFromUsage(info, usage)
	o.usage.BillingPrice = price
	o.usage.BillingPriceDigest = TeamBytesDigest(price)
	o.usage.InputIncludesCache = o.usage.Semantic != "anthropic"
	// Adaptors may estimate positive counters without a UsageSource marker.
	// The billing DTO proves charge inputs, never supplier field presence.
	// Keep raw measured fields (including zero) and leave missing fields nil.
}

func (o *TeamPlannerRelay) UsageDocument() *model.TeamDocument {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.usage == nil {
		return nil
	}
	raw, err := common.Marshal(o.usage)
	if err != nil {
		return nil
	}
	doc := model.TeamDocument(raw)
	return &doc
}

func validateTeamUsageMeasurement(u dto.TeamUsageMeasurement) error {
	if u.Schema != "team-usage/v1" || len(u.RawUsage) > 64<<10 || len(u.BillingUsage) > 64<<10 || (len(u.RawUsage) > 0 && TeamBytesDigest(u.RawUsage) != u.RawUsageSHA256) || (len(u.BillingPrice) > 0 && TeamBytesDigest(u.BillingPrice) != u.BillingPriceDigest) {
		return teamProtocolError("team_usage_measurement_invalid", 409, "recorded usage measurement is invalid")
	}
	for _, n := range []*int64{u.Tokens.Input, u.Tokens.Output, u.Tokens.CacheRead, u.Tokens.CacheWrite, u.Tokens.Reasoning} {
		if n != nil && (*n < 0 || *n > teamUsageMaxInteger) {
			return teamProtocolError("team_usage_measurement_invalid", 409, "recorded usage counter is invalid")
		}
	}
	if u.InputIncludesCache && u.Tokens.Input != nil {
		for _, cache := range []*int64{u.Tokens.CacheRead, u.Tokens.CacheWrite} {
			if cache != nil && *cache > *u.Tokens.Input {
				return teamProtocolError("team_usage_measurement_invalid", 409, "cache counter exceeds reported input")
			}
		}
		if u.Tokens.CacheRead != nil && u.Tokens.CacheWrite != nil && *u.Tokens.CacheRead > *u.Tokens.Input-*u.Tokens.CacheWrite {
			return teamProtocolError("team_usage_measurement_invalid", 409, "combined cache counters exceed reported input")
		}
	}
	if u.ReasoningIncludedInOutput && u.Tokens.Reasoning != nil && u.Tokens.Output != nil && *u.Tokens.Reasoning > *u.Tokens.Output {
		return teamProtocolError("team_usage_measurement_invalid", 409, "reasoning counter exceeds reported output")
	}
	return nil
}
