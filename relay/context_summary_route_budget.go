package relay

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/contextcompact"
	"github.com/QuantumNous/new-api/pkg/poolwire"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

type contextSummaryBudgetResolver func(context.Context, service.ContextSummaryTarget, string) (*service.ContextSummaryModelBudgetPolicy, error)

// The optional signed registry projection is a configured capacity observation,
// not permission to dispatch. Unknown/expired/incomplete routes keep the legacy
// input guard. The envelope estimate is deliberately not a client continuation
// proof: it measures the summary generation, not the whole business request.
func contextSummaryOrdinaryRouteBudgetResolver(c *gin.Context, info *relaycommon.RelayInfo, request *dto.OpenAIResponsesRequest, prepared func() *contextSummaryTextBudget) contextSummaryBudgetResolver {
	return func(ctx context.Context, target service.ContextSummaryTarget, purpose string) (*service.ContextSummaryModelBudgetPolicy, error) {
		if ctx == nil {
			return nil, model.ErrContextSummaryInvalid
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if c == nil || info == nil || request == nil || purpose != model.ContextSummaryOrdinary || info.ChannelMeta == nil || info.ChannelType != constant.ChannelTypeOpenAI ||
			strconv.Itoa(info.ChannelId) != target.Provider || info.UpstreamModelName != target.Model {
			return nil, nil
		}
		mapped, err := contextcompact.ResolveModel(request.Model, common.GetContextKeyString(c, constant.ContextKeyChannelModelMapping))
		if err != nil || mapped != target.Model {
			return nil, nil
		}
		key, ok := service.PoolRequestModelCapacityKey(info)
		if !ok || key.ChannelID != info.ChannelId || key.Model != target.Model {
			return nil, nil
		}
		now := time.Now()
		observations, ok := service.LookupPoolPlanModelCapacities(key, now)
		if !ok {
			return nil, nil
		}
		policy := contextSummaryCapacityBudgetPolicy(target, purpose, observations, now)
		if policy == nil {
			return nil, nil
		}
		policy.Measure = func(measureCtx context.Context, input service.ContextSummaryModelBudgetInput) (int64, error) {
			child := c.Copy()
			if prepared != nil {
				if budget := prepared(); budget != nil {
					child.Set(contextSummaryV2TextBudgetKey, *budget)
				}
			}
			return measureOrdinaryContextSummaryPayload(measureCtx, child, request, input, contextSummaryRouteCounter(observations))
		}
		return policy, nil
	}
}

func contextSummaryAdvancedRouteBudgetResolver(c *gin.Context, run service.ContextSummaryRunRequest) contextSummaryBudgetResolver {
	return func(ctx context.Context, target service.ContextSummaryTarget, purpose string) (*service.ContextSummaryModelBudgetPolicy, error) {
		if ctx == nil {
			return nil, model.ErrContextSummaryInvalid
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if c == nil || purpose != model.ContextSummaryAdvanced || run.Purpose != purpose {
			return nil, nil
		}
		channelID, err := strconv.Atoi(target.Provider)
		if err != nil || channelID <= 0 || strconv.Itoa(channelID) != target.Provider {
			return nil, nil
		}
		fallback := target != (service.ContextSummaryTarget{Model: model.ContextSummaryAstraModel, Provider: run.AstraProvider, Effort: "high"})
		if fallback && target != run.Original {
			return nil, model.ErrContextSummaryInvalid
		}
		plan, ok := contextSummaryCPAConfiguredPlan(c, channelID, target.Model, target.Effort, run.Original.Model, run.Original.Provider, fallback)
		if !ok {
			return nil, nil
		}
		now := time.Now()
		observation, ok := service.LookupPoolExactModelCapacity(channelID, poolwire.Pool(plan.route.Pool), plan.route.ProviderID, target.Model, now)
		if !ok {
			return nil, nil
		}
		observations := []service.PoolModelCapacityObservation{observation}
		policy := contextSummaryCapacityBudgetPolicy(target, purpose, observations, now)
		if policy != nil {
			policy.Measure = func(measureCtx context.Context, input service.ContextSummaryModelBudgetInput) (int64, error) {
				return measureAdvancedContextSummaryPayload(measureCtx, input, contextSummaryTextInput, contextSummaryRouteCounter(observations))
			}
		}
		return policy, nil
	}
}

// Combine the entire reachable chain, never its known subset: smallest input
// capacity, largest complete output allowance, and largest envelope estimate.
// Reserving the configured output maximum remains necessary for Codex, whose
// translator removes max_output_tokens. A 4K visible instruction is not a cap.
func contextSummaryCapacityBudgetPolicy(target service.ContextSummaryTarget, purpose string, observations []service.PoolModelCapacityObservation, now time.Time) *service.ContextSummaryModelBudgetPolicy {
	if target.Model == "" || target.Provider == "" || len(observations) == 0 || now.IsZero() {
		return nil
	}
	policy := &service.ContextSummaryModelBudgetPolicy{Model: target.Model, Provider: target.Provider, Purpose: purpose,
		MeasurementMethod: "route_model_estimate_full_summary_envelope_v1", WrapperReserveTokens: 2048}
	var runtimeRevision, capacityRevision string
	for _, observed := range observations {
		entry := observed.Entry
		if observed.AggregationVersion != poolwire.ModelCapacityAggregationVersion || observed.RuntimeRevision == "" || observed.CapacityRevision == "" || !observed.ExpiresAt.After(now) || entry.CandidateCount < 1 || entry.RegistryModel == "" || entry.UpstreamModel == "" || entry.Provider == "" || entry.Model == "" {
			return nil
		}
		if runtimeRevision != "" && (runtimeRevision != observed.RuntimeRevision || capacityRevision != observed.CapacityRevision) {
			return nil
		}
		runtimeRevision, capacityRevision = observed.RuntimeRevision, observed.CapacityRevision
		window, input, output, ok := contextSummaryCapacityLimits(entry)
		if !ok {
			return nil
		}
		if policy.ContextWindowTokens == 0 || window < policy.ContextWindowTokens {
			policy.ContextWindowTokens = window
		}
		if policy.MaxInputTokens == 0 || input < policy.MaxInputTokens {
			policy.MaxInputTokens = input
		}
		policy.OutputReserveTokens = max(policy.OutputReserveTokens, output)
	}
	// Ten percent plus a separate fixed protocol reserve acknowledges tokenizer
	// fallback and conversion framing. This is a conservative configured estimate,
	// not a measurement of the provider's hidden prompt or a guaranteed fit.
	policy.SafetyTokens = max(int64(1024), policy.ContextWindowTokens/10)
	if policy.OutputReserveTokens >= policy.ContextWindowTokens || policy.SafetyTokens >= policy.ContextWindowTokens-policy.OutputReserveTokens ||
		policy.WrapperReserveTokens >= min(policy.MaxInputTokens, policy.ContextWindowTokens-policy.OutputReserveTokens-policy.SafetyTokens) {
		return nil
	}
	policy.Revision = "signed-capacity:" + runtimeRevision + ":" + capacityRevision
	return policy
}

func contextSummaryCapacityLimits(entry poolwire.ModelCapacityEntry) (window, input, output int64, ok bool) {
	window, input = entry.ContextLength, entry.InputTokenLimit
	if window <= 0 || input < 0 || entry.KnownInputTokenLimit < 0 || entry.OutputTokenLimit < 0 || entry.KnownOutputTokenLimit < 0 || entry.MaxCompletionTokens < 0 {
		return 0, 0, 0, false
	}
	switch entry.Executor {
	case "codex":
		// Codex registration uses ContextLength and MaxCompletionTokens for the
		// total window and complete generation allowance. An absent independent
		// input cap does not invalidate the explicitly registered total window.
		if entry.MaxCompletionTokens <= 0 {
			return 0, 0, 0, false
		}
		output = max(entry.MaxCompletionTokens, entry.OutputTokenLimit, entry.KnownOutputTokenLimit)
		if input == 0 {
			input = window
		}
		// An unknown independent input cap on one candidate must not erase
		// a smaller positive cap explicitly configured on another candidate.
		if entry.KnownInputTokenLimit > 0 {
			input = min(input, entry.KnownInputTokenLimit)
		}
	default:
		// No complete output/reasoning contract has been established for the
		// other executor translators. Do not infer one from a public model name.
		return 0, 0, 0, false
	}
	return window, min(input, window), output, true
}

func contextSummaryRouteCounter(observations []service.PoolModelCapacityObservation) contextSummaryPayloadCounter {
	return func(ctx context.Context, _ service.ContextSummaryTarget, wire []byte) (int64, error) {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		// Re-encode the whole envelope with the actual upstream model for each
		// possible stage. Source text is counted with its wrapper exactly once.
		var envelope map[string]any
		if common.Unmarshal(wire, &envelope) != nil {
			return 0, model.ErrContextSummaryInvalid
		}
		var largest int64
		for _, observed := range observations {
			if !observed.ExpiresAt.After(time.Now()) {
				return 0, errors.New("context_summary_capacity_observation_expired")
			}
			envelope["model"] = observed.Entry.UpstreamModel
			raw, err := common.Marshal(envelope)
			if err != nil {
				return 0, err
			}
			count := service.CountTextToken(string(raw), observed.Entry.RegistryModel)
			if count <= 0 {
				return 0, service.ErrContextSummaryModelBudgetPolicy
			}
			largest = max(largest, int64(count))
		}
		return largest, ctx.Err()
	}
}
