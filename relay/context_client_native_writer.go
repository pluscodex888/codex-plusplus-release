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
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

// This is private caller state, never a client-provided capability. Route comes
// from the authenticated configured target; NativeCompatible additionally
// requires the selector's existing credential/coverage proof for older opaque
// material. A model-name prefix, channel number or successful response is not
// such a proof. ReadableSource is the source frozen before either lane runs.
type clientNativeWriteSpec struct {
	Scope                          model.ContextSummaryScope
	RouteIdentitySHA               string
	Route                          contextcompact.ClientNativeRoute
	ReadableSource, NativeMaterial []contextcompact.Object
	SourceQuality                  string
	NativeCompatible               bool
	DispatchMaxBytes               int64
}

type clientNativeWriteResult struct {
	Cycle             contextcompact.ClientCycle
	Invocation        *model.ClientHistoryInvocation
	Available, Reused bool
	OwnInvocation     bool                   // distinguishes old claims from a conflict after this request dispatched
	CommonHandoff     *relaycommon.RelayInfo // private parent bound to the settled destination
}

type clientNativeWriterDependencies struct {
	metadata    *model.ClientHistoryMetadataStore
	invocations *model.ClientHistoryInvocationStore
	now         func() time.Time
	round       func(*gin.Context, *relaycommon.RelayInfo, *dto.OpenAIResponsesRequest, ContextSummaryNativeDualRoundSpec) (ContextSummaryNativeDualRoundResult, *types.NewAPIError)
}

// writeClientNativeCycle creates one standalone native derivative of a frozen
// client cycle. It keeps the entire canonical output and the common lane. Its
// error is an optional-lane outcome, not permission to interrupt the task or
// resend an uncertain request. It never writes client HTTP or settles parent
// billing, and it has no server-history body reader.
func writeClientNativeCycle(c *gin.Context, parent *relaycommon.RelayInfo, template *dto.OpenAIResponsesRequest, cycle contextcompact.ClientCycle, spec clientNativeWriteSpec) (clientNativeWriteResult, error) {
	return writeClientNativeCycleUsing(c, parent, template, cycle, spec, clientNativeWriterDependencies{
		metadata:    model.NewClientHistoryMetadataStore(model.DB, nil),
		invocations: model.NewClientHistoryInvocationStore(model.DB, nil), now: time.Now,
		round: RunContextSummaryNativeDualRound,
	})
}

