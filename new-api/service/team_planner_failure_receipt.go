package service

import (
	"context"
	"encoding/json"
	"math"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/glmbridge"
)

// This receipt is private to the server observer. A boolean passed to Finish,
// HTTP 200, a refund, or a usage observation cannot manufacture this authority.
type teamPlannerFailureReceipt struct {
	attemptID, runID, ownerKey, claimID, requestDigest string
	wireProtocol, wireDigest                           string
	status, reason, responseID                         string
	raw                                                []byte
	settled                                            bool
}

// ObserveProviderFailure is called only after the original Relay has read the
// entire bounded, non-streaming upstream body successfully. It never authorizes
// output, commits history, changes pricing, or interprets a partial read.
func (o *TeamPlannerRelay) ObserveProviderFailure(raw []byte, chat bool) *dto.Usage {
	if len(raw) > dto.TeamContextByteBudget || common.ValidateJSONNoDuplicateObjectKeys(raw) != nil {
		return nil
	}
	canonical := raw
	var original struct {
		ID string `json:"id"`
	}
	if common.Unmarshal(raw, &original) != nil || original.ID == "" || len(original.ID) > 256 {
		return nil
	}
	if chat {
		// The compatibility codec may repair malformed optional detail objects
		// while applying a cache alias. Billing authority must validate the
		// provider's original counters before that conversion.
		var source struct {
			Usage map[string]json.RawMessage `json:"usage"`
		}
		if common.Unmarshal(raw, &source) != nil || source.Usage == nil {
			return nil
		}
		for _, name := range []string{"prompt_tokens_details", "completion_tokens_details"} {
			part, present := source.Usage[name]
			if present && string(part) != "null" && common.GetJsonType(part) != "object" {
				return nil
			}
		}
		if part, present := source.Usage["prompt_cache_hit_tokens"]; present {
			var value, input *int
			if common.Unmarshal(part, &value) != nil || common.Unmarshal(source.Usage["prompt_tokens"], &input) != nil || value == nil || input == nil || *value < 0 || *value > *input {
				return nil
			}
		}
		// Reuse the production GLM conversion, including cache-hit aliases and
		// reasoning details. Never turn a length/content-filter finish into stop.
		var err error
		canonical, err = glmbridge.ChatResponse(raw, original.ID, o.Attempt.Model)
		if err != nil {
			return nil
		}
	}
	var response struct {
		Status            string          `json:"status"`
		Output            json.RawMessage `json:"output"`
		Error             json.RawMessage `json:"error"`
		IncompleteDetails *struct {
			Reason string `json:"reason"`
		} `json:"incomplete_details"`
		Usage json.RawMessage `json:"usage"`
	}
	if common.Unmarshal(canonical, &response) != nil || response.Status != "incomplete" && response.Status != "failed" || common.GetJsonType(response.Output) != "array" {
		return nil
	}
	reason := "provider_failed"
	if response.Status == "incomplete" {
		if response.IncompleteDetails == nil || response.IncompleteDetails.Reason == "" || string(response.Error) != "" && string(response.Error) != "null" {
			return nil
		}
		reason = "provider_incomplete"
		switch response.IncompleteDetails.Reason {
		case "max_output_tokens", "content_filter":
			reason = response.IncompleteDetails.Reason
		}
	} else if common.GetJsonType(response.Error) != "object" {
		return nil
	}
	var fields map[string]json.RawMessage
	if common.Unmarshal(response.Usage, &fields) != nil || fields == nil {
		return nil
	}
	counts := [3]int{}
	for i, key := range []string{"input_tokens", "output_tokens", "total_tokens"} {
		var count *int
		if common.Unmarshal(fields[key], &count) != nil || count == nil || *count < 0 || *count > math.MaxInt32 {
			return nil
		}
		counts[i] = *count
	}
	if counts[0] == 0 || counts[2] == 0 || int64(counts[0])+int64(counts[1]) != int64(counts[2]) {
		return nil
	}
	// Unknown optional detail fields stay in the source receipt. Known fields
	// may be absent, but malformed/negative counters must not become zero.
	for key, limit := range map[string]int{"input_tokens_details": counts[0], "output_tokens_details": counts[1]} {
		part, present := fields[key]
		if !present || string(part) == "null" {
			continue
		}
		var details map[string]json.RawMessage
		if common.Unmarshal(part, &details) != nil || details == nil {
			return nil
		}
		for _, name := range []string{"cached_tokens", "cached_creation_tokens", "reasoning_tokens", "text_tokens", "audio_tokens", "image_tokens"} {
			if value, present := details[name]; present {
				var count *int
				if common.Unmarshal(value, &count) != nil || count == nil || *count < 0 || *count > limit {
					return nil
				}
			}
		}
	}
	var parsed dto.Usage
	if common.Unmarshal(response.Usage, &parsed) != nil {
		return nil
	}
	usage := &dto.Usage{PromptTokens: counts[0], CompletionTokens: counts[1], TotalTokens: counts[2], CompletionTokenDetails: parsed.CompletionTokenDetails}
	if parsed.InputTokensDetails != nil {
		usage.PromptTokensDetails = *parsed.InputTokensDetails
	}
	// The original OpenAI-compatible billing path subtracts both cache-read
	// and cache-write tokens from total input before pricing each category.
	// They cannot jointly exceed that total (text_quota.go baseTokens).
	if int64(usage.PromptTokensDetails.CachedTokens)+int64(usage.PromptTokensDetails.CachedCreationTokens) > int64(counts[0]) {
		return nil
	}
	// Responses output details use a different JSON name from the Chat DTO.
	if part := fields["output_tokens_details"]; len(part) > 0 && string(part) != "null" {
		if common.Unmarshal(part, &usage.CompletionTokenDetails) != nil {
			return nil
		}
	}
	o.mu.Lock()
	if o.Attempt.ID == "" || o.wireDigest == "" || chat && o.wireProtocol != "glm_chat" || !chat && o.wireProtocol != "responses" || o.providerFailure != nil || o.providerTerminal {
		o.mu.Unlock()
		return nil
	}
	o.providerFailure = &teamPlannerFailureReceipt{attemptID: o.Attempt.ID, runID: o.Attempt.RunID, ownerKey: o.Attempt.OwnerKey, claimID: o.Attempt.ClaimID, requestDigest: o.Attempt.RequestDigest, wireProtocol: o.wireProtocol, wireDigest: o.wireDigest, status: response.Status, reason: reason, responseID: original.ID, raw: append([]byte(nil), raw...)}
	o.mu.Unlock()
	o.observeTeamUsageEnvelope(raw, "provider_terminal_failure")
	return usage
}

