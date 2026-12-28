package relay

import (
	"bytes"
	"context"
	"errors"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/contextcompact"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
)

type clientBackfillSpec struct {
	Route            contextcompact.ClientNativeRoute
	RouteIdentitySHA string
	PromptBytes      int
	DispatchMaxBytes int64
}

type clientBackfillResult struct {
	Cycle            contextcompact.ClientCycle
	Packet           contextcompact.Object
	NativeInvocation *model.ClientHistoryInvocation
	CommonInvocation *model.ClientHistoryInvocation
	NativeOwned      bool
	CommonOwned      bool
	Available        bool
	SourceQuality    string
	Reason           string
}

type clientBackfillDependencies struct {
	native   func(*gin.Context, *relaycommon.RelayInfo, *dto.OpenAIResponsesRequest, contextcompact.ClientCycle, clientNativeWriteSpec) (clientNativeWriteResult, error)
	common   func(*gin.Context, *relaycommon.RelayInfo, *dto.OpenAIResponsesRequest, contextcompact.ClientCycle, clientCommonWriteSpec) (clientCommonWriteResult, error)
	metadata *model.ClientHistoryMetadataStore
	loadKey  func(context.Context) ([]byte, error)
}

// This optional pre-generation backfill never settles the ordinary parent,
// replaces its request, writes an answer or executes a client tool. The host
// continues that original ordinary request even when backfill is unavailable.
// Any returned error describes the optional work; a usable returned Packet may
// still be offered alongside the ordinary answer. Auth checks on the ordinary
// request remain mandatory at its existing final delivery boundary.
func prepareClientBackfill(c *gin.Context, info *relaycommon.RelayInfo, request *dto.OpenAIResponsesRequest, spec clientBackfillSpec) (clientBackfillResult, error) {
	return prepareClientBackfillUsing(c, info, request, spec, clientBackfillDependencies{
		native: writeClientNativeCycle, common: writeClientCommonCycle,
		metadata: model.NewClientHistoryMetadataStore(model.DB, nil), loadKey: model.LoadContextCompactionKey,
	})
}

