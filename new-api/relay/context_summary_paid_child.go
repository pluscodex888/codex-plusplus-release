package relay

import (
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

// Each lane supplies its own durable invocation and protocol. Only authenticated
// admission is inherited; no parent billing owner or completion proof is reused.
func newContextSummaryPaidChild(c *gin.Context, parent *relaycommon.RelayInfo, requestID string) (*gin.Context, *relaycommon.RelayInfo, *contextSummaryDispatch) {
	child := c.Copy()
	clearPrivateHistoryContext(child)
	child.Request = c.Request.Clone(c.Request.Context())
	child.Set(contextCompactionPrivateRound, true)
	state := &contextSummaryDispatch{}
	child.Set(contextSummaryDispatchKey, state)
	common.SetContextKey(child, common.RequestIdKey, requestID)
	next := *parent
	if parent.ChannelMeta != nil {
		channel := *parent.ChannelMeta
		next.ChannelMeta = &channel
	}
	next.RequestId, next.Billing = requestID, nil
	next.BillingReference, next.BillingSource = "", ""
	next.FinalPreConsumedQuota, next.SubscriptionId, next.SubscriptionPlanId = 0, 0, 0
	next.SubscriptionPreConsumed, next.SubscriptionPostDelta = 0, 0
	next.SubscriptionAmountTotal, next.SubscriptionAmountUsedAfterPreConsume = 0, 0
	next.SubscriptionPlanTitle = ""
	next.PriceData, next.TieredBillingSnapshot, next.BillingRequestInput = types.PriceData{}, nil, nil
	next.PoolRoutingActive, next.PoolAssistantEnvelope = false, false
	next.PoolRequestedPool, next.PoolRequestedProvider, next.PoolRequestedModel, next.PoolPlanRevision = "", "", "", ""
	next.PoolActualPool, next.PoolActualProvider, next.PoolActualModel, next.PoolUpstreamModel, next.PoolBillingModel = "", "", "", "", ""
	next.PoolStageIndex = -1
	next.ContextSummaryResponseObserver, next.ServerWebUsageCollector = nil, nil
	next.ClientHistoryResponse = nil
	next.IsStream, next.DisablePing, next.SmartSchedulingActive = false, true, false
	next.SmartSchedulingProbe, next.SmartSchedulingFrom, next.GLMGatewayPrivateRound = false, "", false
	next.ForcePreConsume, next.SynchronousTokenBilling = true, true
	next.StartTime, next.FirstResponseTime = time.Now(), time.Time{}
	next.RetryIndex, next.LastError = 0, nil
	return child, &next, state
}

type contextSummarySettlementObserver struct {
	relaycommon.BillingSettler
	called bool
	err    error
}

func (o *contextSummarySettlementObserver) Settle(quota int) error {
	o.called = true
	o.err = o.BillingSettler.Settle(quota)
	return o.err
}

// The existing price/usage calculation stays authoritative. The label only
// identifies which independently reserved lane produced this measured usage.
func settleContextSummaryChildUsage(c *gin.Context, info *relaycommon.RelayInfo, usage *dto.Usage, lane string) error {
	labels := []string{lane + " context compaction"}
	if service.IsPoolStageRelay(info) {
		service.PostTextConsumeQuota(c, info, usage, labels)
		return service.CompletePoolStageRelay(info)
	}
	if info.Billing == nil {
		if !info.PriceData.FreeModel {
			return errors.New(lane + " child billing owner missing")
		}
		service.PostTextConsumeQuota(c, info, usage, labels)
		return nil
	}
	owner := info.Billing
	observer := &contextSummarySettlementObserver{BillingSettler: owner}
	info.Billing = observer
	defer func() { info.Billing = owner }()
	service.PostTextConsumeQuota(c, info, usage, labels)
	if !observer.called {
		return errors.New(lane + " child settlement was not observed")
	}
	return observer.err
}