// FinishObserved uses the original BillingSession result, not a successful
// refund. The legacy Finish API deliberately cannot mark a sent failure known.
func (o *TeamPlannerRelay) FinishObserved(ctx context.Context, response []byte, complete, panicked bool) error {
	complete = complete && o.ProviderCompleted()
	known, quota := o.BillingOutcome()
	o.mu.Lock()
	var receipt *teamPlannerFailureReceipt
	if o.providerFailure != nil {
		copy := *o.providerFailure
		copy.raw = append([]byte(nil), copy.raw...)
		copy.settled = o.billingSettled && o.billingError == nil && !panicked
		receipt = &copy
		response, complete, known = copy.raw, false, copy.settled
	}
	o.mu.Unlock()
	if panicked {
		known = false
	}
	return o.Service.finish(ctx, o.Attempt, response, complete, known, quota, receipt, o.finishRelayObservation(time.Now()), o.UsageDocument())
}

func (r *teamPlannerFailureReceipt) matches(attempt model.TeamPlannerAttempt) bool {
	return r.attemptID == attempt.ID && r.runID == attempt.RunID && r.ownerKey == attempt.OwnerKey && r.claimID == attempt.ClaimID && r.requestDigest == attempt.RequestDigest && r.wireProtocol == attempt.WireProtocol && r.wireDigest == attempt.WireDigest
}