func writeClientNativeCycleUsing(c *gin.Context, parent *relaycommon.RelayInfo, template *dto.OpenAIResponsesRequest, cycle contextcompact.ClientCycle, spec clientNativeWriteSpec, deps clientNativeWriterDependencies) (result clientNativeWriteResult, failure error) {
	result.Cycle = cycle
	validQuality := spec.SourceQuality == "full_source" || spec.SourceQuality == "summary_only" || spec.SourceQuality == "mixed" || spec.SourceQuality == "native_plus_delta"
	if c == nil || c.Request == nil || parent == nil || template == nil || template.Model == "" ||
		deps.metadata == nil || deps.invocations == nil || deps.now == nil || deps.round == nil ||
		cycle.Validate() != nil || spec.Scope.OwnerUserID <= 0 || spec.Scope.OwnerUserID != parent.UserId || spec.Scope.SessionID == "" ||
		cycle.Scope.SessionSHA256 != model.PoolStageDigest([]byte(spec.Scope.SessionID)) || !validQuality ||
		spec.SourceQuality == "native_plus_delta" && !spec.NativeCompatible || spec.DispatchMaxBytes <= 0 || spec.DispatchMaxBytes > 64<<20 {
		return result, model.ErrClientHistoryInvocationInvalid
	}
	metadata, err := deps.metadata.Read(c.Request.Context(), spec.Scope)
	if err != nil {
		return result, err
	}
	if metadata == nil || metadata.Revoked || metadata.Epoch != cycle.Scope.Epoch {
		return result, model.ErrClientHistoryMetadataConflict
	}
	readableRaw, err := common.Marshal(spec.ReadableSource)
	if err != nil {
		return result, err
	}
	var readable []contextcompact.Object
	if common.DecodeJsonStrict(readableRaw, &readable) != nil {
		return result, contextcompact.ErrClientCycleConflict
	}
	readableRaw, err = common.Marshal(readable)
	summaryOnly := spec.SourceQuality == "summary_only" && cycle.Common.Status == "ready" && !spec.NativeCompatible
	expectedSource := cycle.SourceSHA256
	if summaryOnly {
		expectedSource = cycle.Common.OutputSHA256
	}
	if err != nil || model.PoolStageDigest(readableRaw) != expectedSource {
		return result, contextcompact.ErrClientCycleConflict
	}
	materialRaw, err := common.Marshal(spec.NativeMaterial)
	if err != nil {
		return result, err
	}
	var material []contextcompact.Object
	if common.DecodeJsonStrict(materialRaw, &material) != nil {
		return result, contextcompact.ErrClientCycleConflict
	}
	// Bind the caller's authenticated source before projecting attachment
	// payloads. The projection is deliberately a different wire view: it
	// preserves existing image/JPEG bytes and omits video/file bytes with legal
	// reference/text parts in the native compaction request,
	// while leaving the signed client cycle and its complete packet unchanged.
	sourceMaterialRaw, err := common.Marshal(material)
	if err != nil || (!spec.NativeCompatible && model.PoolStageDigest(sourceMaterialRaw) != expectedSource) {
		return result, contextcompact.ErrClientCycleConflict
	}
	material, err = contextcompact.ProjectCompactionInput(material)
	if err != nil {
		return result, contextcompact.ErrClientNativeProtocol
	}
	materialRaw, err = common.Marshal(material)
	if err != nil {
		return result, err
	}
	// A configured pool can leave its physical provider unresolved until its
	// signed terminal receipt. This descriptor is only a preflight validator;
	// it is never attached to output. Adoption below uses the verified producer.
	preflightRoute := spec.Route
	if preflightRoute.Provider == "" {
		preflightRoute.Provider = "configured_route_pending_receipt"
	}
	prepareCapture := func(route contextcompact.ClientNativeRoute) (*contextcompact.ClientNativeCapture, error) {
		request := contextcompact.ClientNativeRequest{Standalone: true, Input: material}
		if summaryOnly {
			return contextcompact.PrepareClientNativeSummaryCapture(cycle, request, route)
		}
		return contextcompact.PrepareClientNativeCapture(request, route, readable)
	}
	capture, err := prepareCapture(preflightRoute)
	if err != nil || capture == nil {
		return result, contextcompact.ErrClientNativeProtocol
	}
	if cycle.Native.Status == "ready" {
		// A ready packet proves its body, not opaque credential compatibility.
		if !spec.NativeCompatible || cycle.Native.Model != spec.Route.Model || cycle.Native.Provider != spec.Route.Provider {
			return result, contextcompact.ErrClientCycleConflict
		}
		result.Available, result.Reused = true, true
		return result, nil
	}
	if cycle.Native.Status != "pending" && cycle.Native.Status != "unknown" {
		return result, contextcompact.ErrClientCycleConflict
	}
	// Fresh standalone input is the whole selected client window, independent
	// of server response IDs, tools, streaming options or outer payload extras.
	request := &dto.OpenAIResponsesRequest{Model: template.Model, Input: materialRaw, Instructions: append([]byte(nil), template.Instructions...)}
	planned, err := common.Marshal(&dto.OpenAIResponsesCompactionRequest{Model: request.Model, Input: request.Input, Instructions: request.Instructions})
	if err != nil || int64(len(planned)) > spec.DispatchMaxBytes {
		return result, model.ErrClientHistoryInvocationInvalid
	}
	key := model.ClientHistoryInvocationKey{Branch: cycle.Scope.Branch, Epoch: cycle.Scope.Epoch,
		CycleID: cycle.ID, Lane: model.ClientHistoryLaneNative, SourceSHA: cycle.SourceSHA256,
		PlannedRequestSHA: model.PoolStageDigest(planned), RouteIdentitySHA: spec.RouteIdentitySHA}
	claim, owned, err := deps.invocations.Reserve(c.Request.Context(), spec.Scope, key, deps.now().Add(3*time.Minute))
	result.Invocation = claim
	if err != nil {
		return result, err
	}
	if !owned {
		claim, owned, err = deps.invocations.ReserveNativeRecovery(c.Request.Context(), spec.Scope, key, deps.now().Add(3*time.Minute))
		result.Invocation = claim
		if err != nil || !owned {
			return result, errors.Join(model.ErrClientHistoryInvocationConflict, err)
		}
		key = claim.ClientHistoryInvocationKey
	}
	result.OwnInvocation = true
	var credentials *service.ClientHistoryNativeCredentialSpec
	if encryptionKey, keyErr := model.LoadContextCompactionKey(c.Request.Context()); keyErr == nil {
		credentials = &service.ClientHistoryNativeCredentialSpec{
			OwnerID: spec.Scope.OwnerUserID, SessionSHA256: cycle.Scope.SessionSHA256,
			Branch: cycle.Scope.Branch, Epoch: cycle.Scope.Epoch, Key: encryptionKey, MaxBytes: spec.DispatchMaxBytes,
		}
	}
	round, apiErr := deps.round(c, parent, request, ContextSummaryNativeDualRoundSpec{
		RequestID: claim.RequestID, SourceQuality: spec.SourceQuality, DispatchMaxBytes: spec.DispatchMaxBytes,
		NativeCredentials: credentials,
		PoolNative:        clientPoolNativeSpec(spec.Scope.OwnerUserID, spec.Scope.SessionID, claim.RequestID, cycle),
		BeforeDispatch: func(ctx context.Context, digest string) error {
			row, markErr := deps.invocations.MarkDispatched(ctx, spec.Scope, key, claim.Fence, digest)
			if markErr == nil {
				result.Invocation = row
			}
			return markErr
		},
	})
	recordContext, cancel := context.WithTimeout(context.WithoutCancel(c.Request.Context()), 5*time.Second)
	defer cancel()
	observation := model.ClientHistoryInvocationResult{State: model.ClientHistoryInvocationFailed}
	if round.Usage != nil {
		observation.UsageKnown = true
		observation.InputTokens, observation.OutputTokens = int64(round.Usage.PromptTokens), int64(round.Usage.CompletionTokens)
		observation.CacheReadTokens = int64(round.Usage.PromptTokensDetails.CachedTokens)
		observation.ReasoningTokens = int64(round.Usage.CompletionTokenDetails.ReasoningTokens)
	}
	if apiErr != nil || !round.Dispatched || !round.BillingConfirmed {
		if apiErr != nil && apiErr.GetErrorCode() == "context_compaction_common_required" && round.Info != nil {
			result.CommonHandoff, _ = service.PoolCommonSummaryHandoff(round.Info)
		}
		// Preserve the provider's typed status/code for the native business
		// path while retaining our durable lane's diagnostic classification.
		failure = errors.Join(errors.New("context_client_native_round_failed"), apiErr)
		observation.ErrorCode = "context_client_native_round_failed"
		if round.Attempted && (!round.Dispatched || round.Usage == nil || !round.BillingConfirmed) {
			observation.State = model.ClientHistoryInvocationUnknown
		}
	} else {
		actualModel := ""
		producerBound := false
		if round.Info != nil && round.Info.ChannelMeta != nil {
			actualModel = round.Info.UpstreamModelName
		}
		if round.Producer.Kind == "signed_pool_receipt" {
			producerBound = round.Producer.RequestID == claim.RequestID
			actualModel = round.Producer.UpstreamModel
			if actualModel == "" {
				actualModel = round.Producer.ActualModel
			}
		} else if round.Producer.Kind == "newapi_route" && round.Info != nil {
			producerBound = round.Info.RequestId == claim.RequestID && round.Info.UserId == parent.UserId
		}
		var actualInput []contextcompact.Object
		inputErr := common.DecodeJsonStrict(round.Input, &actualInput)
		actualInputRaw, marshalErr := common.Marshal(actualInput)
		// The configured plan is not the physical pool producer. Bind the newly
		// returned canonical window to this invocation's verified final producer;
		// this still does not grant compatibility with any older opaque window.
		if !producerBound || actualModel == "" || round.Producer.ProviderID == "" ||
			round.SourceQuality != spec.SourceQuality || inputErr != nil || marshalErr != nil ||
			model.PoolStageDigest(actualInputRaw) != model.PoolStageDigest(materialRaw) {
			failure = contextcompact.ErrClientNativeProtocol
		} else {
			actualRoute := spec.Route
			actualRoute.Model, actualRoute.Provider = actualModel, round.Producer.ProviderID
			capture, failure = prepareCapture(actualRoute)
			if failure == nil {
				result.Cycle, result.Available, failure = capture.CompleteCycle(cycle, round.RawResponse, result.Invocation.DeliverySHA, spec.SourceQuality)
			}
			if failure == nil && !result.Available {
				failure = contextcompact.ErrClientNativeProtocol
			}
			if failure == nil && round.NativeCredentials != nil {
				evidence := round.NativeCredentials
				if evidence.RequestID != claim.RequestID || evidence.DeliverySHA != result.Invocation.DeliverySHA {
					failure = contextcompact.ErrClientNativeProtocol
				} else {
					result.Cycle, failure = result.Cycle.WithNativeDomain(evidence.DeliverySHA, result.Cycle.Native.OutputSHA256, evidence.Domain)
				}
			}
			if failure == nil && round.PoolNative != nil {
				proof := round.PoolNative
				if proof.RequestID != claim.RequestID || proof.IngressSHA != result.Invocation.DeliverySHA || proof.OutputSHA != model.PoolStageDigest(round.RawResponse) || proof.Model != actualModel {
					failure = contextcompact.ErrClientNativeProtocol
				} else {
					result.Cycle, failure = result.Cycle.WithNativeDomain(proof.IngressSHA, result.Cycle.Native.OutputSHA256, proof.Domain)
				}
			}
		}
		if failure == nil {
			observation.State, observation.OutputSHA = model.ClientHistoryInvocationSucceeded, result.Cycle.Native.OutputSHA256
		} else {
			observation.ErrorCode = "context_client_native_candidate_rejected"
		}
	}
	if failure != nil {
		result.Cycle, result.Available = cycle, false
	}
	if observation.State != model.ClientHistoryInvocationUnknown && observation.OutputSHA == "" && len(round.RawResponse) > 0 {
		observation.OutputSHA = model.PoolStageDigest(round.RawResponse)
	}
	row, recordErr := deps.invocations.Complete(recordContext, spec.Scope, key, claim.Fence, observation)
	if recordErr != nil {
		result.Cycle, result.Available = cycle, false
		return result, errors.Join(failure, recordErr)
	}
	result.Invocation = row
	if failure != nil {
		return result, failure
	}
	confirmed, err := deps.invocations.ReadForPublish(c.Request.Context(), spec.Scope, key)
	if err != nil || confirmed == nil || confirmed.Result.OutputSHA != result.Cycle.Native.OutputSHA256 || confirmed.DeliverySHA != result.Cycle.Native.DeliverySHA256 {
		result.Cycle, result.Available = cycle, false
		if err == nil {
			err = model.ErrClientHistoryInvocationConflict
		}
		return result, err
	}
	result.Available = true
	return result, nil
}
