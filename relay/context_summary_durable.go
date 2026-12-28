package relay

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/contextsummary"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

const contextSummaryDurableKey = "context_summary_durable_runtime"
const contextSummaryReuseKey = "context_summary_verified_reuse"

type contextSummaryReuse struct {
	JobID  string
	UserID int
}

// No-usage is not a no-charge proof (fixed-price expressions can charge zero
// tokens). Only a verified durable reuse bypasses the pricing path and releases
// this new outer request's reservation with an explicit zero settlement.
func settleContextSummaryReuse(c *gin.Context, info *relaycommon.RelayInfo) (bool, error) {
	value, ok := c.Get(contextSummaryReuseKey)
	if !ok {
		return false, nil
	}
	reuse, ok := value.(contextSummaryReuse)
	if !ok || reuse.JobID == "" || reuse.UserID != info.UserId {
		return true, model.ErrContextSummaryInvalid
	}
	return true, service.SettleVerifiedSummaryReuse(c, info)
}

// Only the existing signed pool per-call contract permits a completed summary
// without measured usage. Its charge is already durable; the normal pool
// settler rereads the frozen quote instead of treating empty counters as free.
// A route's UsePrice flag alone is not a settlement receipt.
func contextSummarySettledWithoutUsage(info *relaycommon.RelayInfo, producer service.ContextSummaryProducerIdentity) bool {
	if !service.IsPoolStageRelay(info) || producer.Kind != "signed_pool_receipt" || producer.RequestID == "" || producer.RequestID != info.RequestId || producer.StageIndex < 0 || producer.ReceiptDigest == "" {
		return false
	}
	stage, err := model.GetPoolBillingStage(producer.RequestID, producer.StageIndex)
	if err != nil || stage.State != "settled" || stage.ReceiptDigest != producer.ReceiptDigest || stage.ProviderID != producer.ProviderID || stage.ActualModel != producer.ActualModel || stage.UpstreamModel != producer.UpstreamModel {
		return false
	}
	var frozen struct {
		Mode string `json:"mode"`
	}
	return common.UnmarshalJsonStr(stage.PriceSnapshotJSON, &frozen) == nil && frozen.Mode == "per_call"
}

// The source-ingestion boundary installs this only after persisting the exact
// snapshot and checking current authenticated conversation ownership. It is not
// a client flag. Ordinary settlement stays on the original outer relay lease.
type ContextSummaryDurableRuntime struct {
	Engine           *service.ContextSummaryEngine
	Request          service.ContextSummaryRunRequest
	PreparationError error
}

func SetContextSummaryDurableRuntime(c *gin.Context, runtime ContextSummaryDurableRuntime) {
	c.Set(contextSummaryDurableKey, runtime)
}

