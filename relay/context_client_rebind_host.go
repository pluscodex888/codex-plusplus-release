package relay

import (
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

const clientRebindHostKey = "context_client_native_rebind_host_v5"

// The observer learns an account mismatch only from a completed, settled
// ordinary request. Its authenticated intent travels with all client input.
// Only an independent compact request may obtain the durable derivative
// invocation. Ordinary requests preserve the intent and current carry without
// interpreting a cache miss as permission for another paid generation.
type clientRebindHost struct {
	owner     *gin.Context
	info      *relaycommon.RelayInfo
	cycle     contextcompact.ClientCycle
	transform *clientInlineResponseTransform
	key       []byte
	evidence  service.ClientHistoryNativeEvidence
	packet    contextcompact.Object
	settled   bool
	finalized bool
}

func clientRebindHostState(c *gin.Context, info *relaycommon.RelayInfo) *clientRebindHost {
	if c == nil || info == nil {
		return nil
	}
	value, _ := c.Get(clientRebindHostKey)
	state, _ := value.(*clientRebindHost)
	if state == nil || state.owner != c || state.info != info || state.finalized {
		return nil
	}
	return state
}

func installClientRebindResponse(c *gin.Context, info *relaycommon.RelayInfo, request *dto.OpenAIResponsesRequest) {
	// Carry readers must precede writers during a rolling deployment. This is
	// separate from the administrator's default-on GPT dual-lane setting.
	if os.Getenv("CONTEXT_SUMMARY_CLIENT_NATIVE_REBIND_ENABLED") != "true" || c == nil || c.Request == nil || info == nil || request == nil ||
		info.ClientHistoryResponse != nil || info.ServerWebUsageCollector != nil ||
		c.GetBool(contextCompactionPrivateRound) || c.GetBool(contextCompactionNativeRound) || clientHistoryExplicitRequest(info.Request) {
		return
	}
	route := clientHistoryNativeRoute(info, request)
	admission := clientHistoryState(c)
	if !route.GPT || admission == nil || admission.err != nil {
		return
	}
	cycle, ok, err := admission.view.CarriedCycle()
	if err != nil || !ok || cycle.Common.Status != "ready" || cycle.Native.Status != "ready" ||
		cycle.NativeRebind != nil && cycle.NativeRebind.Status != "intent" {
		return
	}
	key, err := model.LoadContextCompactionKey(c.Request.Context())
	if err != nil {
		return
	}
	transform, err := newClientInlineResponseTransform(c.Request.Context(), info.UserId, cycle.Scope)
	if err != nil {
		return
	}
	transform.allowPlain = true
	state := &clientRebindHost{owner: c, info: info, cycle: cycle, key: key, transform: transform}
	scope := model.ContextSummaryScope{OwnerUserID: admission.ownerID, SessionID: admission.sessionID}
	transform.canPublish = func() bool {
		current, readErr := model.NewClientHistoryMetadataStore(model.DB, nil).Read(c.Request.Context(), scope)
		return clientHistoryPublicationError(c, admission, info.UserId, cycle.Scope, current, readErr) == nil
	}
	if cycle.NativeRebind != nil {
		// Preserve the existing intent together with this request's complete
		// carry. Only tryResponsesWithClientRebindCompact may dispatch it.
		state.packet, err = sealClientRebindView(info.UserId, key, admission.view, *cycle.NativeRebind)
		if err != nil {
			return // Packet capacity does not interrupt the ordinary answer.
		}
	}
	c.Set(clientRebindHostKey, state)
	info.ClientHistoryResponse = transform
}

func sealClientRebindView(owner int, key []byte, view contextcompact.ClientHistoryView, slot contextcompact.ClientNativeRebind) (contextcompact.Object, error) {
	packet, err := view.WithNativeRebind(slot)
	if err != nil {
		return nil, err
	}
	wire, err := (contextcompact.Codec{Key: key}).SealClientHistoryPacket(owner, packet)
	if err != nil {
		return nil, err
	}
	raw, err := common.Marshal([]contextcompact.Object{wire})
	if err != nil || len(raw) > clientHistoryInputMaxBytes {
		return nil, contextcompact.ErrClientCycleConflict
	}
	return wire, nil
}

func observeClientRebindDelivery(c *gin.Context, info *relaycommon.RelayInfo, evidence service.ClientHistoryNativeEvidence, raw []byte) {
	state, admission := clientRebindHostState(c, info), clientHistoryState(c)
	if state == nil || admission == nil || evidence.RequestID != info.RequestId || evidence.DeliverySHA != model.PoolStageDigest(raw) {
		return
	}
	readable, err := admission.view.History(false, false)
	if err != nil || len(projectClientNativeWindow(c, info, raw, readable, readable)) == 0 {
		return // A selected native or edited input is not a readable-cache miss.
	}
	state.evidence = evidence
}

func observeClientRebindSettlement(c *gin.Context, info *relaycommon.RelayInfo) func() {
	state := clientRebindHostState(c, info)
	if state == nil || service.IsPoolStageRelay(info) {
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

func finalizeClientRebindResponse(c *gin.Context, info *relaycommon.RelayInfo) {
	state := clientRebindHostState(c, info)
	if state == nil {
		return
	}
	defer abortClientRebindResponse(c, info)
	raw, stream, ready := state.transform.PendingResponse()
	if !ready || !state.transform.canPublish() {
		return
	}
	_, output, err := clientInlineTerminal(raw)
	if err != nil {
		return
	}
	for _, item := range output {
		if item["type"] == "compaction" {
			return // A real new native cycle owns its own boundary, never this carry.
		}
	}
	if service.IsPoolStageRelay(info) {
		if service.CompletePoolStageRelay(info) != nil {
			return
		}
	} else if !state.settled {
		return
	}
	packet := state.packet
	if packet == nil && state.cycle.NativeRebind == nil {
		var evidence service.ClientHistoryNativeEvidence
		if service.IsPoolStageRelay(info) {
			// The gateway bearer is not the remote account. Adopt only the
			// final signed output joined to its settled Pool request/stage.
			proof, ok := service.ClientHistoryPoolNativeReceipt(c, info, raw)
			if !ok || proof.Selected != "common" {
				return
			}
			readable, readErr := clientHistoryState(c).view.History(false, false)
			var input []contextcompact.Object
			if readErr != nil || common.DecodeJsonStrict(proof.Input, &input) != nil {
				return
			}
			body, bodyErr := common.Marshal(struct {
				Input []contextcompact.Object `json:"input"`
			}{input})
			if bodyErr != nil || len(projectClientNativeWindow(c, info, body, readable, readable)) == 0 {
				return // A signed but different input cannot create this intent.
			}
			evidence = service.ClientHistoryNativeEvidence{RequestID: proof.RequestID, DeliverySHA: proof.IngressSHA, Domain: proof.Domain}
		} else {
			var ok bool
			evidence, ok = service.ClientHistoryNativeCredentialEvidence(c, info.RequestId)
			if !ok || evidence != state.evidence {
				return
			}
		}
		slot, createErr := contextcompact.NewClientNativeRebind(state.cycle, contextcompact.ClientNativeRebindObservation{
			RequestID: evidence.RequestID, DeliverySHA256: evidence.DeliverySHA, NativeDomain: evidence.Domain,
		})
		if createErr != nil {
			return
		}
		packet, err = sealClientRebindView(info.UserId, state.key, clientHistoryState(c).view, slot)
		if err != nil {
			return
		}
	}
	if packet == nil {
		return
	}
	events, _ := state.transform.Release(packet, model.PoolStageDigest(raw))
	state.finalized = true
	openai.PublishClientHistoryResponse(c, events, stream)
}

func abortClientRebindResponse(c *gin.Context, info *relaycommon.RelayInfo) {
	state := clientRebindHostState(c, info)
	if state == nil {
		return
	}
	state.finalized = true
	openai.PublishClientHistoryResponse(c, state.transform.Abort(), state.transform.stream)
}