func prepareClientBackfillUsing(c *gin.Context, info *relaycommon.RelayInfo, request *dto.OpenAIResponsesRequest, spec clientBackfillSpec, deps clientBackfillDependencies) (result clientBackfillResult, failure error) {
	result.Reason = "not_applicable"
	state := clientHistoryState(c)
	if state == nil || c == nil || c.Request == nil || info == nil || request == nil ||
		c.GetBool(contextCompactionPrivateRound) || c.GetBool(contextCompactionNativeRound) ||
		clientHistoryExplicitRequest(info.Request) || !spec.Route.GPT || !spec.Route.Standalone || !operation_setting.IsGPTNativeDualEnabled() {
		return result, nil
	}
	// In-band native compaction is the ordinary call itself. It needs its own
	// accepted-output boundary, never an additional standalone paid generation.
	if value := bytes.TrimSpace(request.ContextManagement); len(value) > 0 && !bytes.Equal(value, []byte("null")) && !bytes.Equal(value, []byte("[]")) {
		result.Reason = "inline_separate_path"
		return result, nil
	}
	if deps.native == nil || deps.common == nil || deps.metadata == nil || deps.loadKey == nil ||
		spec.PromptBytes <= 0 || spec.DispatchMaxBytes <= 0 || spec.DispatchMaxBytes > clientHistoryInputMaxBytes {
		return result, model.ErrClientHistoryInvocationInvalid
	}
	if _, err := admitClientHistoryInput(c, info.UserId, request.Input); err != nil {
		return result, err
	}
	// A carried packet by itself is a read/retry of the existing client
	// window. Do not buy a native child during an ordinary answer solely
	// because the GPT lane is marked not_requested; an explicit compact request
	// remains allowed to derive the native checkpoint from that packet.
	var inputItems []contextcompact.Object
	if common.DecodeJsonStrict(request.Input, &inputItems) != nil || len(inputItems) == 0 {
		return result, model.ErrClientHistoryInvocationInvalid
	}
	if info.RelayMode == relayconstant.RelayModeResponses && len(inputItems) == 1 && contextcompact.IsClientCycle(inputItems[0]) {
		result.Reason = "no_new_client_suffix"
		return result, nil
	}
	carried, hasPacket, err := state.view.CarriedCycle()
	if err != nil || !hasPacket {
		return result, err
	}
	result.Cycle = carried
	// Check before FreezeNext: an ordinary new user suffix is not a reason to
	// buy another native cache on every turn. A ready cache remains available
	// for final credential-compatible selection; a miss uses common history.
	// A ready native lane is sufficient only when the portable/common lane is
	// also ready. Native and common are independent receipts: if common is
	// pending/failed/unknown, a real model switch must still create the next
	// bounded cycle so the readable summary can be completed and joined. The
	// old early return left the native block usable while silently stranding
	// the common summary forever.
	if carried.Native.Status == "ready" && carried.Common.Status == "ready" {
		result.Reason = "native_already_ready"
		return result, nil
	}
	if carried.Native.Status == "unknown" || carried.Native.Status == "failed" {
		result.Reason = "native_attempt_observed"
		return result, nil
	}
	cycle, err := state.view.FreezeNext(true)
	if err != nil {
		return result, err
	}
	_, quality, err := state.view.NativeMaterial(false)
	if err != nil {
		return result, err
	}
	result.Cycle, result.SourceQuality = cycle, quality
	key, err := deps.loadKey(c.Request.Context())
	if err != nil {
		return result, err
	}
	frozen := cycle
	frozenPacket, err := sealClientHistoryPacket(info.UserId, key, frozen)
	if err != nil {
		result.Reason = "source_packet_capacity"
		return result, err
	}
	scope := model.ContextSummaryScope{OwnerUserID: state.ownerID, SessionID: state.sessionID}
	var shared clientCommonWriteResult
	var nativeErr, commonErr error
	// A common-only ordinary terminal carries source + its accepted tail under
	// the old cycle identity. It is not the original SourceSHA input expected by
	// the native writer. Complete its actual common plan first, then derive native
	// strictly from the resulting ready summary without inventing another cycle.
	// This is the only common-first case. For every ordinary pending cycle the
	// GPT native lane is the primary feature and must be attempted independently
	// of the optional universal-summary lane below.
	commonFirst := cycle.CommonTerminal != nil && cycle.Common.Status != "ready"
	if commonFirst && gptNativePrimaryEnabled() {
		// This older terminal changed the source identity. It cannot authorize
		// a native child until its common cycle is complete, and common work
		// must not hold up an ordinary GPT request. Keep its readable history;
		// a later explicit compact creates the next independently bound cycle.
		result.Reason = "common_terminal_sidecar_deferred"
		return result, nil
	}
	if commonFirst {
		if cycle.Common.Status == "pending" {
			shared, commonErr = deps.common(c, info, request, cycle, clientCommonWriteSpec{
				Scope: scope, RouteIdentitySHA: spec.RouteIdentitySHA, SourceQuality: quality,
				PromptBytes: spec.PromptBytes, DispatchMaxBytes: spec.DispatchMaxBytes,
			})
			cycle = shared.Cycle
			result.CommonInvocation, result.CommonOwned = shared.Invocation, shared.OwnInvocation
		} else {
			// Failed/unknown client state cannot reset its durable common claim.
			// Keep the readable packet and ordinary task; do not dispatch native.
			commonErr = model.ErrClientHistoryInvocationConflict
		}
	}
	if commonFirst && commonErr == nil && cycle.Common.Status == "ready" {
		// The terminal path above intentionally gates native derivation on a
		// usable common result because its source identity changed.
		quality, result.SourceQuality = "summary_only", "summary_only"
		native, nativeFailure := deps.native(c, info, request, cycle, clientNativeWriteSpec{
			Scope: scope, RouteIdentitySHA: spec.RouteIdentitySHA, Route: spec.Route,
			ReadableSource: cycle.Common.Items, NativeMaterial: cycle.Common.Items,
			SourceQuality: quality, NativeCompatible: false, DispatchMaxBytes: spec.DispatchMaxBytes,
		})
		nativeErr, cycle = nativeFailure, native.Cycle
		result.NativeInvocation, result.NativeOwned = native.Invocation, native.OwnInvocation
		if nativeErr != nil && cycle.Native.Status != "ready" && cycle.Native.Status != "not_requested" {
			unknown := cycle.Native.Status == "unknown" || native.Invocation != nil &&
				(native.Invocation.State == model.ClientHistoryInvocationUnknown || native.Invocation.State == model.ClientHistoryInvocationDispatched)
			cycle, err = cycle.WithFailure(true, unknown)
			if err != nil {
				return result, errors.Join(nativeErr, commonErr, err)
			}
		}
	}
	if !commonFirst && cycle.Native.Status != "ready" && cycle.Native.Status != "not_requested" {
		// GPT native compression is the main path. A failure/unknown result is
		// recorded in its own lane, but never prevents the common sidecar or the
		// user's ordinary request from continuing with readable history.
		native, nativeFailure := deps.native(c, info, request, cycle, clientNativeWriteSpec{
			Scope: scope, RouteIdentitySHA: spec.RouteIdentitySHA, Route: spec.Route,
			ReadableSource: cycle.Common.Items, NativeMaterial: cycle.Common.Items,
			SourceQuality: quality, NativeCompatible: false, DispatchMaxBytes: spec.DispatchMaxBytes,
		})
		nativeErr, cycle = nativeFailure, native.Cycle
		result.NativeInvocation, result.NativeOwned = native.Invocation, native.OwnInvocation
		if nativeErr != nil && cycle.Native.Status != "ready" && cycle.Native.Status != "not_requested" {
			unknown := cycle.Native.Status == "unknown" || native.Invocation != nil &&
				(native.Invocation.State == model.ClientHistoryInvocationUnknown || native.Invocation.State == model.ClientHistoryInvocationDispatched)
			cycle, err = cycle.WithFailure(true, unknown)
			if err != nil {
				return result, errors.Join(nativeErr, err)
			}
		}
	}
	// The negotiated header selects the packet receipt format. It does not
	// defer common generation: a backfill packet is published only after both
	// lanes have reached a terminal state, just like direct compaction.
	if !commonFirst {
		shared, commonErr = deps.common(c, info, request, cycle, clientCommonWriteSpec{
			Scope: scope, RouteIdentitySHA: spec.RouteIdentitySHA, SourceQuality: quality,
			PromptBytes: spec.PromptBytes, DispatchMaxBytes: spec.DispatchMaxBytes,
		})
		cycle = shared.Cycle
		result.CommonInvocation, result.CommonOwned = shared.Invocation, shared.OwnInvocation
	}
	// The native lane is independently usable.  If the optional common
	// sidecar cannot re-read the authorization mirror after native completion,
	// preserve the native packet for this request instead of reporting a
	// transient metadata-store outage as a failed backfill.  The outage never
	// authorizes a new dispatch: the common writer has already returned before
	// its paid round, and a later request must pass fresh admission again.
	if commonErr != nil && cycle.Native.Status == "ready" && errors.Is(commonErr, model.ErrClientHistoryMetadataStore) {
		commonErr = nil
	}
	if commonErr != nil && cycle.Common.Status != "ready" {
		unknown := cycle.Common.Status == "unknown" || shared.Invocation != nil &&
			(shared.Invocation.State == model.ClientHistoryInvocationUnknown || shared.Invocation.State == model.ClientHistoryInvocationDispatched)
		cycle, err = cycle.WithFailure(false, unknown)
		if err != nil {
			return result, errors.Join(nativeErr, commonErr, err)
		}
	}
	current, err := deps.metadata.Read(c.Request.Context(), scope)
	if err = clientHistoryPublicationError(c, state, info.UserId, cycle.Scope, current, err); err != nil {
		return result, errors.Join(nativeErr, commonErr, err)
	}
	packet, packErr := sealClientHistoryPacket(info.UserId, key, cycle)
	result.Reason = "prepared"
	if packErr != nil {
		if frozen.Accepted == nil && frozen.Native.Status != "ready" && cycle.Native.Status == "ready" && cycle.Accepted != nil && cycle.Accepted.Mode == contextcompact.ClientNativeStandalone {
			cycle.Native, cycle.Accepted = contextcompact.ClientCycleLane{Status: "failed"}, nil
			packet, packErr = sealClientHistoryPacket(info.UserId, key, cycle)
		}
		if packErr != nil {
			cycle, packet = frozen, frozenPacket
		}
		result.Reason = "preserved_capacity"
	}
	result.Cycle, result.Packet, result.Available = cycle, packet, true
	return result, errors.Join(nativeErr, commonErr, packErr)
}
