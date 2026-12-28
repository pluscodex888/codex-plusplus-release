package relay

import (
	"context"
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/contextcompact"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
)

type clientNativeRebindWriteSpec struct {
	Scope            model.ContextSummaryScope
	RouteIdentitySHA string
	Route            contextcompact.ClientNativeRoute
	DispatchMaxBytes int64
}

type clientNativeRebindWriteResult struct {
	Slot          contextcompact.ClientNativeRebind
	Invocation    *model.ClientHistoryInvocation
	Available     bool
	OwnInvocation bool
}

var errClientNativeRebindUnsupported = errors.New("context_client_native_rebind_target_unsupported")

// writeClientNativeRebind buys at most the one durable derivative lane of this
// existing cycle. It never changes the original Native/Accepted/common result,
// sends the ordinary parent, or publishes HTTP. The host carries its returned
// slot with the admitted view, including every current prefix/suffix item.
// Pool delegates the required-domain check through a signed offer. The original
// paid receipt and the final executor's independent attestation must both join
// before a derived result can be returned for publication.
func writeClientNativeRebind(c *gin.Context, parent *relaycommon.RelayInfo, template *dto.OpenAIResponsesRequest,
	cycle contextcompact.ClientCycle, slot contextcompact.ClientNativeRebind, spec clientNativeRebindWriteSpec) (clientNativeRebindWriteResult, error) {
	return writeClientNativeRebindUsing(c, parent, template, cycle, slot, spec, clientNativeWriterDependencies{
		metadata: model.NewClientHistoryMetadataStore(model.DB, nil), invocations: model.NewClientHistoryInvocationStore(model.DB, nil),
		now: time.Now, round: RunContextSummaryNativeDualRound,
	})
}

