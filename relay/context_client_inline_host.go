package relay

import (
	"encoding/json"
	"os"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/contextcompact"
	"github.com/QuantumNous/new-api/relay/channel/openai"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

const clientInlineHostKey = "context_client_inline_host_v5"

// This is an observer of an ordinary attempt, never a child invocation lease.
// Its native result uses the parent's one real generation and settlement.
type clientInlineHost struct {
	owner         *gin.Context
	info          *relaycommon.RelayInfo
	template      *dto.OpenAIResponsesRequest
	cycle         contextcompact.ClientCycle
	transform     *clientInlineResponseTransform
	capture       *contextcompact.ClientNativeCapture
	commonCapture *contextcompact.ClientCommonInlineCapture
	evidence      service.ClientHistoryNativeEvidence
	key           []byte
	quality       string
	routeSHA      string
	settled       bool
	finalized     bool
}

func clientInlineState(c *gin.Context, info *relaycommon.RelayInfo) *clientInlineHost {
	if c == nil || info == nil {
		return nil
	}
	value, _ := c.Get(clientInlineHostKey)
	state, _ := value.(*clientInlineHost)
	if state == nil || state.owner != c || state.info != info || state.finalized {
		return nil
	}
	return state
}

func installClientInlineResponse(c *gin.Context, info *relaycommon.RelayInfo, request *dto.OpenAIResponsesRequest) {
	admission := clientHistoryState(c)
	if c == nil || c.Request == nil || info == nil || request == nil || admission == nil || admission.err != nil ||
		c.GetBool(contextCompactionPrivateRound) || c.GetBool(contextCompactionNativeRound) ||
		clientHistoryExplicitRequest(info.Request) || info.ServerWebUsageCollector != nil {
		return
	}
	route := clientHistoryNativeRoute(info, request)
	if !route.GPT {
		return
	}
	cycle, err := admission.view.FreezeNext(true)
	if err != nil || cycle.Common.Status != "pending" || cycle.Accepted != nil {
		return
	}
	route.Standalone, route.Inline = false, true
	// Validate inline mode before allocating a response collector. This does
	// not manufacture context_management for a normal provider request.
	probe, err := contextcompact.PrepareClientNativeInlineCapture(cycle, contextcompact.ClientNativeRequest{
		Input: cycle.Common.Items, ContextManagement: request.ContextManagement,
	}, route)
	if err != nil || probe == nil {
		return
	}
	key, err := model.LoadContextCompactionKey(c.Request.Context())
	if err != nil {
		return
	}
	template, err := common.DeepCopy(request)
	if err != nil {
		return
	}
	transform, err := newClientInlineResponseTransform(c.Request.Context(), info.UserId, cycle.Scope)
	if err != nil {
		return
	}
	_, quality, err := admission.view.NativeMaterial(false)
	if err != nil {
		return
	}
	plan, err := common.Marshal(struct {
		Channel, Type                             int
		Model, Endpoint, Pool, Provider, Revision string
	}{info.ChannelId, info.ChannelType, request.Model, info.ChannelBaseUrl, info.PoolRequestedPool, info.PoolRequestedProvider, info.PoolPlanRevision})
	if err != nil {
		return
	}
	state := &clientInlineHost{owner: c, info: info, template: template, cycle: cycle, transform: transform,
		key: key, quality: quality, routeSHA: model.PoolStageDigest(plan)}
	// Readers must be deployed before publishing the new authenticated field.
	// This rollout switch never gates the user's ordinary provider request.
	if os.Getenv("CONTEXT_SUMMARY_CLIENT_COMMON_TERMINAL_ENABLED") == "true" {
		state.commonCapture, _ = contextcompact.PrepareClientCommonInlineCapture(cycle)
	}
	transform.canPublish = func() bool {
		current, readErr := model.NewClientHistoryMetadataStore(model.DB, nil).Read(c.Request.Context(), model.ContextSummaryScope{
			OwnerUserID: admission.ownerID, SessionID: admission.sessionID,
		})
		return clientHistoryPublicationError(c, admission, info.UserId, cycle.Scope, current, readErr) == nil
	}
	c.Set(clientInlineHostKey, state)
	info.ClientHistoryResponse = transform
}

// Called only by the final HTTP credential hook, after validating its optional
// input substitution. Both alternatives are checked against the immutable
// admitted client view after the identical provider normalization.
func observeClientInlineDelivery(c *gin.Context, info *relaycommon.RelayInfo, evidence service.ClientHistoryNativeEvidence, raw []byte) {
	state := clientInlineState(c, info)
	admission := clientHistoryState(c)
	if state == nil || admission == nil || evidence.RequestID != info.RequestId || evidence.DeliverySHA != model.PoolStageDigest(raw) {
		return
	}
	readable, err := admission.view.History(false, false)
	if err != nil {
		return
	}
	matched := len(projectClientNativeWindow(c, info, raw, readable, readable)) > 0
	if !matched {
		domain, available := admission.view.NativeDomain()
		if !available || domain != evidence.Domain {
			return
		}
		native, readErr := admission.view.History(true, true)
		if readErr != nil || len(projectClientNativeWindow(c, info, raw, native, native)) == 0 {
			return
		}
	}
	var final struct {
		Model             string                  `json:"model"`
		Input             []contextcompact.Object `json:"input"`
		ContextManagement json.RawMessage         `json:"context_management"`
	}
	if common.Unmarshal(raw, &final) != nil {
		return
	}
	route := clientHistoryNativeRoute(info, state.template)
	route.Model, route.Standalone, route.Inline = final.Model, false, true
	capture, err := contextcompact.PrepareClientNativeInlineCapture(state.cycle, contextcompact.ClientNativeRequest{
		Input: final.Input, ContextManagement: final.ContextManagement,
	}, route)
	if err == nil && capture != nil {
		state.capture, state.evidence = capture, evidence
	}
}

// Wrap only the existing non-pool parent's settlement call. No second quota
// calculation/charge, no replacement of PoolStageBillingSettler's typed owner.
func observeClientInlineSettlement(c *gin.Context, info *relaycommon.RelayInfo) func() {
	state := clientInlineState(c, info)
	if state == nil {
		return observeClientRebindSettlement(c, info)
	}
	if service.IsPoolStageRelay(info) {
		return func() {}
	}
	owner := info.Billing
	if owner == nil {
		return func() { state.settled = info.PriceData.FreeModel && info.FinalPreConsumedQuota == 0 }
	}
	observer := &contextSummarySettlementObserver{BillingSettler: owner}
	info.Billing = observer
	return func() {
		info.Billing = owner
		state.settled = observer.called && observer.err == nil
	}
}

// The controller calls this only for its accepted attempt, after its existing
// pool settlement gate and before committing its response transaction. Native
// output without final physical proof is never adopted as reusable native
// history. An independently authenticated common-only capture can instead
// preserve the readable input and accepted output without a model child.
func FinalizeClientInlineResponse(c *gin.Context, info *relaycommon.RelayInfo) {
	state := clientInlineState(c, info)
	if state == nil {
		finalizeClientRebindResponse(c, info)
		return
	}
	defer AbortClientInlineResponse(c, info)
	raw, stream, ready := state.transform.PendingResponse()
	if !ready || !state.transform.canPublish() {
		return
	}
	evidence := state.evidence
	if service.IsPoolStageRelay(info) {
		if service.CompletePoolStageRelay(info) != nil {
			return
		}
		var ok bool
		state.capture, evidence, ok = clientInlinePoolCapture(c, info, state, raw)
		if !ok {
			publishClientCommonInline(c, info, state, raw, stream)
			return
		}
	} else if !state.settled {
		return
	} else {
		actual, ok := service.ClientHistoryNativeCredentialEvidence(c, info.RequestId)
		if !ok || actual != evidence {
			publishClientCommonInline(c, info, state, raw, stream)
			return
		}
	}
	if state.capture == nil {
		publishClientCommonInline(c, info, state, raw, stream)
		return
	}
	cycle, available, err := state.capture.CompleteCycle(state.cycle, raw, evidence.DeliverySHA, state.quality)
	if err != nil || !available {
		publishClientCommonInline(c, info, state, raw, stream)
		return
	}
	cycle, err = cycle.WithNativeDomain(evidence.DeliverySHA, cycle.Native.OutputSHA256, evidence.Domain)
	if err != nil {
		publishClientCommonInline(c, info, state, raw, stream)
		return
	}
	// An actual inline native compaction finishes its common lane before the
	// terminal packet is published. Failure records its outcome but must not
	// invalidate the already usable native answer or replay the ordinary turn.
	if cycle.Common.Status != "ready" {
		admission := clientHistoryState(c)
		result, commonErr := writeClientCommonCycle(c, info, state.template, cycle, clientCommonWriteSpec{
			Scope:            model.ContextSummaryScope{OwnerUserID: admission.ownerID, SessionID: admission.sessionID},
			RouteIdentitySHA: state.routeSHA, SourceQuality: state.quality, PromptBytes: 140000, DispatchMaxBytes: clientHistoryInputMaxBytes,
		})
		cycle = result.Cycle
		if commonErr != nil && cycle.Common.Status != "ready" {
			unknown := result.Invocation != nil && (result.Invocation.State == model.ClientHistoryInvocationUnknown || result.Invocation.State == model.ClientHistoryInvocationDispatched)
			cycle, err = cycle.WithFailure(false, unknown)
			if err != nil {
				return
			}
		}
	}
	packet, err := sealClientHistoryPacket(info.UserId, state.key, cycle)
	if err != nil {
		publishClientCommonInline(c, info, state, raw, stream)
		return
	}
	if clientHistoryDetachedCommon(c) {
		state.transform.receipt = clientHistoryDeliveryReceipt(cycle, packet)
	}
	var events [][]byte
	if state.commonCapture != nil && state.commonCapture.ValidateReadableTerminal(state.cycle, raw) == nil {
		events, _ = state.transform.ReleaseCommon(packet, model.PoolStageDigest(raw))
	} else {
		events, _ = state.transform.Release(packet, model.PoolStageDigest(raw))
	}
	state.finalized = true
	openai.PublishClientHistoryResponse(c, events, stream)
}

// Called only after the parent's original successful settlement. It keeps the
// frozen source identity and every readable terminal item; it cannot claim a
// native result, invent summary usage, or dispatch any additional generation.
func publishClientCommonInline(c *gin.Context, info *relaycommon.RelayInfo, state *clientInlineHost, raw []byte, stream bool) {
	if state.commonCapture == nil || !state.transform.canPublish() {
		return
	}
	cycle, err := state.commonCapture.CompleteCycle(state.cycle, raw)
	if err != nil {
		if state.commonCapture.ValidateReadableTerminal(state.cycle, raw) == nil {
			events, _ := state.transform.ReleaseReadable(model.PoolStageDigest(raw))
			state.finalized = true
			openai.PublishClientHistoryResponse(c, events, stream)
		}
		return
	}
	packet, err := sealClientHistoryPacket(info.UserId, state.key, cycle)
	if err != nil {
		// Full readable coverage is proven, but no saved packet can be offered.
		// Omit the unusable new checkpoints and keep ordinary output unchanged.
		events, _ := state.transform.ReleaseReadable(model.PoolStageDigest(raw))
		state.finalized = true
		openai.PublishClientHistoryResponse(c, events, stream)
		return
	}
	events, _ := state.transform.ReleaseCommon(packet, model.PoolStageDigest(raw))
	state.finalized = true
	openai.PublishClientHistoryResponse(c, events, stream)
}

// Every failure/fallback path flushes already consumed original output. This
// cannot turn a failed ordinary request into a successful new compression.
func AbortClientInlineResponse(c *gin.Context, info *relaycommon.RelayInfo) {
	state := clientInlineState(c, info)
	if state == nil {
		abortClientRebindResponse(c, info)
		return
	}
	state.finalized = true
	openai.PublishClientHistoryResponse(c, state.transform.Abort(), state.transform.stream)
}