func contextSummaryDurableGenerator(c *gin.Context, deps contextCompactionDependencies) (contextSummaryV2Generator, bool, error) {
	value, present := c.Get(contextSummaryDurableKey)
	if !present {
		return nil, false, nil
	}
	runtime, ok := value.(ContextSummaryDurableRuntime)
	if !ok || runtime.Engine == nil {
		return nil, true, model.ErrContextSummaryInvalid
	}
	if runtime.Request.Purpose == model.ContextSummaryAdvanced {
		return contextSummaryAdvancedDurableGenerator(c, runtime)
	}
	if runtime.Request.Purpose != model.ContextSummaryOrdinary {
		return nil, true, model.ErrContextSummaryInvalid
	}
	generate := func(c *gin.Context, info *relaycommon.RelayInfo, request *dto.OpenAIResponsesRequest, sources []contextsummary.PromptSource) (contextSummaryV2GenerationResult, error) {
		fail := func(err error) (contextSummaryV2GenerationResult, error) {
			return contextSummaryV2GenerationResult{}, err
		}
		if runtime.Request.Scope.OwnerUserID != info.UserId {
			return fail(model.ErrContextSummaryInvalid)
		}
		bundle, err := service.LoadContextSummarySource(runtime.Engine.Cipher, runtime.Request.Scope, runtime.Request.Branch, runtime.Request.Snapshot)
		if err != nil {
			return fail(err)
		}
		stored, err := service.ContextSummaryGenerationSources(bundle.Sources)
		if err != nil {
			return fail(err)
		}
		if !contextSummarySourcesEqual(stored, sources) {
			return fail(model.ErrContextSummaryConflict)
		}
		engine := *runtime.Engine
		runRequest := runtime.Request
		var preparedBudget *contextSummaryTextBudget
		var preparedSources []contextsummary.PromptSource
		if engine.ResolveGenerationBudget == nil {
			engine.ResolveGenerationBudget = contextSummaryOrdinaryRouteBudgetResolver(c, info, request, func() *contextSummaryTextBudget { return preparedBudget })
		}
		planValue, budgetPlanPresent := c.Get(contextSummaryV2TextPlanKey)
		if budgetPlanPresent {
			plan, valid := planValue.(contextSummaryV2Plan)
			if !valid || !contextSummarySourcesEqual(plan.sources, sources) {
				return fail(model.ErrContextSummaryInvalid)
			}
			previousPolicy := runRequest.PrepareOrdinaryGeneration
			runRequest.OrdinaryGenerationPolicy = model.ContextSummaryOrdinaryInputBudgetPolicy
			runRequest.PrepareOrdinaryGeneration = func(covered map[string]string, retained *contextsummary.Body, pending []contextsummary.PromptSource) error {
				if previousPolicy != nil {
					if err := previousPolicy(covered, retained, pending); err != nil {
						return err
					}
				}
				budget, err := plan.textBudget(covered, retained, pending)
				if err != nil {
					return err
				}
				budget, err = limitContextSummaryOrdinaryInputBudget(budget, pending)
				if err != nil {
					return err
				}
				preparedBudget = &budget
				preparedSources = append([]contextsummary.PromptSource(nil), pending...)
				return nil
			}
		}
		var actualUsage *dto.Usage
		generatedThisRun := false
		engine.Generate = func(ctx context.Context, g service.ContextSummaryGeneration) (service.ContextSummaryGenerationResult, error) {
			generatedThisRun = true
			var generated service.ContextSummaryGenerationResult
			// The engine has removed completed, unchanged source segments. Verify
			// its remaining prompt is the same verified background subset before
			// using the metered relay. Completion ingestion trims boundary space;
			// compare that representation without changing cold bytes or hashes.
			// Sending the original list would recompress old blocks.
			var incremental struct {
				Sources []contextsummary.PromptSource `json:"sources"`
			}
			if common.DecodeJsonStrict([]byte(g.Input), &incremental) != nil || len(incremental.Sources) == 0 {
				return generated, model.ErrContextSummaryInvalid
			}
			allowed := make(map[string]string, len(sources))
			for _, source := range sources {
				allowed[source.Ref] = source.Text
			}
			for _, source := range incremental.Sources {
				if text, exists := allowed[source.Ref]; !exists || strings.TrimSpace(text) != strings.TrimSpace(source.Text) {
					return generated, model.ErrContextSummaryConflict
				}
				delete(allowed, source.Ref)
			}
			if budgetPlanPresent && (preparedBudget == nil || !contextSummarySourcesEqual(preparedSources, incremental.Sources)) {
				return generated, model.ErrContextSummaryInvalid
			}
			// Bind the dispatched request to the durable reservation. The current
			// route must already be resolved; a changed channel, mapped model or
			// reasoning level cannot consume this invocation's lease.
			effort := info.ReasoningEffort
			if request.Reasoning != nil && request.Reasoning.Effort != "" {
				effort = request.Reasoning.Effort
			}
			if info.ChannelMeta == nil || info.ChannelId <= 0 || strconv.Itoa(info.ChannelId) != g.Target.Provider || info.UpstreamModelName != g.Target.Model || effort != g.Target.Effort {
				return generated, model.ErrContextSummaryConflict
			}
			if err := g.BeforeSend(); err != nil {
				return generated, err
			}
			child := c.Copy()
			child.Request = c.Request.Clone(ctx)
			if preparedBudget != nil {
				child.Set(contextSummaryV2TextBudgetKey, *preparedBudget)
			}
			var identity ContextSummaryV2ModelIdentity
			SetContextSummaryV2ModelObserver(child, func(actual ContextSummaryV2ModelIdentity) { identity = actual })
			raw, usage, err := ordinaryContextSummaryV2(child, info, request, incremental.Sources, deps.round)
			actualUsage = usage
			generated.Text, generated.ActualModel, generated.Sent = string(raw), identity.RoutedModel, true
			generated.Producer = identity.Producer
			if err == nil && usage == nil {
				if contextSummarySettledWithoutUsage(info, identity.Producer) {
					// This is a new, paid invocation with unreported token counters,
					// not a reused summary. Keep the normal settlement path active.
					actualUsage = &dto.Usage{}
				} else {
					// Completion alone cannot establish the charge. Leave the
					// invocation queryable and prevent an unmetered published result
					// from becoming a free reuse on the next HTTP request.
					err = errors.New("context_summary_v2_usage_missing")
				}
			}
			// An absent completion after dispatch is unresolved, not proof that the
			// provider did no work. Recovery observes it instead of replaying.
			generated.OutcomeUnknown = err != nil && usage == nil
			var upstreamFailure contextSummaryUpstreamFailure
			if errors.As(err, &upstreamFailure) && upstreamFailure.admissionRejected {
				generated.OutcomeUnknown = false
			}
			if usage != nil {
				generated.Usage = model.ContextSummaryUsage{InputTokens: int64(usage.PromptTokens), OutputTokens: int64(usage.CompletionTokens), CacheReadTokens: int64(usage.PromptTokensDetails.CachedTokens), CacheWriteTokens: int64(usage.PromptTokensDetails.CachedCreationTokens), ReasoningTokens: int64(usage.CompletionTokenDetails.ReasoningTokens)}
			}
			return generated, err
		}
		result, err := engine.Run(c.Request.Context(), runRequest)
		if result.JobID != "" {
			c.Header("X-AiOpenTool-Summary-Job", result.JobID)
		}
		if result.State != "" {
			c.Header("X-AiOpenTool-Summary-State", result.State)
		}
		if errors.Is(err, service.ErrContextSummaryNoReduction) {
			// Use the existing measured no-reduction response/continuation path.
			// Preserve this invocation's usage; an observed failed block has no
			// new usage and must not become a verified-success reuse receipt.
			return contextSummaryV2GenerationResult{Usage: actualUsage}, errContextSummaryNoReduction
		}
		if err != nil {
			return contextSummaryV2GenerationResult{Usage: actualUsage}, err
		}
		if result.Body == nil {
			return contextSummaryV2GenerationResult{Usage: actualUsage}, contextSummaryUnpublishedStateError(result.State)
		}
		snapshot := result.Snapshot
		if snapshot == nil {
			return contextSummaryV2GenerationResult{Usage: actualUsage}, model.ErrContextSummaryInvalid
		}
		if len(snapshot.SummaryCoverageCiphertext) == 0 {
			// An idempotent completed-job lookup reads a small summary view.
			// Refill lineage from cold authority only if this same version is
			// still current, never bind a newer summary to the returned body.
			current, readErr := engine.Store.Current(c.Request.Context(), runtime.Request.Scope, runtime.Request.Branch)
			if readErr != nil {
				return contextSummaryV2GenerationResult{Usage: actualUsage}, readErr
			}
			if current.LifecycleEpoch != snapshot.LifecycleEpoch || current.Revision != snapshot.Revision || current.SourceDigest != snapshot.SourceDigest || current.SummaryRevision != snapshot.SummaryRevision || current.SummarySourceRevision != snapshot.SummarySourceRevision {
				return contextSummaryV2GenerationResult{Usage: actualUsage}, model.ErrContextSummaryConflict
			}
			snapshot = current
		}
		binding, err := service.ContextSummaryCheckpointBinding(engine.Cipher, runtime.Request.Scope, runtime.Request.Branch, snapshot)
		if err != nil {
			return contextSummaryV2GenerationResult{Usage: actualUsage}, err
		}
		c.Set(contextSummaryCheckpointBindingKey, binding)
		// Reused results carry zero NEW usage. Previous invocation usage is in
		// the durable ledger and must not be settled a second time.
		if !generatedThisRun && len(result.Invocations) == 0 {
			actualUsage = &dto.Usage{}
			c.Set(contextSummaryReuseKey, contextSummaryReuse{JobID: result.JobID, UserID: info.UserId})
		}
		encoded, err := common.Marshal(result.Body)
		return contextSummaryV2GenerationResult{Raw: encoded, Usage: actualUsage, CoveredSourceFingerprints: result.CoveredSourceFingerprints, PendingSources: result.PendingSources}, err
	}
	return generate, true, nil
}