func writeClientNativeRebindUsing(c *gin.Context, parent *relaycommon.RelayInfo, template *dto.OpenAIResponsesRequest,
	cycle contextcompact.ClientCycle, slot contextcompact.ClientNativeRebind, spec clientNativeRebindWriteSpec,
	deps clientNativeWriterDependencies) (result clientNativeRebindWriteResult, failure error) {
	result.Slot = slot
	if c == nil || c.Request == nil || parent == nil || parent.ChannelMeta == nil || template == nil || template.Model == "" ||
		deps.metadata == nil || deps.invocations == nil || deps.now == nil || deps.round == nil ||
		cycle.Validate() != nil || slot.ValidateFor(cycle) != nil || slot.Status != "intent" ||
		spec.Scope.OwnerUserID <= 0 || spec.Scope.OwnerUserID != parent.UserId || spec.Scope.SessionID == "" ||
		cycle.Scope.SessionSHA256 != model.PoolStageDigest([]byte(spec.Scope.SessionID)) || cycle.Common.Status != "ready" ||
		!spec.Route.GPT || !spec.Route.Standalone || spec.Route.Inline || spec.Route.Model == "" ||
		spec.DispatchMaxBytes <= 0 || spec.DispatchMaxBytes > clientHistoryInputMaxBytes {
		return result, model.ErrClientHistoryInvocationInvalid
	}
	if !operation_setting.IsGPTNativeDualEnabled() {
		return result, errClientNativeRebindUnsupported
	}
	pooled := parent.PoolRoutingActive || service.IsPoolStageCandidate(parent) || service.IsPoolStageRelay(parent)
	var poolSpec *service.ClientHistoryPoolNativeSpec
	plannedRoute := spec.Route
	if pooled {
		poolSpec = clientPoolNativeSpec(spec.Scope.OwnerUserID, spec.Scope.SessionID, "native-rebind-preflight", cycle)
		if poolSpec == nil {
			return result, errClientNativeRebindUnsupported
		}
		poolSpec.RequireDomain = slot.Observation.NativeDomain
		if plannedRoute.Provider == "" {
			plannedRoute.Provider = "configured_pool_pending_receipt"
		}
	} else if plannedRoute.Provider == "" {
		return result, model.ErrClientHistoryInvocationInvalid
	}
	// The intent must be the authenticated carried slot, not a second arbitrary
	// observation supplied alongside an unrelated cycle.
	carriedSlot, err := common.Marshal(cycle.NativeRebind)
	intent, intentErr := common.Marshal(slot)
	if err != nil || intentErr != nil || string(carriedSlot) != string(intent) {
		return result, contextcompact.ErrClientCycleConflict
	}
	authority, err := deps.metadata.Read(c.Request.Context(), spec.Scope)
	if err != nil {
		return result, err
	}
	if authority == nil || authority.Revoked || authority.Epoch != cycle.Scope.Epoch {
		return result, model.ErrClientHistoryMetadataConflict
	}
	keyBytes, err := model.LoadContextCompactionKey(c.Request.Context())
	if err != nil {
		return result, err
	}
	material, err := common.Marshal(cycle.Common.Items)
	if err != nil || model.PoolStageDigest(material) != slot.MaterialSHA256 {
		return result, contextcompact.ErrClientCycleConflict
	}
	request := &dto.OpenAIResponsesRequest{Model: template.Model, Input: material, Instructions: append([]byte(nil), template.Instructions...)}
	planned, err := common.Marshal(&dto.OpenAIResponsesCompactionRequest{Model: request.Model, Input: request.Input, Instructions: request.Instructions})
	if err != nil || int64(len(planned)) > spec.DispatchMaxBytes {
		return result, model.ErrClientHistoryInvocationInvalid
	}
	plannedSHA := model.PoolStageDigest(planned)
	// Validate the canonical standalone contract before spending a claim.
	if _, _, err = contextcompact.PrepareClientNativeRebindCapture(cycle, slot, contextcompact.ClientNativeRequest{
		Standalone: true, Input: cycle.Common.Items}, plannedRoute, "native-rebind-preflight", plannedSHA); err != nil {
		return result, err
	}
	invocationKey := model.ClientHistoryInvocationKey{Branch: cycle.Scope.Branch, Epoch: cycle.Scope.Epoch,
		CycleID: cycle.ID, Lane: model.ClientHistoryLaneNativeRebind, SourceSHA: cycle.SourceSHA256,
		PlannedRequestSHA: plannedSHA, RouteIdentitySHA: spec.RouteIdentitySHA}
	claim, owned, err := deps.invocations.Reserve(c.Request.Context(), spec.Scope, invocationKey, deps.now().Add(3*time.Minute))
	result.Invocation = claim
	if err != nil {
		return result, err
	}
	if !owned {
		return result, model.ErrClientHistoryInvocationConflict
	}
	result.OwnInvocation = true
	capture, reserved, err := contextcompact.PrepareClientNativeRebindCapture(cycle, slot, contextcompact.ClientNativeRequest{
		Standalone: true, Input: cycle.Common.Items}, plannedRoute, claim.RequestID, plannedSHA)
	if err != nil {
		recordContext, cancel := context.WithTimeout(context.WithoutCancel(c.Request.Context()), 5*time.Second)
		defer cancel()
		_, recordErr := deps.invocations.Complete(recordContext, spec.Scope, invocationKey, claim.Fence,
			model.ClientHistoryInvocationResult{State: model.ClientHistoryInvocationFailed, ErrorCode: "native_rebind_prepare_failed"})
		return result, errors.Join(err, recordErr)
	}
	result.Slot = reserved
	var observed *service.ClientHistoryNativeEvidence
	var delegated *service.ClientHistoryPoolNativeDispatchEvidence
	markStarted, marked, guardRejected := false, false, false
	credentials := &service.ClientHistoryNativeCredentialSpec{OwnerID: spec.Scope.OwnerUserID, RequestID: claim.RequestID,
		SessionSHA256: cycle.Scope.SessionSHA256, Branch: cycle.Scope.Branch, Epoch: cycle.Scope.Epoch, Key: keyBytes, MaxBytes: spec.DispatchMaxBytes,
		Observe: func(evidence service.ClientHistoryNativeEvidence, raw []byte) {
			observed = nil
			var body struct {
				Model string `json:"model"`
			}
			if evidence.RequestID != claim.RequestID || evidence.DeliverySHA != model.PoolStageDigest(raw) ||
				common.Unmarshal(raw, &body) != nil || body.Model != spec.Route.Model ||
				len(projectClientNativeWindow(c, parent, raw, cycle.Common.Items, cycle.Common.Items)) == 0 {
				return
			}
			copy := evidence
			observed = &copy
		},
	}
	var poolObserver func(service.ClientHistoryPoolNativeDispatchEvidence)
	if pooled {
		credentials = nil // The local gateway credential is never the final model account.
		poolSpec.RequestID = claim.RequestID
		poolObserver = func(proof service.ClientHistoryPoolNativeDispatchEvidence) {
			delegated = nil
			if proof.RequestID != claim.RequestID || proof.RequireDomain != slot.Observation.NativeDomain {
				return
			}
			copy := proof
			delegated = &copy
		}
	}
	round, apiErr := deps.round(c, parent, request, ContextSummaryNativeDualRoundSpec{
		RequestID: claim.RequestID, SourceQuality: "summary_only", DispatchMaxBytes: spec.DispatchMaxBytes, NativeCredentials: credentials,
		PoolNative: poolSpec, PoolDispatchObserver: poolObserver,
		BeforeDispatch: func(ctx context.Context, deliverySHA string) error {
			if !operation_setting.IsGPTNativeDualEnabled() {
				guardRejected = !markStarted
				return contextcompact.ErrClientCycleConflict
			}
			var next contextcompact.ClientNativeRebind
			var err error
			if pooled {
				if delegated == nil || delegated.RequestID != claim.RequestID || delegated.IngressSHA256 != deliverySHA ||
					delegated.RequireDomain != slot.Observation.NativeDomain {
					guardRejected = !markStarted
					return contextcompact.ErrClientCycleConflict
				}
				next, err = capture.MarkDelegatedDispatch(cycle, result.Slot, contextcompact.ClientNativeRebindDelegatedDispatch{
					RequestID: delegated.RequestID, IngressSHA256: delegated.IngressSHA256, OfferSHA256: delegated.OfferSHA256, RequiredDomain: delegated.RequireDomain,
				})
			} else {
				if observed == nil || observed.RequestID != claim.RequestID || observed.DeliverySHA != deliverySHA || observed.Domain != slot.Observation.NativeDomain {
					guardRejected = !markStarted
					return contextcompact.ErrClientCycleConflict
				}
				next, err = capture.MarkDispatched(cycle, result.Slot, deliverySHA, observed.Domain)
			}
			if err != nil {
				guardRejected = !markStarted
				return err
			}
			result.Slot = next
			markStarted = true
			row, err := deps.invocations.MarkDispatched(ctx, spec.Scope, invocationKey, claim.Fence, deliverySHA)
			if err == nil {
				result.Invocation, marked = row, true
			}
			return err
		},
	})
	recordContext, cancel := context.WithTimeout(context.WithoutCancel(c.Request.Context()), 5*time.Second)
	defer cancel()
	observation := model.ClientHistoryInvocationResult{State: model.ClientHistoryInvocationFailed, ErrorCode: "native_rebind_round_failed"}
	if marked && round.Usage != nil {
		observation.UsageKnown = true
		observation.InputTokens, observation.OutputTokens = int64(round.Usage.PromptTokens), int64(round.Usage.CompletionTokens)
		observation.CacheReadTokens = int64(round.Usage.PromptTokensDetails.CachedTokens)
		observation.ReasoningTokens = int64(round.Usage.CompletionTokenDetails.ReasoningTokens)
	}
	if apiErr != nil || !marked || !round.Dispatched || !round.BillingConfirmed || round.Usage == nil {
		failure = errors.New("context_client_native_rebind_round_failed")
		if markStarted && !guardRejected && (!marked || !round.Dispatched || !round.BillingConfirmed || round.Usage == nil) {
			observation.State = model.ClientHistoryInvocationUnknown
		}
	} else {
		var actualInput []contextcompact.Object
		inputErr := common.DecodeJsonStrict(round.Input, &actualInput)
		inputRaw, marshalErr := common.Marshal(actualInput)
		evidence := round.NativeCredentials
		if round.Info == nil || round.Info.ChannelMeta == nil || round.Info.RequestId != claim.RequestID || round.Info.UserId != parent.UserId ||
			round.SourceQuality != "summary_only" || inputErr != nil || marshalErr != nil || model.PoolStageDigest(inputRaw) != slot.MaterialSHA256 {
			failure = contextcompact.ErrClientNativeProtocol
		} else if pooled {
			proof := round.PoolNative
			actualModel := round.Producer.UpstreamModel
			if actualModel == "" {
				actualModel = round.Producer.ActualModel
			}
			var offered []contextcompact.Object
			if proof == nil || delegated == nil || evidence != nil || round.Producer.Kind != "signed_pool_receipt" ||
				round.Producer.RequestID != claim.RequestID || round.Producer.ProviderID == "" || actualModel == "" ||
				proof.RequestID != claim.RequestID || proof.IngressSHA != result.Invocation.DeliverySHA || proof.IngressSHA != delegated.IngressSHA256 ||
				proof.OfferSHA != delegated.OfferSHA256 || proof.Domain != slot.Observation.NativeDomain || proof.Model != actualModel ||
				proof.OutputSHA != model.PoolStageDigest(round.RawResponse) || proof.Selected != "common" || len(proof.ContextManagement) != 0 ||
				common.DecodeJsonStrict(proof.Input, &offered) != nil {
				failure = contextcompact.ErrClientNativeProtocol
			} else {
				offeredBody, bodyErr := common.Marshal(struct {
					Input []contextcompact.Object `json:"input"`
				}{offered})
				if bodyErr != nil || len(projectClientNativeWindow(c, parent, offeredBody, cycle.Common.Items, cycle.Common.Items)) == 0 {
					failure = contextcompact.ErrClientNativeProtocol
				} else {
					result.Slot, failure = capture.CompleteDelegated(cycle, result.Slot, round.RawResponse, contextcompact.ClientNativeRebindDelegatedReceipt{
						RequestID: proof.RequestID, IngressSHA256: proof.IngressSHA, PhysicalSHA256: proof.PhysicalSHA, OfferSHA256: proof.OfferSHA,
						ActualDomain: proof.Domain, ResponseSHA256: proof.OutputSHA, Model: actualModel, Provider: round.Producer.ProviderID,
					})
				}
			}
		} else if round.PoolNative != nil || round.Producer.Kind != "newapi_route" || round.Info.UpstreamModelName != spec.Route.Model ||
			round.Producer.ProviderID != spec.Route.Provider ||
			evidence == nil || observed == nil || *evidence != *observed || evidence.RequestID != claim.RequestID ||
			evidence.DeliverySHA != result.Invocation.DeliverySHA || evidence.Domain != slot.Observation.NativeDomain {
			failure = contextcompact.ErrClientNativeProtocol
		} else {
			result.Slot, failure = capture.Complete(cycle, result.Slot, round.RawResponse, contextcompact.ClientNativeRebindSettlement{
				RequestID: claim.RequestID, DeliverySHA256: result.Invocation.DeliverySHA, NativeDomain: evidence.Domain,
				ResponseSHA256: model.PoolStageDigest(round.RawResponse),
			})
		}
		if failure == nil {
			observation.State, observation.ErrorCode, observation.OutputSHA = model.ClientHistoryInvocationSucceeded, "", result.Slot.Result.Native.OutputSHA256
		}
	}
	if failure != nil {
		if failed, err := result.Slot.WithFailure(cycle, observation.State == model.ClientHistoryInvocationUnknown); err == nil {
			result.Slot = failed
		}
		if marked && observation.State != model.ClientHistoryInvocationUnknown && len(round.RawResponse) > 0 {
			observation.OutputSHA = model.PoolStageDigest(round.RawResponse)
		}
	}
	row, recordErr := deps.invocations.Complete(recordContext, spec.Scope, invocationKey, claim.Fence, observation)
	if recordErr != nil {
		// A lost database acknowledgement cannot publish ready or grant a retry.
		if markStarted {
			result.Slot.Status, result.Slot.Result = "unknown", nil
		}
		return result, errors.Join(failure, recordErr)
	}
	result.Invocation = row
	if failure != nil {
		return result, failure
	}
	confirmed, err := deps.invocations.ReadForPublish(c.Request.Context(), spec.Scope, invocationKey)
	if err != nil || confirmed == nil || confirmed.Result.OutputSHA != result.Slot.Result.Native.OutputSHA256 || confirmed.DeliverySHA != result.Slot.Invocation.DeliverySHA256 {
		// The host may still carry a failure state beside the ordinary response.
		// Do not expose a ready slot after the final publication proof failed.
		result.Slot.Status, result.Slot.Result = "unknown", nil
		if err == nil {
			err = model.ErrClientHistoryInvocationConflict
		}
		return result, err
	}
	result.Available = true
	return result, nil
}
