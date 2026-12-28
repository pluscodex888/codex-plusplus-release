package relay

import (
	"errors"
	"math"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/contextcompact"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

const clientCommonOnlyHeader = "X-AiOpenTool-Client-Common"
const clientCommonOnlyIntentKey = "context_client_common_only_v1"

// The header selects an operation; this server-created intent binds its
// authenticated input before ordinary-model permission/channel selection.
type clientCommonOnlyIntent struct {
	ownerID                             int
	sessionID, inputSHA, model, cycleID string
}

func prepareClientCommonOnlySelection(c *gin.Context) (string, bool, error) {
	if c == nil || c.Request == nil {
		return "", false, nil
	}
	values := c.Request.Header.Values(clientCommonOnlyHeader)
	if len(values) == 0 {
		return "", false, nil
	}
	invalid := errors.New("context_client_common_request_invalid")
	if len(values) != 1 || values[0] != "v1" || c.Request.Method != http.MethodPost || c.Request.URL.Path != "/v1/responses/compact" {
		return "", true, invalid
	}
	owner := common.GetContextKeyInt(c, constant.ContextKeyUserId)
	if owner <= 0 || contextSummarySessionID(c) == "" {
		return "", true, invalid
	}
	parsed, err := helper.GetAndValidateRequest(c, types.RelayFormatOpenAIResponsesCompaction)
	if err != nil {
		return "", true, err
	}
	request, ok := parsed.(*dto.OpenAIResponsesCompactionRequest)
	if !ok || request == nil || request.PreviousResponseID != "" {
		return "", true, invalid
	}
	digest, items, err := clientHistoryInputDigest(request.Input)
	if err != nil || len(items) != 1 || !contextcompact.IsClientCycle(items[0]) {
		return "", true, invalid
	}
	handled, err := admitClientHistoryInput(c, owner, request.Input)
	if err != nil {
		return "", true, err
	}
	state := clientHistoryState(c)
	if !handled || state == nil || state.bootstrap || state.original != digest {
		return "", true, invalid
	}
	cycle, carried, err := state.view.CarriedCycle()
	if err != nil || !carried || cycle.NativeRebind != nil {
		return "", true, invalid
	}
	name := strings.TrimSuffix(request.Model, ratio_setting.CompactModelSuffix)
	if name == "" || strings.TrimSpace(name) != name {
		return "", true, invalid
	}
	c.Set(clientCommonOnlyIntentKey, clientCommonOnlyIntent{ownerID: owner, sessionID: state.sessionID, inputSHA: digest, model: name, cycleID: cycle.ID})
	service.BindClientCommonOnlyAdmission(c, owner, state.sessionID, name, digest, func(current *gin.Context, info *relaycommon.RelayInfo) error {
		value, exists := current.Get(clientCommonOnlyIntentKey)
		intent, ok := value.(clientCommonOnlyIntent)
		values := current.Request.Header.Values(clientCommonOnlyHeader)
		if !exists || !ok || intent.ownerID != owner || intent.sessionID != state.sessionID || intent.inputSHA != digest || intent.model != name || intent.cycleID != cycle.ID ||
			contextSummarySessionID(current) != intent.sessionID || len(values) != 1 || values[0] != "v1" {
			return invalid
		}
		handled, verifyErr := admitClientHistoryInput(current, owner, clientHistoryInput(info.Request))
		if verifyErr != nil {
			return verifyErr
		}
		admitted := clientHistoryState(current)
		if !handled || admitted == nil || admitted.bootstrap || admitted.original != digest || admitted.err != nil {
			return invalid
		}
		return nil
	})
	return name, true, nil
}

// This endpoint finishes only a carried frozen cycle. The independent client
// connection owns delivery; no background body store, next cycle or native call
// is created here. Ordinary requests never opt in automatically.
func tryResponsesWithClientCommonOnly(c *gin.Context, info *relaycommon.RelayInfo, request *dto.OpenAIResponsesRequest) (bool, *types.NewAPIError) {
	if c == nil || c.Request == nil || c.GetBool(contextCompactionPrivateRound) || c.GetBool(contextCompactionNativeRound) {
		return false, nil
	}
	value, selected := c.Get(clientCommonOnlyIntentKey)
	values := c.Request.Header.Values(clientCommonOnlyHeader)
	if len(values) == 0 && !selected {
		return false, nil
	}
	fail := func(err error) (bool, *types.NewAPIError) {
		return true, types.NewErrorWithStatusCode(err, types.ErrorCode("context_client_common_invalid"), http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	invalid := errors.New("context_client_common_selection_changed")
	intent, ok := value.(clientCommonOnlyIntent)
	if !ok || len(values) != 1 || values[0] != "v1" || request == nil || info == nil ||
		c.Request.Method != http.MethodPost || c.Request.URL.Path != "/v1/responses/compact" ||
		info.RequestURLPath != "/v1/responses/compact" || info.RelayMode != relayconstant.RelayModeResponsesCompact ||
		info.UserId != intent.ownerID || common.GetContextKeyInt(c, constant.ContextKeyUserId) != intent.ownerID || contextSummarySessionID(c) != intent.sessionID {
		return fail(invalid)
	}
	// Mapping mutates the derived model, not the authenticated original DTO.
	original, ok := info.Request.(*dto.OpenAIResponsesCompactionRequest)
	if !ok || original == nil || strings.TrimSuffix(original.Model, ratio_setting.CompactModelSuffix) != intent.model {
		return fail(invalid)
	}
	if handled, err := admitClientHistoryInput(c, intent.ownerID, request.Input); err != nil {
		return fail(err)
	} else if !handled {
		return fail(invalid)
	}
	state := clientHistoryState(c)
	if state == nil || state.bootstrap || state.original != intent.inputSHA {
		return fail(invalid)
	}
	_, items, err := clientHistoryInputDigest(state.input)
	if err != nil || len(items) != 1 || !contextcompact.IsClientCycle(items[0]) {
		return fail(invalid)
	}
	cycle, carried, err := state.view.CarriedCycle()
	if err != nil || !carried || cycle.ID != intent.cycleID || cycle.NativeRebind != nil {
		return fail(invalid)
	}
	// Compact mapping may replace OriginModelName with the actual upstream
	// GPT selector. Keep this ordinary operation's authenticated public billing
	// identity; request.Model and UpstreamModelName retain the actual mapping.
	info.OriginModelName = intent.model
	key, err := model.LoadContextCompactionKey(c.Request.Context())
	if err != nil {
		return fail(err)
	}
	if err = service.SettleClientHistoryParent(c, info); err != nil {
		return fail(err)
	}
	packet := items[0]
	usage := map[string]any{"input_tokens": int64(0), "output_tokens": int64(0), "total_tokens": int64(0)}
	if cycle.Common.Status == "pending" {
		_, quality, materialErr := state.view.NativeMaterial(false)
		if materialErr != nil {
			return fail(materialErr)
		}
		plan, planErr := common.Marshal(struct {
			Channel, Type                             int
			Model, Endpoint, Pool, Provider, Revision string
		}{info.ChannelId, info.ChannelType, request.Model, info.ChannelBaseUrl, info.PoolRequestedPool, info.PoolRequestedProvider, info.PoolPlanRevision})
		if planErr != nil {
			return fail(planErr)
		}
		frozen := cycle
		result, writeErr := writeClientCommonCycle(c, info, request, cycle, clientCommonWriteSpec{
			Scope:            model.ContextSummaryScope{OwnerUserID: intent.ownerID, SessionID: intent.sessionID},
			RouteIdentitySHA: model.PoolStageDigest(plan), SourceQuality: quality, PromptBytes: 140000, DispatchMaxBytes: clientHistoryInputMaxBytes,
		})
		cycle = result.Cycle
		if writeErr != nil {
			// A claim without ownership may already be in flight or completed
			// without a delivered body. It never permits another paid dispatch.
			unknown := errors.Is(writeErr, model.ErrClientHistoryInvocationConflict) || result.Invocation != nil && result.Invocation.State != model.ClientHistoryInvocationFailed &&
				(!result.OwnInvocation || result.Invocation.State == model.ClientHistoryInvocationUnknown || result.Invocation.State == model.ClientHistoryInvocationDispatched)
			cycle, err = cycle.WithFailure(false, unknown)
			if err != nil {
				return fail(err)
			}
		}
		if len(result.ownedInvocations()) > 0 {
			o, dispatched := result.batchUsage()
			if o.UsageKnown && o.InputTokens >= 0 && o.OutputTokens >= 0 && o.CacheReadTokens >= 0 && o.ReasoningTokens >= 0 && o.InputTokens <= math.MaxInt64-o.OutputTokens {
				usage = map[string]any{"input_tokens": o.InputTokens, "output_tokens": o.OutputTokens, "total_tokens": o.InputTokens + o.OutputTokens,
					"input_tokens_details": map[string]int64{"cached_tokens": o.CacheReadTokens}, "output_tokens_details": map[string]int64{"reasoning_tokens": o.ReasoningTokens}}
			} else if dispatched {
				usage = nil
				c.Header("X-AiOpenTool-History-Usage", "unknown")
			}
		}
		packet, err = sealClientHistoryPacket(intent.ownerID, key, cycle)
		if err != nil {
			// Keep all original common/native bytes on a capacity failure. A
			// paid result that cannot be delivered must not become retryable.
			cycle, err = frozen.WithFailure(false, true)
			if err == nil {
				packet, err = sealClientHistoryPacket(intent.ownerID, key, cycle)
			}
			if err != nil {
				return fail(err)
			}
			c.Header("X-AiOpenTool-History-Packet", "preserved-capacity")
		}
	}
	metadata, err := model.NewClientHistoryMetadataStore(model.DB, nil).Read(c.Request.Context(), model.ContextSummaryScope{OwnerUserID: intent.ownerID, SessionID: intent.sessionID})
	if err = clientHistoryPublicationError(c, state, info.UserId, cycle.Scope, metadata, err); err != nil {
		return fail(err)
	}
	c.Header("X-AiOpenTool-History-Cycle", cycle.ID)
	c.Header("X-AiOpenTool-History-Common", cycle.Common.Status)
	c.Header("X-AiOpenTool-History-Native", cycle.Native.Status)
	c.Header("X-AiOpenTool-History-Commit", "uncommitted")
	c.Header(clientCommonOnlyHeader, "v1")
	c.Header("X-AiOpenTool-History-Base-SHA256", model.PoolStageDigest([]byte(items[0]["encrypted_content"].(string))))
	c.Header("X-AiOpenTool-History-Packet-SHA256", model.PoolStageDigest([]byte(packet["encrypted_content"].(string))))
	return true, publishClientHistory(c, info, packet, usage, cycle)
}
