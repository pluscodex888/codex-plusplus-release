package relay

import (
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/contextcompact"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
)

// Implicit backfill is reserved for a real route/model switch. A same-model
// ordinary turn must stay ordinary; the client can issue an explicit compact
// request when it wants to fill a missing native lane. The carried cycle is
// authenticated, so its recorded common producer is the only prior identity
// we compare with the currently resolved route.
func clientHistoryBackfillModelSwitch(state *clientHistoryAdmission, route contextcompact.ClientNativeRoute, request *dto.OpenAIResponsesRequest) bool {
	if state == nil || request == nil {
		return false
	}
	carried, ok, err := state.view.CarriedCycle()
	if err != nil || !ok {
		return false
	}
	currentModel := strings.TrimSpace(route.Model)
	if currentModel == "" {
		currentModel = strings.TrimSpace(request.Model)
	}
	previousModel := strings.TrimSpace(carried.Common.Model)
	previousProvider := strings.TrimSpace(carried.Common.Provider)
	// A native lane may finish before the portable/common lane. In that
	// state the common lane intentionally has no model/provider identity yet;
	// use the authenticated native result to detect the real route switch so
	// the pending common summary can be completed and joined to the next cycle.
	if previousModel == "" {
		previousModel = strings.TrimSpace(carried.Native.Model)
	}
	if previousProvider == "" {
		previousProvider = strings.TrimSpace(carried.Native.Provider)
	}
	if currentModel == "" || previousModel == "" {
		return false
	}
	if !strings.EqualFold(currentModel, previousModel) {
		return true
	}
	currentProvider := strings.TrimSpace(route.Provider)
	return currentProvider != "" && previousProvider != "" && !strings.EqualFold(currentProvider, previousProvider)
}

// Missing optional native history never interrupts the ordinary request. The
// two child invocations keep independent receipts; the ordinary parent still
// owns its original reservation, response usage and actual assistant output.
func installClientBackfillResponse(c *gin.Context, info *relaycommon.RelayInfo, request *dto.OpenAIResponsesRequest) {
	if info == nil || c == nil || clientHistoryState(c) == nil ||
		c.GetBool(contextCompactionPrivateRound) || c.GetBool(contextCompactionNativeRound) {
		return
	}
	info.ClientHistoryResponse = nil
	route := clientHistoryNativeRoute(info, request)
	if !route.GPT {
		return
	}
	if !clientHistoryBackfillModelSwitch(clientHistoryState(c), route, request) {
		return
	}
	plan, err := common.Marshal(struct {
		Channel, Type                             int
		Model, Endpoint, Pool, Provider, Revision string
	}{info.ChannelId, info.ChannelType, request.Model, info.ChannelBaseUrl, info.PoolRequestedPool, info.PoolRequestedProvider, info.PoolPlanRevision})
	if err != nil {
		return
	}
	result, _ := prepareClientBackfill(c, info, request, clientBackfillSpec{
		Route: route, RouteIdentitySHA: model.PoolStageDigest(plan), PromptBytes: 140000, DispatchMaxBytes: clientHistoryInputMaxBytes,
	})
	if !result.Available {
		return
	}
	transform, err := newClientBackfillResponseTransform(info.UserId, result.Cycle.Scope, result.Packet)
	if err == nil {
		if clientHistoryDetachedCommon(c) {
			transform.receipt = clientHistoryDeliveryReceipt(result.Cycle, result.Packet)
		}
		state := clientHistoryState(c)
		scope := model.ContextSummaryScope{OwnerUserID: state.ownerID, SessionID: state.sessionID}
		transform.canPublish = func() bool {
			current, readErr := model.NewClientHistoryMetadataStore(model.DB, nil).Read(c.Request.Context(), scope)
			return clientHistoryPublicationError(c, state, info.UserId, result.Cycle.Scope, current, readErr) == nil
		}
		info.ClientHistoryResponse = transform
	}
}
