package relay

import (
	"bytes"
	"context"
	"errors"
	"time"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/contextcompact"
	"github.com/QuantumNous/new-api/pkg/contextsummary"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

// This is an internal writer input, never an HTTP capability. The host supplies
// the authenticated scope and actual selected route. SourceQuality describes
// available material, not model fidelity or a restored original transcript.
type clientCommonWriteSpec struct {
	Scope                           model.ContextSummaryScope
	RouteIdentitySHA, SourceQuality string
	PromptBytes                     int
	DispatchMaxBytes                int64
	PoolParent                      *relaycommon.RelayInfo // verified native-to-common handoff only
	batchCycleID                    string
	batchPlan                       *contextcompact.ClientCommonPlan
	completedBatches                []contextcompact.ClientCommonBatch
}

type clientCommonWriteResult struct {
	Cycle             contextcompact.ClientCycle
	Invocation        *model.ClientHistoryInvocation
	Available, Reused bool
	OwnInvocation     bool // this request reserved the invocation, even if adoption later fails
	candidate         []byte
	batchInvocations  []*model.ClientHistoryInvocation
}

func (r clientCommonWriteResult) ownedInvocations() []*model.ClientHistoryInvocation {
	if r.batchInvocations != nil {
		return r.batchInvocations
	}
	if r.OwnInvocation && r.Invocation != nil {
		return []*model.ClientHistoryInvocation{r.Invocation}
	}
	return nil
}

type clientCommonWriterDependencies struct {
	metadata    *model.ClientHistoryMetadataStore
	invocations *model.ClientHistoryInvocationStore
	now         func() time.Time
	round       func(*gin.Context, *relaycommon.RelayInfo, *dto.OpenAIResponsesRequest, ContextSummaryCommonPaidRoundSpec) (ContextSummaryCommonPaidRoundResult, *types.NewAPIError)
	compress    func(context.Context, []byte, []string) []byte
	budget      func(*gin.Context, *relaycommon.RelayInfo, *dto.OpenAIResponsesRequest, clientCommonWriteSpec) clientCommonBatchBudget
}

// writeClientCommonCycle joins the client-only plan to independent paid
// dispatch and the metadata ledger. It never publishes HTTP output, changes
// parent billing, reads a body mirror or erases the supplied native lane. Its
// error is an optional-lane outcome; the host retains result.Cycle and decides
// how its ordinary response continues. Inline callers must first CompleteCycle
// with the accepted terminal so the plan includes newly returned readable items.
func writeClientCommonCycle(c *gin.Context, parent *relaycommon.RelayInfo, template *dto.OpenAIResponsesRequest, cycle contextcompact.ClientCycle, spec clientCommonWriteSpec) (clientCommonWriteResult, error) {
	return writeClientCommonCycleUsing(c, parent, template, cycle, spec, clientCommonWriterDependencies{
		metadata:    model.NewClientHistoryMetadataStore(model.DB, nil),
		invocations: model.NewClientHistoryInvocationStore(model.DB, nil), now: time.Now,
		round: RunContextSummaryCommonPaidRound, compress: service.CompressEnglishSummaryJSON,
		budget: resolveClientCommonBatchBudget,
	})
}

func writeClientCommonCycleUsing(c *gin.Context, parent *relaycommon.RelayInfo, template *dto.OpenAIResponsesRequest, cycle contextcompact.ClientCycle, spec clientCommonWriteSpec, deps clientCommonWriterDependencies) (result clientCommonWriteResult, failure error) {
	return writeClientCommonBatchesUsing(c, parent, template, cycle, spec, deps)
}

func writeClientCommonBatchUsing(c *gin.Context, parent *relaycommon.RelayInfo, template *dto.OpenAIResponsesRequest, cycle contextcompact.ClientCycle, spec clientCommonWriteSpec, deps clientCommonWriterDependencies) (result clientCommonWriteResult, failure error) {
	result.Cycle = cycle
	validQuality := spec.SourceQuality == "full_source" || spec.SourceQuality == "summary_only" || spec.SourceQuality == "mixed" || spec.SourceQuality == "native_plus_delta"
	if c == nil || c.Request == nil || parent == nil || template == nil || deps.metadata == nil || deps.invocations == nil || deps.now == nil || deps.round == nil || deps.compress == nil ||
		cycle.Validate() != nil || spec.Scope.OwnerUserID != parent.UserId || spec.Scope.OwnerUserID <= 0 || spec.Scope.SessionID == "" ||
		cycle.Scope.SessionSHA256 != model.PoolStageDigest([]byte(spec.Scope.SessionID)) || !validQuality ||
		spec.DispatchMaxBytes <= 0 || spec.DispatchMaxBytes > 64<<20 {
		return result, model.ErrClientHistoryInvocationInvalid
	}
	metadata, err := deps.metadata.Read(c.Request.Context(), spec.Scope)
	if err != nil {
		return result, err
	}
	if metadata == nil || metadata.Revoked || metadata.Epoch != cycle.Scope.Epoch {
		return result, model.ErrClientHistoryMetadataConflict
	}
	if cycle.Common.Status == "ready" {
		result.Available, result.Reused = true, true
		return result, nil
	}
	var plan contextcompact.ClientCommonPlan
	if spec.batchPlan != nil {
		plan = *spec.batchPlan
	} else {
		plan, err = contextcompact.BuildClientCommonPlan(cycle, spec.PromptBytes)
	}
	if err != nil {
		return result, err
	}
	sources := plan.Sources()
	if len(sources) == 0 {
		return result, contextcompact.ErrClientCommonNoReduction
	}
	canReduce, err := plan.HasReductionOpportunity()
	if err != nil {
		return result, err
	}
	if !canReduce {
		return result, contextcompact.ErrClientCommonNoReduction
	}
	// Parent summary budgets and selection callbacks refer to another source.
	// This private payload is built solely from the just-frozen client plan.
	promptContext := c.Copy()
	clearPrivateHistoryContext(promptContext)
	delete(promptContext.Keys, contextSummaryV2TextPlanKey)
	delete(promptContext.Keys, contextSummaryV2TextBudgetKey)
	roundParent := parent
	invocationCycle := cycle.ID
	if spec.batchCycleID != "" {
		invocationCycle = spec.batchCycleID
	}
	if spec.PoolParent != nil {
		if spec.PoolParent.UserId != parent.UserId || spec.PoolParent.TokenId != parent.TokenId ||
			!service.IsPoolStageRelay(spec.PoolParent) || spec.PoolParent.OriginModelName == "" || spec.PoolParent.PoolActualProvider == "" {
			return result, model.ErrClientHistoryInvocationInvalid
		}
		roundParent = spec.PoolParent
		copy := *template
		copy.Model = roundParent.OriginModelName
		template = &copy
		// This independent destination has its own bounded invocation ledger;
		// the canonical source/cycle and prior paid outcomes are not rewritten.
		invocationCycle = model.PoolStageDigest([]byte("common-handoff-v1\x00" + invocationCycle + "\x00" + spec.RouteIdentitySHA + "\x00" + roundParent.PoolActualProvider + "\x00" + roundParent.PoolUpstreamModel))
	}
	payload, err := clientCommonSummaryPayload(promptContext, template, plan, plan.GenerationInstructions())
	if err != nil {
		return result, err
	}
	if int64(len(payload.wire)) > spec.DispatchMaxBytes {
		return result, model.ErrClientHistoryInvocationInvalid
	}
	key := model.ClientHistoryInvocationKey{Branch: cycle.Scope.Branch, Epoch: cycle.Scope.Epoch,
		CycleID: invocationCycle, Lane: model.ClientHistoryLaneCommon, SourceSHA: cycle.SourceSHA256,
		PlannedRequestSHA: model.PoolStageDigest(payload.wire), RouteIdentitySHA: spec.RouteIdentitySHA}
	claim, owned, err := deps.invocations.Reserve(c.Request.Context(), spec.Scope, key, deps.now().Add(3*time.Minute))
	result.Invocation = claim
	if err != nil {
		return result, err
	}
	// Each bounded batch has its own immutable claim. Re-entering the same
	// batch cannot spend a successor or replay unknown paid work.
	attemptKey := "context_client_common_attempted_" + invocationCycle
	alreadyAttempted := c.GetBool(attemptKey)
	c.Set(attemptKey, true)
	if !owned {
		if alreadyAttempted {
			return result, model.ErrClientHistoryInvocationConflict
		}
		// An accounted, syntactically rejected private summary may get a bounded
		// new invocation. Successful or unknown work remains non-replayable.
		claim, owned, err = deps.invocations.ReserveCommonRecovery(c.Request.Context(), spec.Scope, key, deps.now().Add(3*time.Minute))
		result.Invocation = claim
		if err != nil || !owned {
			return result, errors.Join(model.ErrClientHistoryInvocationConflict, err)
		}
		key = claim.ClientHistoryInvocationKey
	}
	result.OwnInvocation = true
	finishHealth := service.BeginCommonGenerationHealth()
	healthOutcome := service.CommonGenerationFailed
	defer func() { finishHealth(healthOutcome) }()
	round, apiErr := deps.round(c, roundParent, &payload.request, ContextSummaryCommonPaidRoundSpec{
		RequestID: claim.RequestID, DispatchMaxBytes: spec.DispatchMaxBytes,
		BeforeDispatch: func(ctx context.Context, digest string) error {
			row, markErr := deps.invocations.MarkDispatched(ctx, spec.Scope, key, claim.Fence, digest)
			if markErr == nil {
				result.Invocation = row
			}
			return markErr
		},
	})
	// The upstream recorder already observes HTTP/SSE failures. Keep local
	// adoption/accounting failures independently even when native succeeds.
	// Only this paid invocation's owner can archive them; retries never get here.
	var regressionCodes []string
	var candidate []byte
	defer func() {
		if len(regressionCodes) == 0 || !round.Attempted && !round.Dispatched {
			return
		}
		if archiveErr := recordClientCommonFailure(c, parent, cycle, spec, result.Invocation, payload.wire, round, candidate, regressionCodes); archiveErr != nil {
			// Diagnostic persistence cannot change the common result or invalidate
			// the independently usable native lane retained by the caller.
			_ = recordContextSummaryDiagnosticFailure(c, parent.RequestId, "context_client_common", archiveErr)
		}
	}()
	observation := model.ClientHistoryInvocationResult{State: model.ClientHistoryInvocationFailed}
	if round.Usage != nil {
		observation.UsageKnown = true
		observation.InputTokens, observation.OutputTokens = int64(round.Usage.PromptTokens), int64(round.Usage.CompletionTokens)
		observation.CacheReadTokens = int64(round.Usage.PromptTokensDetails.CachedTokens)
		observation.ReasoningTokens = int64(round.Usage.CompletionTokenDetails.ReasoningTokens)
	}
	if apiErr != nil || !round.Dispatched || !round.BillingConfirmed {
		failure = errors.New("context_client_common_round_failed")
		observation.ErrorCode = "context_client_common_round_failed"
		if round.Attempted && (!round.Dispatched || round.Usage == nil || !round.BillingConfirmed) {
			observation.State = model.ClientHistoryInvocationUnknown
			healthOutcome = service.CommonGenerationUnknown
		}
	} else {
		refs := make([]string, 0, len(sources))
		for _, source := range sources {
			refs = append(refs, source.Ref)
		}
		normalized := service.NormalizePrivateCommonSummaryCandidate(round.Text, refs)
		presentation := service.NormalizeCommonSummaryPresentation(round.Text)
		if !bytes.Equal(normalized, presentation) {
			if _, invalid := contextsummary.ParseV2(presentation, refs, contextsummary.DefaultMaxBytes); invalid != nil {
				if _, valid := contextsummary.ParseV2(normalized, refs, contextsummary.DefaultMaxBytes); valid == nil {
					regressionCodes = append(regressionCodes, "context_client_common_candidate_repaired")
				}
			}
		}
		candidate = deps.compress(c.Request.Context(), normalized, refs)
		batches := append(append([]contextcompact.ClientCommonBatch(nil), spec.completedBatches...), contextcompact.ClientCommonBatch{Plan: plan, Candidate: candidate})
		items, finishErr := contextcompact.FinishClientCommonBatches(cycle, batches)
		failure = finishErr
		if finishErr == nil {
			modelName := payload.request.Model
			if round.Info != nil && round.Info.ChannelMeta != nil && round.Info.UpstreamModelName != "" {
				modelName = round.Info.UpstreamModelName
			}
			if round.Producer.Kind == "signed_pool_receipt" {
				// Pool fallback can leave the outer alias in ChannelMeta. The
				// independently verified final stage describes the actual model.
				modelName = round.Producer.UpstreamModel
				if modelName == "" {
					modelName = round.Producer.ActualModel
				}
			}
			result.Cycle, failure = cycle.WithResult(false, contextcompact.ClientCycleResult{
				CycleID: cycle.ID, SourceSHA256: cycle.SourceSHA256, DeliverySHA256: result.Invocation.DeliverySHA,
				SourceQuality: spec.SourceQuality, Model: modelName, Provider: round.Producer.ProviderID, Items: items,
			})
		}
		if failure == nil {
			observation.State, observation.OutputSHA = model.ClientHistoryInvocationSucceeded, result.Cycle.Common.OutputSHA256
		} else {
			observation.ErrorCode = clientCommonCandidateErrorCode(failure)
			healthOutcome = service.CommonGenerationCandidateRejected
			if errors.Is(failure, contextcompact.ErrClientCommonNoReduction) {
				healthOutcome = service.CommonGenerationNoReduction
			}
			regressionCodes = append(regressionCodes, observation.ErrorCode)
		}
	}
	if failure != nil {
		// A rejected candidate never replaces the readable source. Actual usage
		// was still settled by the private child, independently of adoption.
		result.Cycle = cycle
	}
	if observation.State != model.ClientHistoryInvocationUnknown && observation.OutputSHA == "" && len(round.RawResponse) > 0 {
		observation.OutputSHA = model.PoolStageDigest(round.RawResponse)
	}
	// Start the write budget only after candidate processing. Optional English
	// scoring may outlast this timeout, but must not consume the ledger's time.
	// Cancellation still cannot erase incurred usage or authorize publication.
	recordContext, cancel := context.WithTimeout(context.WithoutCancel(c.Request.Context()), 15*time.Second)
	defer cancel()
	row, recordErr := deps.invocations.Complete(recordContext, spec.Scope, key, claim.Fence, observation)
	if recordErr != nil {
		regressionCodes = append(regressionCodes, "context_client_common_recording_failed")
		healthOutcome = service.CommonGenerationRecordingFailed
		result.Cycle = cycle
		return result, errors.Join(failure, recordErr)
	}
	result.Invocation = row
	if failure != nil {
		return result, failure
	}
	// Re-check current authority after the paid work, never regenerate on
	// revocation and never substitute a server body for a lost client result.
	confirmed, err := deps.invocations.ReadForPublish(c.Request.Context(), spec.Scope, key)
	if err != nil || confirmed.Result.OutputSHA != result.Cycle.Common.OutputSHA256 || confirmed.DeliverySHA != result.Cycle.Common.DeliverySHA256 {
		if !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
			regressionCodes = append(regressionCodes, "context_client_common_publication_failed")
		}
		healthOutcome = service.CommonGenerationPublicationFailed
		result.Cycle = cycle
		if err == nil {
			err = model.ErrClientHistoryInvocationConflict
		}
		return result, err
	}
	result.Available = true
	result.candidate = candidate
	healthOutcome = service.CommonGenerationReady
	return result, nil
}

// Persist only bounded static classifications, never model text or err.Error().
// Unknown failures retain the existing generic category for compatibility.
func clientCommonCandidateErrorCode(err error) string {
	switch {
	case errors.Is(err, contextsummary.ErrInvalidSummary):
		return "context_client_common_summary_invalid"
	case errors.Is(err, contextsummary.ErrSummaryTooLarge):
		return "context_client_common_summary_too_large"
	case errors.Is(err, contextsummary.ErrUntrustedSource):
		return "context_client_common_source_not_allowed"
	case errors.Is(err, contextcompact.ErrClientCommonNoReduction):
		return "context_client_common_no_reduction"
	case errors.Is(err, contextcompact.ErrClientCycleConflict):
		return "context_client_common_history_conflict"
	}
	var compact *contextcompact.Error
	if errors.As(err, &compact) && compact.Code == "context_compaction_client_summary_language" {
		return "context_client_common_summary_language"
	}
	return "context_client_common_candidate_rejected"
}
