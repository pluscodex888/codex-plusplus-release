package relay

import (
	"context"
	"errors"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/contextcompact"
	"github.com/QuantumNous/new-api/pkg/errorregression"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// A bounded auxiliary job, never a foreground admission condition. Unknown
// capacity retains the previous per-batch byte budget, not a guessed window.
type clientCommonBatchBudget struct {
	MaxBytes int
	Fits     func(context.Context, contextSummaryPayload) (bool, error)
}

// Aggregate response usage without modifying any independent billing receipt.
// One unknown dispatched batch makes the total unknown, never a partial total.
func (r clientCommonWriteResult) batchUsage() (model.ClientHistoryInvocationResult, bool) {
	total := model.ClientHistoryInvocationResult{UsageKnown: true}
	dispatched := false
	for _, row := range r.ownedInvocations() {
		sent := row.DispatchedAt != 0 || row.State == model.ClientHistoryInvocationUnknown
		dispatched = dispatched || sent
		if !row.Result.UsageKnown {
			if sent {
				total.UsageKnown = false
			}
			continue
		}
		for _, pair := range []struct {
			to *int64
			n  int64
		}{
			{&total.InputTokens, row.Result.InputTokens}, {&total.OutputTokens, row.Result.OutputTokens},
			{&total.CacheReadTokens, row.Result.CacheReadTokens}, {&total.ReasoningTokens, row.Result.ReasoningTokens},
		} {
			if pair.n < 0 || *pair.to > math.MaxInt64-pair.n {
				total.UsageKnown = false
				continue
			}
			*pair.to += pair.n
		}
	}
	return total, dispatched
}

func resolveClientCommonBatchBudget(c *gin.Context, parent *relaycommon.RelayInfo, request *dto.OpenAIResponsesRequest, spec clientCommonWriteSpec) clientCommonBatchBudget {
	budget := clientCommonBatchBudget{MaxBytes: spec.PromptBytes}
	if c == nil || parent == nil || request == nil {
		return budget
	}
	key, ok := service.PoolRequestModelCapacityKey(parent)
	if !ok {
		return budget
	}
	now := time.Now()
	observations, ok := service.LookupPoolPlanModelCapacities(key, now)
	if !ok {
		return budget
	}
	target := service.ContextSummaryTarget{Model: key.Model, Provider: strconv.Itoa(key.ChannelID)}
	policy := contextSummaryCapacityBudgetPolicy(target, model.ContextSummaryOrdinary, observations, now)
	if policy == nil {
		return budget
	}
	available := min(policy.MaxInputTokens, policy.ContextWindowTokens-policy.OutputReserveTokens-policy.SafetyTokens) - policy.WrapperReserveTokens
	if available <= 0 {
		return budget
	}
	budget.MaxBytes = min(service.ContextSummaryGenerationMaxBytes, int(spec.DispatchMaxBytes))
	counter := contextSummaryRouteCounter(observations)
	budget.Fits = func(ctx context.Context, payload contextSummaryPayload) (bool, error) {
		count, err := counter(ctx, target, payload.wire)
		return err == nil && count > 0 && count <= available, err
	}
	return budget
}

// Batch selection is local work. Shrink the optional payload until its complete
// envelope fits the observed route; never send an oversized probe to a model.
func selectClientCommonBatch(c *gin.Context, request *dto.OpenAIResponsesRequest, cycle contextcompact.ClientCycle, excluded map[string]bool, budget clientCommonBatchBudget, dispatchMax int64) (contextcompact.ClientCommonPlan, error) {
	limit := budget.MaxBytes
	for limit > 0 {
		plan, err := contextcompact.BuildClientCommonPlanExcluding(cycle, limit, excluded)
		if err != nil || len(plan.Sources()) == 0 {
			return plan, err
		}
		payload, err := clientCommonSummaryPayload(c, request, plan, plan.GenerationInstructions())
		if err != nil {
			return plan, err
		}
		fits := int64(len(payload.wire)) <= dispatchMax
		if fits && budget.Fits != nil {
			fits, err = budget.Fits(c.Request.Context(), payload)
		}
		if err != nil {
			return plan, err
		}
		if fits {
			return plan, nil
		}
		limit /= 2
	}
	return contextcompact.ClientCommonPlan{}, contextcompact.ErrClientCommonNoReduction
}

func writeClientCommonBatchesUsing(c *gin.Context, parent *relaycommon.RelayInfo, template *dto.OpenAIResponsesRequest, cycle contextcompact.ClientCycle, spec clientCommonWriteSpec, deps clientCommonWriterDependencies) (clientCommonWriteResult, error) {
	// Retain the existing identity, reuse and invalid-input handling. Only a
	// pending common lane receives bounded extra work; native is never changed.
	if c == nil || c.Request == nil || parent == nil || template == nil || cycle.Validate() != nil || cycle.Common.Status == "ready" {
		return writeClientCommonBatchUsing(c, parent, template, cycle, spec, deps)
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 180*time.Second)
	defer cancel()
	child := c.Copy()
	child.Request = c.Request.Clone(ctx)
	clearPrivateHistoryContext(child)
	delete(child.Keys, contextSummaryV2TextPlanKey)
	delete(child.Keys, contextSummaryV2TextBudgetKey)
	budgetParent, budgetTemplate := parent, template
	if spec.PoolParent != nil {
		budgetParent = spec.PoolParent
		copy := *template
		copy.Model = budgetParent.OriginModelName
		budgetTemplate = &copy
	}
	budget := clientCommonBatchBudget{MaxBytes: spec.PromptBytes}
	if deps.budget != nil {
		budget = deps.budget(child, budgetParent, budgetTemplate, spec)
	}
	excluded := make(map[string]bool)
	var completed []contextcompact.ClientCommonBatch
	var owned []*model.ClientHistoryInvocation
	result := clientCommonWriteResult{Cycle: cycle}
	for batch := 0; batch < 4; batch++ {
		plan, err := selectClientCommonBatch(child, budgetTemplate, cycle, excluded, budget, spec.DispatchMaxBytes)
		if err == nil && len(plan.Sources()) == 0 {
			break
		}
		if err != nil {
			recordClientCommonBatchDiagnostic(c, parent, cycle, "context_client_common_batch_budget", len(completed))
			if result.Available {
				return result, nil
			}
			return result, err
		}
		batchSpec := spec
		batchSpec.batchPlan, batchSpec.completedBatches = &plan, completed
		if batch > 0 {
			batchSpec.batchCycleID = model.PoolStageDigest([]byte("common-batch-v1\x00" + cycle.ID + "\x00" + strconv.Itoa(batch)))
		}
		next, err := writeClientCommonBatchUsing(child, parent, template, cycle, batchSpec, deps)
		if next.OwnInvocation && next.Invocation != nil {
			owned = append(owned, next.Invocation)
		}
		next.batchInvocations = owned
		result.batchInvocations = owned
		// Carry the dedup marker back to the original request, too.
		for k, v := range child.Keys {
			if strings.HasPrefix(k, "context_client_common_attempted_") {
				c.Set(k, v)
			}
		}
		if err != nil {
			// Earlier successful batches remain useful. A later failure must not
			// discard their paid results or turn into a new foreground gate.
			if result.Available && c.Request.Context().Err() == nil &&
				!errors.Is(err, model.ErrClientHistoryMetadataRevoked) && !errors.Is(err, model.ErrClientHistoryMetadataConflict) {
				return result, nil
			}
			return next, err
		}
		result = next
		completed = append(completed, contextcompact.ClientCommonBatch{Plan: plan, Candidate: next.candidate})
		for _, source := range plan.Sources() {
			excluded[source.Ref] = true
		}
	}
	if !result.Available {
		return result, contextcompact.ErrClientCommonNoReduction
	}
	before, _ := common.Marshal(cycle.Common.Items)
	after, _ := common.Marshal(result.Cycle.Common.Items)
	// Diagnostics only. A small reduction still publishes the usable result;
	// there is no retry-until-small loop or new error returned to the session.
	if len(after)*100 > len(before)*90 {
		recordClientCommonBatchDiagnostic(c, parent, cycle, "context_client_common_reduction_small", len(completed))
	}
	if len(completed) == 4 {
		remaining, err := contextcompact.BuildClientCommonPlanExcluding(cycle, budget.MaxBytes, excluded)
		if err != nil || len(remaining.Sources()) > 0 {
			recordClientCommonBatchDiagnostic(c, parent, cycle, "context_client_common_batch_limit", len(completed))
		}
	}
	return result, nil
}

func recordClientCommonBatchDiagnostic(c *gin.Context, parent *relaycommon.RelayInfo, cycle contextcompact.ClientCycle, code string, batches int) {
	if c == nil || c.Request == nil || parent == nil {
		return
	}
	body, err := common.Marshal(map[string]any{"input": cycle.Common.Items})
	if err != nil {
		return
	}
	_, err = errorregression.RecordDegradation(c.Request.Context(), code, body, body, errorregression.DegradationMetadata{
		RequestID: parent.RequestId, Model: parent.OriginModelName, Stage: "context_client_common",
		Reason: code + "_completed_" + strconv.Itoa(batches), Scope: cycle.Scope.SessionSHA256,
		SourceRevision: cycle.Boundary.Revision, SourceEpoch: cycle.Scope.Epoch,
		Disposition: errorregression.AuxiliarySourceIgnored, EvidenceFormat: "rendered_request",
	})
	if err != nil && !errors.Is(err, context.Canceled) {
		_ = recordContextSummaryDiagnosticFailure(c, parent.RequestId, "context_client_common", err)
	}
}