// An observation of a terminal or unresolved invocation must not claim that
// work is still queued. This only describes the durable state; it never resets
// a job, replays a paid request, or releases an unresolved billing receipt.
func contextSummaryUnpublishedStateError(state string) error {
	switch state {
	case "pending", "running", "validating", "primary_failed", "fallback_ready":
		return errors.New("context_summary_job_pending")
	case "failed":
		return errors.New("context_summary_job_failed")
	case "unknown":
		return errors.New("context_summary_job_outcome_unknown")
	case "expired":
		return errors.New("context_summary_job_expired")
	case "deferred_quota":
		return errors.New("context_summary_job_deferred_quota")
	case "deferred_source_size":
		return errors.New("context_summary_job_deferred_source_size")
	default:
		// A success without a body or an unknown state is an internal contract
		// error, not a reason to keep polling.
		return model.ErrContextSummaryInvalid
	}
}

// Checkpoint-inherited and literal sources may arrive in a different order.
// Their full ref/text set must still equal cold authority; no duplicate, extra
// or missing source can turn this into a subset authorization.
// Only verified background text compares using completion ingestion's boundary
// whitespace normalization. Preserve stored bytes, references and fingerprints,
// including older sources that were persisted before ingestion trimmed text.
func contextSummarySourcesEqual(stored, provided []contextsummary.PromptSource) bool {
	if len(stored) != len(provided) {
		return false
	}
	remaining := make(map[string]string, len(stored))
	for _, source := range stored {
		if _, duplicate := remaining[source.Ref]; duplicate {
			return false
		}
		remaining[source.Ref] = source.Text
	}
	for _, source := range provided {
		if text, exists := remaining[source.Ref]; !exists || strings.TrimSpace(text) != strings.TrimSpace(source.Text) {
			return false
		}
		delete(remaining, source.Ref)
	}
	return len(remaining) == 0
}
