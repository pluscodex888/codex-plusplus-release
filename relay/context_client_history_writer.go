package relay

import (
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/contextcompact"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// The configured protocol permits an attempt, not reuse of opaque state from
// another account. Actual native output is bound to the child's final producer.
func clientHistoryNativeRoute(info *relaycommon.RelayInfo, request *dto.OpenAIResponsesRequest) contextcompact.ClientNativeRoute {
	route := contextcompact.ClientNativeRoute{}
	if info == nil || info.ChannelMeta == nil || request == nil || !operation_setting.IsGPTNativeDualEnabled() {
		return route
	}
	configured := info.ApiType == constant.APITypeCodex && info.ChannelType == constant.ChannelTypeCodex ||
		info.ApiType == constant.APITypeOpenAI && (info.ChannelType == constant.ChannelTypeOpenAI || info.ChannelType == constant.ChannelTypeAzure)
	name := strings.ToLower(strings.TrimSpace(request.Model))
	gpt := strings.HasPrefix(name, "gpt-") || strings.HasPrefix(name, "chatgpt-") || name == "o1" || strings.HasPrefix(name, "o1-") || name == "o3" || strings.HasPrefix(name, "o3-") || name == "o4" || strings.HasPrefix(name, "o4-")
	if !configured || !gpt {
		return route
	}
	route = contextcompact.ClientNativeRoute{GPT: true, Standalone: true, Model: request.Model, Provider: strconv.Itoa(info.ChannelId)}
	if info.PoolRoutingActive {
		route.Provider = info.PoolRequestedProvider
	}
	return route
}

// nativeCompactionFailure preserves provider errors, but keeps the local
// single-writer conflict distinct from an upstream gateway failure. A second
// request for the same client-history invocation is a deterministic conflict;
// reporting it as 502 invites a retry that can never acquire the same claim.
func nativeCompactionFailure(err error) *types.NewAPIError {
	if err == nil {
		return nil
	}
	var apiErr *types.NewAPIError
	if errors.As(err, &apiErr) {
		return apiErr
	}
	if errors.Is(err, model.ErrClientHistoryInvocationConflict) {
		return types.NewErrorWithStatusCode(err,
			types.ErrorCode("context_summary_invocation_conflict"),
			http.StatusConflict, types.ErrOptionWithSkipRetry())
	}
	return types.NewErrorWithStatusCode(err,
		types.ErrorCode("context_summary_native_compaction_failed"),
		http.StatusBadGateway, types.ErrOptionWithSkipRetry())
}

func clientHistoryCompactionFailure(nativeErr, commonErr error) *types.NewAPIError {
	var native *types.NewAPIError
	if commonErr != nil && errors.As(nativeErr, &native) && native.GetErrorCode() == "context_compaction_common_required" {
		// The protocol handoff is not the failure of the subsequent common
		// attempt. Preserve its real terminal cause instead of the old 422.
		var upstream *types.NewAPIError
		if errors.As(commonErr, &upstream) {
			return upstream
		}
		return types.NewErrorWithStatusCode(commonErr, types.ErrorCode(clientCommonCandidateErrorCode(commonErr)), http.StatusBadGateway, types.ErrOptionWithSkipRetry())
	}
	return nativeCompactionFailure(nativeErr)
}

// A stale or already-owned client-history invocation cannot be retried safely,
// but it must not interrupt the user's current turn.  The immutable input is
// still available locally, so use the deterministic trim carrier as a
// side-channel recovery.  No provider call, billing settlement, or tool is
// replayed by this path.
func tryClientHistoryConflictTrim(c *gin.Context, info *relaycommon.RelayInfo, request *dto.OpenAIResponsesRequest, failure error) (bool, *types.NewAPIError) {
	if !errors.Is(failure, model.ErrClientHistoryInvocationConflict) || c == nil || c.Request == nil || c.Writer.Written() || c.Request.Context().Err() != nil || info == nil || request == nil || info.UserId <= 0 {
		return false, nil
	}
	key, err := model.GetOrCreateContextCompactionKey(c.Request.Context())
	if err != nil {
		return false, nil
	}
	return true, publishTrimmedContext(c, info, request, key, nil, "context_summary_invocation_conflict", failure)
}

// This takeover is only for explicit compact/trigger requests. Ordinary
// responses (including inline native compaction) keep their own output stream.
// Neither writer can load a server history body; both start from this one
// authenticated immutable client view and keep its cycle/source identity.
func tryResponsesWithClientHistory(c *gin.Context, info *relaycommon.RelayInfo, request *dto.OpenAIResponsesRequest) (bool, *types.NewAPIError) {
	if handled, err := tryResponsesWithClientCommonOnly(c, info, request); handled {
		return true, err
	}
	state := clientHistoryState(c)
	if state == nil || info == nil || c.GetBool(contextCompactionPrivateRound) || c.GetBool(contextCompactionNativeRound) || !clientHistoryExplicitRequest(info.Request) {
		return false, nil
	}
	allowNativeFallback := state.optional && state.bootstrap && gptNativePrimaryRoute(info, request)
	fail := func(err error) (bool, *types.NewAPIError) {
		if allowNativeFallback {
			// No child or parent settlement has started. The plaintext request
			// can still use its ordinary native route without this sidecar.
			delete(c.Keys, clientHistoryAdmissionKey)
			return false, nil
		}
		return true, types.NewErrorWithStatusCode(err, types.ErrorCode("context_client_history_invalid"), http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	handled, err := admitClientHistoryInput(c, info.UserId, request.Input)
	if err != nil {
		return fail(err)
	}
	state = clientHistoryState(c)
	if !handled || state == nil {
		// Optional plaintext admission may have lost only its metadata and
		// deliberately removed itself. No settlement/child has started yet.
		return false, nil
	}
	if handled, archiveErr := tryClientToolArchiveCommit(c, info, request, state); handled {
		return true, archiveErr
	}
	route := clientHistoryNativeRoute(info, request)
	if handled, err := tryResponsesWithClientRebindCompact(c, info, request, route); handled {
		if recovered, trimErr := tryClientHistoryConflictTrim(c, info, request, err); recovered {
			return true, trimErr
		}
		return true, err
	}
	claude := clientHistoryClaudeNativeRoute(info, request)
	cycle, err := state.view.FreezeNext(route.GPT || claude)
	if err != nil {
		return fail(err)
	}
	if claude && cycle.Common.Status == "ready" && cycle.Native.Status == "pending" {
		// Merely changing a completed portable cycle from Kiro to official
		// does not schedule a new native summary. FreezeNext may enable an
		// unused lane; retain the original state when no source was added.
		previous, carried, readErr := state.view.CarriedCycle()
		if readErr != nil {
			return fail(readErr)
		}
		if carried && previous.ID == cycle.ID && previous.Native.Status == "not_requested" {
			cycle = previous
		}
	}
	_, quality, err := state.view.NativeMaterial(false)
	if err != nil {
		return fail(err)
	}
	// Prepare the durable encryption key before incurring child usage. The
	// metadata and invocation tables contain authority/receipts, never history.
	key, err := model.GetOrCreateContextCompactionKey(c.Request.Context())
	if err != nil {
		return fail(err)
	}
	// Prove that the complete frozen source is returnable before either paid
	// call. An oversized optional native cache must not strand the common lane.
	frozen := cycle
	frozenPacket, err := sealClientHistoryPacket(state.ownerID, key, frozen)
	if err != nil {
		if errors.Is(err, errClientHistoryPacketCapacity) {
			// The authenticated source fits the decoded budget, but v5's
			// transport envelope may not. No child has started: return the
			// exact indispensable view through the existing local trim reader.
			metadata, readErr := model.NewClientHistoryMetadataStore(model.DB, nil).Read(c.Request.Context(),
				model.ContextSummaryScope{OwnerUserID: state.ownerID, SessionID: state.sessionID})
			if publicationErr := clientHistoryPublicationError(c, state, info.UserId, frozen.Scope, metadata, readErr); publicationErr != nil {
				return fail(publicationErr)
			}
			derived := *request
			derived.Input, err = common.Marshal(frozen.Common.Items)
			if err != nil {
				return fail(err)
			}
			if err = service.SettleClientHistoryParent(c, info); err != nil {
				return fail(err)
			}
			c.Header("X-AiOpenTool-History-Usage", "unknown")
			return true, publishTrimmedContext(c, info, &derived, key, nil, "context_client_history_transport_capacity", errClientHistoryPacketCapacity)
		}
		return fail(err)
	}
	// Older authenticated packets can already contain disk-acknowledged tool
	// results. Their full logs must not bypass all reduction on every new round.
	// Archive/FIFO completion is not native compaction completion. GPT must
	// enter its synchronous native writer even when a deterministic projection
	// could reduce a few tool bytes. Otherwise each next turn compacts again.
	if !route.GPT {
		if handled, projectionErr := tryPublishClientToolResultFIFO(c, info, state, frozen, key); handled {
			return true, projectionErr
		}
		// A negotiated local archive can reduce returned tool history without a
		// native endpoint or a paid summary. Offer the unchanged authenticated
		// packet first; only the client's exact disk readback may replace tools.
		if handled, archiveErr := tryPublishClientToolArchive(c, info, state, frozen, frozenPacket); handled {
			return true, archiveErr
		}
	}
	plan, err := common.Marshal(struct {
		Channel, Type                             int
		Model, Endpoint, Pool, Provider, Revision string
	}{info.ChannelId, info.ChannelType, request.Model, info.ChannelBaseUrl, info.PoolRequestedPool, info.PoolRequestedProvider, info.PoolPlanRevision})
	if err != nil {
		return fail(err)
	}
	routeSHA := model.PoolStageDigest(plan)
	scope := model.ContextSummaryScope{OwnerUserID: state.ownerID, SessionID: state.sessionID}
	allowNativeFallback = false // Never replay a parent after child ownership starts.
	if err = service.SettleClientHistoryParent(c, info); err != nil {
		return fail(err)
	}
	if c.GetBool(clientHistoryRecoveredKey) && !state.view.HasCheckpoint() && containsClientHistoryPacket(state.input) {
		// Recovery authenticated the old packet but removed its unusable replay
		// proof. Freezing that plaintext creates a different cycle; it must not
		// turn an earlier failed/unknown summary into permission for another paid
		// dispatch. Local archive negotiation above remains available. Otherwise
		// complete this explicit compact request with its recovered current view.
		metadata, readErr := model.NewClientHistoryMetadataStore(model.DB, nil).Read(c.Request.Context(), scope)
		if err := clientHistoryPublicationError(c, state, info.UserId, cycle.Scope, metadata, readErr); err != nil {
			return fail(err)
		}
		derived := *request
		derived.Input, err = common.Marshal(frozen.Common.Items)
		if err != nil {
			return fail(err)
		}
		// Historical unknown usage stays unknown. This path neither reserves a
		// child nor rewrites its invocation or consumption receipts.
		c.Header("X-AiOpenTool-History-Usage", "unknown")
		return true, publishTrimmedContext(c, info, &derived, key, nil, "context_client_history_recovered_trim",
			errors.New("recovered history lost the carried paid-cycle boundary"))
	}
	var observations []model.ClientHistoryInvocationResult
	usageKnown := true
	observe := func(row *model.ClientHistoryInvocation, own bool) {
		if !own || row == nil {
			return
		}
		if !row.Result.UsageKnown {
			if row.DispatchedAt != 0 || row.State == model.ClientHistoryInvocationUnknown {
				usageKnown = false
			}
			return
		}
		observations = append(observations, row.Result)
	}
	var nativeErr, commonErr error
	var commonHandoff *relaycommon.RelayInfo
	if claude && cycle.Native.Status != "ready" && cycle.Common.Status != "ready" {
		result, writeErr := writeClientClaudeCycle(c, info, request, cycle, clientCommonWriteSpec{
			Scope: scope, RouteIdentitySHA: routeSHA, SourceQuality: quality, PromptBytes: 140000, DispatchMaxBytes: clientHistoryInputMaxBytes,
		})
		cycle, nativeErr = result.Cycle, writeErr
		observe(result.Invocation, result.OwnInvocation)
		if writeErr != nil && cycle.Native.Status != "ready" {
			unknown := cycle.Native.Status == "unknown" || result.Invocation != nil && (result.Invocation.State == model.ClientHistoryInvocationUnknown || result.Invocation.State == model.ClientHistoryInvocationDispatched)
			cycle, err = cycle.WithFailure(true, unknown)
			if err != nil {
				return fail(err)
			}
		}
	}
	if route.GPT && cycle.Native.Status != "ready" {
		var result clientNativeWriteResult
		result, nativeErr = writeClientNativeCycle(c, info, request, cycle, clientNativeWriteSpec{
			Scope: scope, RouteIdentitySHA: routeSHA, Route: route, ReadableSource: cycle.Common.Items, NativeMaterial: cycle.Common.Items,
			SourceQuality: quality, NativeCompatible: false, DispatchMaxBytes: clientHistoryInputMaxBytes,
		})
		cycle = result.Cycle
		commonHandoff = result.CommonHandoff
		observe(result.Invocation, result.OwnInvocation)
		if nativeErr != nil && cycle.Native.Status != "ready" && cycle.Native.Status != "not_requested" {
			unknown := cycle.Native.Status == "unknown" || result.Invocation != nil && (result.Invocation.State == model.ClientHistoryInvocationUnknown || result.Invocation.State == model.ClientHistoryInvocationDispatched)
			cycle, err = cycle.WithFailure(true, unknown)
			if err != nil {
				return fail(err)
			}
		}
	}
	// Finish the common lane in this same frozen cycle before publishing, even
	// when the client supports detached delivery. Waiting for its terminal result
	// does not make its success a prerequisite for a usable native checkpoint.
	if cycle.Common.Status != "ready" {
		var result clientCommonWriteResult
		result, commonErr = writeClientCommonCycle(c, info, request, cycle, clientCommonWriteSpec{
			Scope: scope, RouteIdentitySHA: routeSHA, SourceQuality: quality, PromptBytes: 140000, DispatchMaxBytes: clientHistoryInputMaxBytes, PoolParent: commonHandoff,
		})
		cycle = result.Cycle
		for _, row := range result.ownedInvocations() {
			observe(row, true)
		}
		if commonErr != nil && cycle.Common.Status != "ready" {
			unknown := cycle.Common.Status == "unknown" || result.Invocation != nil && (result.Invocation.State == model.ClientHistoryInvocationUnknown || result.Invocation.State == model.ClientHistoryInvocationDispatched)
			cycle, err = cycle.WithFailure(false, unknown)
			if err != nil {
				return fail(err)
			}
		}
	}
	// Optional lane failures return the preserved client window. They do not
	// authorize a new paid attempt, a fabricated summary or old mirror recovery.
	metadata, err := model.NewClientHistoryMetadataStore(model.DB, nil).Read(c.Request.Context(), scope)
	if err = clientHistoryPublicationError(c, state, info.UserId, cycle.Scope, metadata, err); err != nil {
		return fail(err)
	}
	packet, err := sealClientHistoryPacket(state.ownerID, key, cycle)
	if err != nil {
		// Only this takeover's newly generated standalone cache is optional.
		// Older accepted/inline output is never stripped from its common proof.
		if frozen.Native.Status != "ready" && frozen.Accepted == nil && cycle.Native.Status == "ready" && cycle.Accepted != nil && cycle.Accepted.Mode == contextcompact.ClientNativeStandalone {
			cycle.Native = contextcompact.ClientCycleLane{Status: "failed"}
			cycle.Accepted = nil
			packet, err = sealClientHistoryPacket(state.ownerID, key, cycle)
		}
		if err != nil {
			cycle, packet = frozen, frozenPacket
		}
		c.Header("X-AiOpenTool-History-Packet", "preserved-capacity")
	}
	c.Header("X-AiOpenTool-History-Cycle", cycle.ID)
	c.Header("X-AiOpenTool-History-Common", cycle.Common.Status)
	c.Header("X-AiOpenTool-History-Native", cycle.Native.Status)
	// A response is offered to the client, not proof that its local save worked.
	c.Header("X-AiOpenTool-History-Commit", "uncommitted")
	var usage map[string]any
	if usageKnown {
		var in, out, cached, reasoning int64
		for _, o := range observations {
			if o.InputTokens < 0 || o.OutputTokens < 0 || o.CacheReadTokens < 0 || o.ReasoningTokens < 0 || in > math.MaxInt64-o.InputTokens || out > math.MaxInt64-o.OutputTokens || cached > math.MaxInt64-o.CacheReadTokens || reasoning > math.MaxInt64-o.ReasoningTokens {
				usageKnown = false
				break
			}
			in += o.InputTokens
			out += o.OutputTokens
			cached += o.CacheReadTokens
			reasoning += o.ReasoningTokens
		}
		if usageKnown && in <= math.MaxInt64-out {
			usage = map[string]any{"input_tokens": in, "output_tokens": out, "total_tokens": in + out, "input_tokens_details": map[string]int64{"cached_tokens": cached}, "output_tokens_details": map[string]int64{"reasoning_tokens": reasoning}}
		} else {
			usageKnown = false
		}
	}
	if !usageKnown {
		c.Header("X-AiOpenTool-History-Usage", "unknown")
	}
	// An already-carried archive receipt is usable history, but is not a
	// replacement for a failed native summary. Preserve it at the client and
	// expose the real failure instead of repeatedly reporting compact success.
	if route.GPT && cycle.Native.Status != "ready" && cycle.Common.Status == "ready" &&
		(cycle.Common.Model == "client-tool-result-fifo-v1" || cycle.Common.Model == "client-tool-archive-v1") {
		c.Header("X-AiOpenTool-Compaction-Recovery", "preserve-history")
		if failure := clientHistoryCompactionFailure(nativeErr, commonErr); failure != nil {
			return true, failure
		}
		return true, nativeCompactionFailure(errors.New("native compaction did not complete; tool archival is not a summary"))
	}
	if cycle.Native.Status != "ready" && cycle.Common.Status != "ready" {
		failure := clientHistoryCompactionFailure(nativeErr, commonErr)
		if failure == nil {
			failure = types.NewErrorWithStatusCode(errors.New("native and common compaction did not produce a usable checkpoint"),
				types.ErrorCode("context_summary_native_compaction_capacity"), http.StatusBadGateway, types.ErrOptionWithSkipRetry())
		}
		// Both writers have terminated. Never reserve or dispatch another child
		// to recover a failed/unknown invocation. Trim this authenticated request's
		// frozen source, not the opaque carrier or a cached server history body.
		if c.Request.Context().Err() != nil || c.Writer.Written() {
			return true, failure
		}
		derived := *request
		derived.Input, err = common.Marshal(frozen.Common.Items)
		if err != nil {
			return true, failure
		}
		var measured *dto.Usage
		if usage != nil {
			measured = &dto.Usage{PromptTokens: int(usage["input_tokens"].(int64)), CompletionTokens: int(usage["output_tokens"].(int64)), TotalTokens: int(usage["total_tokens"].(int64))}
			measured.PromptTokensDetails.CachedTokens = int(usage["input_tokens_details"].(map[string]int64)["cached_tokens"])
			measured.CompletionTokenDetails.ReasoningTokens = int(usage["output_tokens_details"].(map[string]int64)["reasoning_tokens"])
		}
		return true, publishTrimmedContext(c, info, &derived, key, measured, string(failure.GetErrorCode()), failure)
	}
	return true, publishClientHistory(c, info, packet, usage, cycle)
}

func publishClientHistory(c *gin.Context, info *relaycommon.RelayInfo, item contextcompact.Object, usage map[string]any, cycle contextcompact.ClientCycle) *types.NewAPIError {
	response := map[string]any{"id": "resp_aiotclient_" + strings.ReplaceAll(uuid.NewString(), "-", ""), "object": "response", "created_at": time.Now().Unix(), "status": "completed", "model": info.OriginModelName, "output": []contextcompact.Object{item}, "error": nil}
	if clientHistoryDetachedCommon(c) && c.GetHeader(clientCommonOnlyHeader) == "" {
		if receipt := clientHistoryDeliveryReceipt(cycle, item); len(receipt) != 0 {
			response["aiot_client_history"] = receipt
		}
	}
	if usage != nil {
		response["usage"] = usage
	}
	addClientToolArchiveOffer(c, response, cycle, item)
	// Optional local-only view; no change to the canonical encrypted history,
	// provider input, usage, native account binding or summary lifecycle.
	if c.GetHeader("X-AiOpenTool-Client-Common-Accept") == "v1" {
		if view := clientHistoryNativeView(cycle, item); view != nil {
			response["aiot_client_native_view"] = view
		}
	}
	if info.RelayMode == relayconstant.RelayModeResponsesCompact {
		response["object"] = "response.compaction"
		delete(response, "status")
		delete(response, "model")
		delete(response, "error")
		c.JSON(http.StatusOK, response)
		return nil
	}
	if !info.IsStream {
		c.JSON(http.StatusOK, response)
		return nil
	}
	c.Header("Content-Type", "text/event-stream; charset=utf-8")
	c.Header("Cache-Control", "no-cache")
	for i, event := range []map[string]any{{"type": "response.output_item.done", "output_index": 0, "item": item}, {"type": "response.completed", "response": response}} {
		event["sequence_number"] = i
		encoded, err := common.Marshal(event)
		if err == nil {
			_, err = fmt.Fprintf(c.Writer, "event: %s\ndata: %s\n\n", event["type"], encoded)
		}
		if err != nil {
			return types.NewErrorWithStatusCode(err, types.ErrorCode("context_client_history_publish_failed"), http.StatusBadGateway, types.ErrOptionWithSkipRetry())
		}
		c.Writer.Flush()
	}
	return nil
}
