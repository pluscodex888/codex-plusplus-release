package relay

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/claudecompact"
	"github.com/QuantumNous/new-api/pkg/contextcompact"
	"github.com/QuantumNous/new-api/pkg/contextsummary"
	"github.com/QuantumNous/new-api/pkg/serverweb"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func clientHistoryClaudeRoute(info *relaycommon.RelayInfo, request *dto.OpenAIResponsesRequest) bool {
	return info != nil && info.ChannelMeta != nil && request != nil &&
		info.ApiType == constant.APITypeOpenAI && info.ChannelType == constant.ChannelTypeOpenAI &&
		strings.HasPrefix(strings.ToLower(request.Model), "claude-")
}

// The model family selects protocol compatibility, not compaction authority.
// Only a server-signed directory of the actual eligible destinations can select
// Anthropic's signed protocol. Kiro and unresolved/mixed routes use the ordinary
// common writer and never acquire a fabricated native lane.
func clientHistoryClaudeNativeRoute(info *relaycommon.RelayInfo, request *dto.OpenAIResponsesRequest) bool {
	return clientHistoryClaudeRoute(info, request) &&
		service.ClaudeProviderTypeForRelay(info, request.Model) == "official"
}

// This late projection uses the immutable admitted view after destination
// mapping and parameter overrides, before encoding this target's tool names.
// It grants neither a new invocation nor permission to replay a tool.
func selectClientClaudeHistory(c *gin.Context, info *relaycommon.RelayInfo, request *dto.OpenAIResponsesRequest, wire []byte) []byte {
	state := clientHistoryState(c)
	if state == nil || state.err != nil || !clientHistoryClaudeNativeRoute(info, request) ||
		info.PoolRoutingActive || c.GetBool(contextCompactionPrivateRound) || clientHistoryExplicitRequest(info.Request) {
		return wire
	}
	readable, err := state.view.History(false, false)
	if err != nil {
		return wire
	}
	native, matched, err := state.view.HistoryForClaude(request.Model, strconv.Itoa(info.ChannelId))
	if err != nil || !matched {
		return wire
	}
	projected := projectClientNativeWindow(c, info, wire, readable, native)
	if len(projected) == 0 {
		return wire
	}
	c.Set("context_claude_native_compaction", true)
	return projected
}

func completedClaudeCompaction(response serverweb.Object) (*claudecompact.Block, error) {
	if response["status"] != "completed" || response["stop_reason"] != "compaction" ||
		response["error"] != nil || response["incomplete_details"] != nil {
		return nil, claudecompact.ErrNoSummary
	}
	items, ok := response["output"].([]any)
	if !ok || len(items) != 1 {
		return nil, claudecompact.ErrInvalidResponse
	}
	raw, err := common.Marshal(items[0])
	if err != nil {
		return nil, err
	}
	return claudecompact.ParseBlock(raw)
}

func freezeContextSummaryClaudeRequest(request *dto.OpenAIResponsesRequest, limit int64) ([]byte, *dto.OpenAIResponsesRequest, error) {
	if request == nil || !strings.HasPrefix(strings.ToLower(request.Model), "claude-") {
		return nil, nil, claudecompact.ErrInvalidInstructions
	}
	var config claudecompact.Config
	if common.DecodeJsonStrict(request.Compaction, &config) != nil || config.Type != "summarize" || strings.TrimSpace(config.Instructions) == "" || len(config.Instructions) > claudecompact.MaxInstructionsCharacters {
		return nil, nil, claudecompact.ErrInvalidInstructions
	}
	copy := *request
	copy.Compaction = nil
	_, frozen, err := freezeContextSummaryCommonRequest(&copy, limit)
	if err != nil {
		return nil, nil, err
	}
	frozen.Compaction = append([]byte(nil), request.Compaction...)
	raw, err := common.Marshal(frozen)
	if err != nil || int64(len(raw)) > limit {
		return nil, nil, claudecompact.ErrInvalidInstructions
	}
	return raw, frozen, nil
}

