package relay

import (
	"math"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/contextcompact"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

// An independent inspection submits exactly one authenticated packet. Its carry
// is already part of that packet, not new input for FreezeNext. Explicit full
// compaction with additional input retains the existing new-cycle semantics.
// This does not observe ordinary responses or authorize a new domain itself.
func tryResponsesWithClientRebindCompact(c *gin.Context, info *relaycommon.RelayInfo, request *dto.OpenAIResponsesRequest, route contextcompact.ClientNativeRoute) (bool, *types.NewAPIError) {
	if _, standalone := info.Request.(*dto.OpenAIResponsesCompactionRequest); !standalone {
		return false, nil
	}
	state := clientHistoryState(c)
	if state == nil || state.err != nil {
		return false, nil
	}
	_, input, err := clientHistoryInputDigest(state.input)
	if err != nil || len(input) != 1 || !contextcompact.IsClientCycle(input[0]) {
		return false, nil
	}
	cycle, carried, err := state.view.CarriedCycle()
	if err != nil || !carried || cycle.NativeRebind == nil {
		return false, nil
	}
	fail := func(err error) (bool, *types.NewAPIError) {
		return true, types.NewErrorWithStatusCode(err, types.ErrorCode("context_client_history_invalid"), http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	slot := *cycle.NativeRebind
	if err = slot.ValidateFor(cycle); err != nil {
		return fail(err)
	}
	scope := model.ContextSummaryScope{OwnerUserID: state.ownerID, SessionID: state.sessionID}
	packet := input[0]
	var result clientNativeRebindWriteResult
	// Only the carried, authenticated intent may claim the existing unique lane.
	// Reserved/dispatched/unknown/failed/ready are inspection only: never reset a
	// slot, buy a common summary, or infer success from the original native lane.
	if slot.Status == "intent" && route.GPT && route.Standalone {
		key, keyErr := model.LoadContextCompactionKey(c.Request.Context())
		if keyErr != nil {
			return fail(keyErr)
		}
		if _, err = sealClientRebindView(state.ownerID, key, state.view, slot); err != nil {
			return fail(err) // Prove the complete carry is returnable before usage.
		}
		plan, planErr := common.Marshal(struct {
			Channel, Type                             int
			Model, Endpoint, Pool, Provider, Revision string
		}{info.ChannelId, info.ChannelType, request.Model, info.ChannelBaseUrl, info.PoolRequestedPool, info.PoolRequestedProvider, info.PoolPlanRevision})
		if planErr != nil {
			return fail(planErr)
		}
		if err = service.SettleClientHistoryParent(c, info); err != nil {
			return fail(err)
		}
		result, err = writeClientNativeRebind(c, info, request, cycle, slot, clientNativeRebindWriteSpec{
			Scope: scope, RouteIdentitySHA: model.PoolStageDigest(plan), Route: route, DispatchMaxBytes: clientHistoryInputMaxBytes,
		})
		if result.Slot.Status == "intent" {
			// In particular, replaying an older intent cannot manufacture a new
			// result from an already owned durable invocation or grant a retry.
			if err == nil {
				err = model.ErrClientHistoryInvocationConflict
			}
			return fail(err)
		}
		if slotErr := result.Slot.ValidateFor(cycle); slotErr != nil {
			return fail(slotErr)
		}
		packet, err = sealClientRebindView(state.ownerID, key, state.view, result.Slot)
		if err != nil {
			// The old packet remains the client's usable history; the durable
			// invocation still prevents its old intent from buying another call.
			packet = input[0]
			c.Header("X-AiOpenTool-History-Packet", "preserved-capacity")
		} else {
			cycle.NativeRebind = &result.Slot
		}
	} else if err = service.SettleClientHistoryParent(c, info); err != nil {
		return fail(err)
	}
	current, readErr := model.NewClientHistoryMetadataStore(model.DB, nil).Read(c.Request.Context(), scope)
	if err = clientHistoryPublicationError(c, state, info.UserId, cycle.Scope, current, readErr); err != nil {
		return fail(err)
	}
	// Usage is this inspection's one owned child, never the historical native
	// result. Unknown work is not reported as zero; no-op inspections cost zero.
	usageKnown := true
	var in, out, cached, reasoning int64
	if row := result.Invocation; result.OwnInvocation && row != nil {
		if row.Result.UsageKnown {
			in, out, cached, reasoning = row.Result.InputTokens, row.Result.OutputTokens, row.Result.CacheReadTokens, row.Result.ReasoningTokens
			usageKnown = in >= 0 && out >= 0 && cached >= 0 && reasoning >= 0 && in <= math.MaxInt64-out
		} else if result.Slot.Status == "unknown" || result.Slot.Status == "dispatched" || row.DispatchedAt != 0 || row.State == model.ClientHistoryInvocationUnknown {
			// A failed dispatch/complete acknowledgement can leave this row's
			// snapshot reserved even though the writer already reported unknown.
			usageKnown = false
		}
	}
	var usage map[string]any
	if usageKnown {
		usage = map[string]any{"input_tokens": in, "output_tokens": out, "total_tokens": in + out,
			"input_tokens_details": map[string]int64{"cached_tokens": cached}, "output_tokens_details": map[string]int64{"reasoning_tokens": reasoning}}
	} else {
		c.Header("X-AiOpenTool-History-Usage", "unknown")
	}
	c.Header("X-AiOpenTool-History-Cycle", cycle.ID)
	c.Header("X-AiOpenTool-History-Common", cycle.Common.Status)
	c.Header("X-AiOpenTool-History-Native", cycle.Native.Status)
	c.Header("X-AiOpenTool-History-Commit", "uncommitted")
	return true, publishClientHistory(c, info, packet, usage, cycle)
}
