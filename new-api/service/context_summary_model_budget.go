package service

import (
	"context"
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/contextsummary"
)

// This is a memory/storage resource ceiling, not a model context window. The
// model budget below is measured independently in tokens for the actual route.
const ContextSummaryGenerationMaxBytes = 2 << 20

var ErrContextSummaryModelBudgetPolicy = errors.New("context_summary_model_budget_policy_invalid")
var ErrContextSummaryModelBudgetExceeded = errors.New("context_summary_model_budget_exceeded")

type ContextSummaryModelBudgetInput struct {
	Target       ContextSummaryTarget
	Purpose      string
	Instructions string
	Input        string
}

// This policy is resolved by trusted server configuration for each actual
// model/provider/purpose, independently for a primary and its fallback. It is
// not a client field, pricing-display hint, inferred model-name window, or a
// grant to dispatch. Its limits do not change publication/storage limits.
type ContextSummaryModelBudgetPolicy struct {
	Model               string
	Provider            string
	Purpose             string
	Revision            string
	MeasurementMethod   string
	ContextWindowTokens int64
	MaxInputTokens      int64
	// Output reserve must cover the output/reasoning allowance enforced by the
	// transport. Reserving it here alone does not set an upstream output limit.
	OutputReserveTokens int64
	SafetyTokens        int64
	// Additional protocol overhead absent from Measure. Already measured
	// wrappers must not be counted again. This consumes both the input cap and
	// the total window, alongside the complete measured request envelope.
	WrapperReserveTokens int64
	// Count one complete generation envelope with the target's tokenizer or a
	// labelled model-aware estimate. Do not sum independently tokenized pieces,
	// equate bytes with tokens, or omit instructions/actual request framing.
	Measure func(context.Context, ContextSummaryModelBudgetInput) (int64, error)
}

// Safe metadata only: no instructions, source text, credentials or model
// response bytes. Accepted in legacy mode means the legacy byte guard passed;
// it is deliberately not evidence of a measured model-window fit.
type ContextSummaryModelBudgetResult struct {
	Target               ContextSummaryTarget
	Purpose              string
	Mode                 string
	Reason               string
	PolicyRevision       string
	MeasurementMethod    string
	InstructionsBytes    int
	InputBytes           int
	ContextWindowTokens  int64
	MaxInputTokens       int64
	OutputReserveTokens  int64
	SafetyTokens         int64
	WrapperReserveTokens int64
	AvailableInputTokens int64
	MeasuredInputTokens  int64
	Measured             bool
	Accepted             bool
}

// CheckContextSummaryGenerationBudget must run before reserving or dispatching
// an invocation. A nil policy preserves the existing 64 KiB input guard and
// reports that absence explicitly. Invalid policy, measurement failure and
// cancellation never downgrade to legacy behavior. Callers must resolve and
// run this check again for a different actual fallback target.
func CheckContextSummaryGenerationBudget(ctx context.Context, target ContextSummaryTarget, purpose, instructions, input string, policy *ContextSummaryModelBudgetPolicy) (ContextSummaryModelBudgetResult, error) {
	result := ContextSummaryModelBudgetResult{Target: target, Purpose: purpose, InstructionsBytes: len(instructions), InputBytes: len(input)}
	if ctx == nil {
		result.Reason = "invalid_context"
		return result, model.ErrContextSummaryInvalid
	}
	if err := ctx.Err(); err != nil {
		result.Reason = "context_canceled"
		return result, err
	}
	if strings.TrimSpace(target.Model) == "" || strings.TrimSpace(target.Provider) == "" ||
		(purpose != model.ContextSummaryOrdinary && purpose != model.ContextSummaryAdvanced) || instructions == "" || input == "" {
		result.Reason = "invalid_generation_identity"
		return result, model.ErrContextSummaryInvalid
	}
	// Subtract only after validating the first operand; even length addition
	// cannot overflow and bypass the independent resource ceiling.
	if len(instructions) > ContextSummaryGenerationMaxBytes || len(input) > ContextSummaryGenerationMaxBytes-len(instructions) {
		result.Mode, result.Reason = "resource_cap", "generation_resource_byte_limit"
		return result, contextsummary.ErrSummaryTooLarge
	}
	if policy == nil {
		result.Mode, result.Reason = "legacy_byte_limit", "legacy_unconfigured_byte_limit"
		if len(input) > contextsummary.DefaultMaxBytes {
			return result, contextsummary.ErrSummaryTooLarge
		}
		result.Accepted = true
		return result, nil
	}
	result.Mode = "model_tokens"
	result.PolicyRevision, result.MeasurementMethod = policy.Revision, policy.MeasurementMethod
	result.ContextWindowTokens, result.MaxInputTokens = policy.ContextWindowTokens, policy.MaxInputTokens
	result.OutputReserveTokens, result.SafetyTokens, result.WrapperReserveTokens = policy.OutputReserveTokens, policy.SafetyTokens, policy.WrapperReserveTokens
	if policy.Model != target.Model || policy.Provider != target.Provider || policy.Purpose != purpose {
		result.Reason = "policy_target_mismatch"
		return result, ErrContextSummaryModelBudgetPolicy
	}
	if strings.TrimSpace(policy.Revision) == "" || strings.TrimSpace(policy.MeasurementMethod) == "" || policy.Measure == nil ||
		policy.ContextWindowTokens <= 0 || policy.MaxInputTokens <= 0 || policy.OutputReserveTokens <= 0 ||
		policy.SafetyTokens < 0 || policy.WrapperReserveTokens < 0 {
		result.Reason = "invalid_policy"
		return result, ErrContextSummaryModelBudgetPolicy
	}
	// Never add untrusted-sized int64 limits/reserves. Checked subtraction
	// handles MaxInt64 policy values without wrapping into a permissive budget.
	remaining := policy.ContextWindowTokens
	for _, reserve := range []int64{policy.OutputReserveTokens, policy.SafetyTokens} {
		if reserve >= remaining {
			result.Reason = "no_input_capacity"
			return result, ErrContextSummaryModelBudgetPolicy
		}
		remaining -= reserve
	}
	remaining = min(remaining, policy.MaxInputTokens)
	if policy.WrapperReserveTokens >= remaining {
		result.Reason = "no_input_capacity"
		return result, ErrContextSummaryModelBudgetPolicy
	}
	result.AvailableInputTokens = remaining - policy.WrapperReserveTokens
	count, err := policy.Measure(ctx, ContextSummaryModelBudgetInput{Target: target, Purpose: purpose, Instructions: instructions, Input: input})
	// A counter may finish after cancellation. Its count must not authorize a
	// request after the foreground context has expired or been canceled.
	if contextErr := ctx.Err(); contextErr != nil {
		result.Reason = "context_canceled"
		return result, contextErr
	}
	if err != nil {
		result.Reason = "measurement_failed"
		return result, err
	}
	if count <= 0 {
		result.Reason = "invalid_measurement"
		return result, ErrContextSummaryModelBudgetPolicy
	}
	result.Measured, result.MeasuredInputTokens = true, count
	if count > result.AvailableInputTokens {
		result.Reason = "model_input_budget_exceeded"
		return result, ErrContextSummaryModelBudgetExceeded
	}
	result.Accepted, result.Reason = true, "model_input_budget_fit"
	return result, nil
}