// One independently reserved native invocation produces the signed block and,
// when its content validates, the ordinary portable lane. Local projection is
// not another paid invocation. Unknown sends retain their original ledger key.
func writeClientClaudeCycle(c *gin.Context, parent *relaycommon.RelayInfo, template *dto.OpenAIResponsesRequest, cycle contextcompact.ClientCycle, spec clientCommonWriteSpec) (result clientCommonWriteResult, failure error) {
	result.Cycle = cycle
	if c == nil || c.Request == nil || !clientHistoryClaudeNativeRoute(parent, template) || cycle.Validate() != nil ||
		spec.Scope.OwnerUserID != parent.UserId || spec.Scope.SessionID == "" || cycle.Scope.SessionSHA256 != model.PoolStageDigest([]byte(spec.Scope.SessionID)) ||
		cycle.Native.Status != "pending" && cycle.Native.Status != "unknown" || cycle.Common.Status == "ready" {
		return result, model.ErrClientHistoryInvocationInvalid
	}
	metadata := model.NewClientHistoryMetadataStore(model.DB, nil)
	invocations := model.NewClientHistoryInvocationStore(model.DB, nil)
	row, err := metadata.Read(c.Request.Context(), spec.Scope)
	if err != nil {
		return result, err
	}
	if row == nil || row.Revoked || row.Epoch != cycle.Scope.Epoch {
		return result, model.ErrClientHistoryMetadataConflict
	}
	plan, err := contextcompact.BuildClientCommonPlan(cycle, spec.PromptBytes)
	if err != nil {
		return result, err
	}
	sources := plan.Sources()
	if len(sources) == 0 {
		return result, contextcompact.ErrClientCommonNoReduction
	}
	refs := make([]string, 0, len(sources))
	for _, source := range sources {
		refs = append(refs, source.Ref)
	}
	config, err := claudecompact.NewV2Config(refs)
	if err != nil {
		return result, err
	}
	promptContext := c.Copy()
	clearPrivateHistoryContext(promptContext)
	delete(promptContext.Keys, contextSummaryV2TextPlanKey)
	delete(promptContext.Keys, contextSummaryV2TextBudgetKey)
	payload, err := clientCommonSummaryPayload(promptContext, template, plan)
	if err != nil {
		return result, err
	}
	payload.request.Compaction, err = common.Marshal(config)
	if err != nil {
		return result, err
	}
	payload.wire, err = common.Marshal(&payload.request)
	if err != nil || int64(len(payload.wire)) > spec.DispatchMaxBytes {
		return result, model.ErrClientHistoryInvocationInvalid
	}
	key := model.ClientHistoryInvocationKey{Branch: cycle.Scope.Branch, Epoch: cycle.Scope.Epoch,
		CycleID: cycle.ID, Lane: model.ClientHistoryLaneNative, SourceSHA: cycle.SourceSHA256,
		PlannedRequestSHA: model.PoolStageDigest(payload.wire), RouteIdentitySHA: spec.RouteIdentitySHA}
	claim, owned, err := invocations.Reserve(c.Request.Context(), spec.Scope, key, time.Now().Add(3*time.Minute))
	result.Invocation = claim
	if err != nil {
		return result, err
	}
	if !owned {
		return result, model.ErrClientHistoryInvocationConflict
	}
	result.OwnInvocation = true
	round, apiErr := RunContextSummaryCommonPaidRound(c, parent, &payload.request, ContextSummaryCommonPaidRoundSpec{
		RequestID: claim.RequestID, DispatchMaxBytes: spec.DispatchMaxBytes, ClaudeNative: true,
		PoolNative: clientPoolNativeSpec(spec.Scope.OwnerUserID, spec.Scope.SessionID, claim.RequestID, cycle),
		BeforeDispatch: func(ctx context.Context, digest string) error {
			row, markErr := invocations.MarkDispatched(ctx, spec.Scope, key, claim.Fence, digest)
			if markErr == nil {
				result.Invocation = row
			}
			return markErr
		},
	})
	defer func() {
		if failure == nil || !round.Attempted && !round.Dispatched {
			return
		}
		code := "context_client_claude_native_failed"
		if result.Cycle.Native.Status == "ready" {
			code = "context_client_claude_common_projection_failed"
		}
		observed := result.Invocation
		if observed == nil {
			observed = claim
		}
		if archiveErr := recordClientCommonFailure(c, parent, cycle, spec, observed, payload.wire, round, round.Text, []string{code}); archiveErr != nil {
			_ = recordContextSummaryDiagnosticFailure(c, parent.RequestId, "context_client_claude", archiveErr)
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
		failure = errors.Join(errors.New("context_client_claude_round_failed"), apiErr)
		observation.ErrorCode = "context_client_claude_round_failed"
		if round.Attempted && (!round.Dispatched || round.Usage == nil || !round.BillingConfirmed) {
			observation.State = model.ClientHistoryInvocationUnknown
		}
	} else {
		var response serverweb.Object
		failure = common.DecodeJsonStrict(round.RawResponse, &response)
		var block *claudecompact.Block
		if failure == nil {
			block, failure = completedClaudeCompaction(response)
		}
		actualModel := ""
		bound := false
		if round.Info != nil && round.Info.ChannelMeta != nil {
			actualModel = round.Info.UpstreamModelName
			bound = round.Info.RequestId == claim.RequestID && round.Info.UserId == parent.UserId && round.Producer.Kind == "newapi_route"
		}
		if round.Producer.Kind == "signed_pool_receipt" {
			bound = round.Producer.RequestID == claim.RequestID
			actualModel = round.Producer.UpstreamModel
			if actualModel == "" {
				actualModel = round.Producer.ActualModel
			}
		}
		if !bound || !strings.HasPrefix(strings.ToLower(actualModel), "claude-") || round.Producer.ProviderID == "" {
			failure = claudecompact.ErrInvalidResponse
		}
		if failure == nil {
			var nativeBlock contextcompact.Object
			failure = common.DecodeJsonStrict(block.RawJSON(), &nativeBlock)
			candidate, projectionErr := claudecompact.ProjectV2(block, refs, contextsummary.DefaultMaxBytes)
			nativeItems := append([]contextcompact.Object{nativeBlock}, cycle.Common.Items...)
			var commonItems []contextcompact.Object
			if projectionErr == nil {
				commonItems, projectionErr = plan.Finish(cycle, candidate)
			}
			if projectionErr == nil {
				projected, nativeErr := plan.ClaudeHistory(cycle, nativeBlock, candidate)
				projectionErr = nativeErr
				if nativeErr == nil {
					nativeItems = projected
				}
			}
			if failure == nil {
				result.Cycle, failure = cycle.WithResult(true, contextcompact.ClientCycleResult{
					CycleID: cycle.ID, SourceSHA256: cycle.SourceSHA256, DeliverySHA256: result.Invocation.DeliverySHA,
					SourceQuality: spec.SourceQuality, Model: actualModel, Provider: round.Producer.ProviderID, Items: nativeItems,
				})
			}
			if failure == nil && round.PoolNative != nil {
				result.Cycle, failure = bindClientClaudePoolNative(result.Cycle, claim.RequestID, result.Invocation.DeliverySHA, actualModel, round.RawResponse, *round.PoolNative)
			}
			if failure == nil && projectionErr == nil {
				result.Cycle, failure = result.Cycle.WithResult(false, contextcompact.ClientCycleResult{
					CycleID: cycle.ID, SourceSHA256: cycle.SourceSHA256, DeliverySHA256: result.Invocation.DeliverySHA,
					SourceQuality: spec.SourceQuality, Model: actualModel, Provider: round.Producer.ProviderID, Items: commonItems,
				})
			}
			if failure == nil {
				observation.State, observation.OutputSHA = model.ClientHistoryInvocationSucceeded, result.Cycle.Native.OutputSHA256
				failure = projectionErr // Retain native even if common projection fails.
			}
		}
		if observation.State != model.ClientHistoryInvocationSucceeded {
			observation.ErrorCode = "context_client_claude_candidate_rejected"
			result.Cycle = cycle
		}
	}
	if observation.State != model.ClientHistoryInvocationUnknown && observation.OutputSHA == "" && len(round.RawResponse) > 0 {
		observation.OutputSHA = model.PoolStageDigest(round.RawResponse)
	}
	recordContext, cancel := context.WithTimeout(context.WithoutCancel(c.Request.Context()), 5*time.Second)
	defer cancel()
	completed, recordErr := invocations.Complete(recordContext, spec.Scope, key, claim.Fence, observation)
	if completed != nil {
		result.Invocation = completed
	}
	if recordErr != nil {
		result.Cycle = cycle
		return result, errors.Join(failure, recordErr)
	}
	if observation.State == model.ClientHistoryInvocationSucceeded {
		confirmed, publishErr := invocations.ReadForPublish(c.Request.Context(), spec.Scope, key)
		if publishErr != nil || confirmed == nil || confirmed.Result.OutputSHA != result.Cycle.Native.OutputSHA256 || confirmed.DeliverySHA != result.Cycle.Native.DeliverySHA256 {
			result.Cycle = cycle
			return result, errors.Join(publishErr, model.ErrClientHistoryInvocationConflict)
		}
		result.Available = true
	}
	return result, failure
}

// A pool provider name is provenance, not final credential compatibility.
// Only the already settled signed proof may bind this native result's domain.
func bindClientClaudePoolNative(cycle contextcompact.ClientCycle, requestID, deliverySHA, actualModel string, raw []byte, proof service.ClientHistoryPoolNativeEvidence) (contextcompact.ClientCycle, error) {
	if proof.RequestID != requestID || proof.IngressSHA != deliverySHA || proof.OutputSHA != model.PoolStageDigest(raw) || proof.Model != actualModel {
		return cycle, contextcompact.ErrClientNativeProtocol
	}
	return cycle.WithNativeDomain(proof.IngressSHA, cycle.Native.OutputSHA256, proof.Domain)
}
