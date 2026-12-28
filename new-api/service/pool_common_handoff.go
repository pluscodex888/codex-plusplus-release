package service

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/poolwire"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
)

// PoolCommonSummaryHandoff derives a private common-summary parent only from
// this native invocation's settled, signed failure receipt. The target is the
// layer already authorized by the configured plan, not a newly selected model.
// The original owner, receipt and parent request remain immutable.
func PoolCommonSummaryHandoff(parent *relaycommon.RelayInfo) (*relaycommon.RelayInfo, error) {
	if !IsPoolStageRelay(parent) || !isPoolNativeCompact(parent) {
		return nil, model.ErrPoolStageConflict
	}
	owner := parent.Billing.(*PoolStageBillingSettler)
	owner.mu.Lock()
	original, manifest := owner.request, owner.admissionManifest
	owner.mu.Unlock()
	stored, err := model.GetPoolStageRequest(parent.RequestId)
	if err != nil {
		return nil, err
	}
	stage, err := model.GetPoolBillingStage(parent.RequestId, stored.CurrentStage)
	if err != nil {
		return nil, err
	}
	return poolCommonSummaryHandoff(parent, original, stored, stage, manifest)
}

func poolCommonSummaryHandoff(parent *relaycommon.RelayInfo, original, stored model.PoolStageRequest, stage model.PoolBillingStage, manifest *poolManifestSnapshot) (*relaycommon.RelayInfo, error) {
	bad := model.ErrPoolStageConflict
	if manifest == nil || parent.RequestId != original.RequestID || stored.RequestID != original.RequestID ||
		stored.UserID != parent.UserId || stored.TokenID != parent.TokenId || original.UserID != stored.UserID || original.TokenID != stored.TokenID ||
		stored.RequestDigest == "" || stored.RequestDigest != original.RequestDigest || stored.PlanRevision != original.PlanRevision ||
		manifest.manifest.RuntimeRevision != stored.PlanRevision || stage.RequestID != stored.RequestID || stage.StageIndex != stored.CurrentStage ||
		stage.State != "refunded" || stage.OutputCommitted || stage.UsagePending || stage.ActualPool != "virtual" ||
		stage.ProviderID == "" || stage.ActualModel == "" || stage.UpstreamModel == "" || stage.ReceiptDigest == "" ||
		model.PoolStageDigest([]byte(stage.ReceiptJSON)) != stage.ReceiptDigest {
		return nil, bad
	}
	// These rows are written only after signature and billing validation. Bind
	// every dispatch identity again; a public error string alone is insufficient.
	var receipt poolwire.Claims
	if common.DecodeJsonStrict([]byte(stage.ReceiptJSON), &receipt) != nil || receipt.Kind != "receipt" || receipt.Outcome != "failure" ||
		receipt.OutputCommitted || receipt.RequestID != stored.RequestID || receipt.RequestDigest != stored.RequestDigest ||
		receipt.PlanRevision != stored.PlanRevision || receipt.StageIndex != stage.StageIndex || receipt.Nonce != stage.Nonce ||
		receipt.BillingReference != stage.BillingReference || string(receipt.ActualPool) != stage.ActualPool ||
		receipt.ProviderID != stage.ProviderID || receipt.ActualModel != stage.ActualModel || receipt.UpstreamModel != stage.UpstreamModel {
		return nil, bad
	}
	entry, ok := poolManifestEntryForModel(manifest, stage.ActualModel)
	if !ok || entry.Pool != poolwire.Virtual {
		return nil, bad
	}
	var authorization poolRequestAuthorization
	if common.DecodeJsonStrict([]byte(original.AuthorizationJSON), &authorization) != nil {
		return nil, bad
	}
	authorization.ExactTarget = &poolwire.ExactTarget{ProviderID: stage.ProviderID, UpstreamModel: stage.UpstreamModel}
	authorization.SessionFallback = nil
	authorization.SessionKey = ""
	raw, err := common.Marshal(authorization)
	if err != nil {
		return nil, err
	}
	request := original
	request.AuthorizationJSON = string(raw)
	request.RequestedPool, request.RequestedProvider, request.RequestedModel = string(entry.Pool), entry.Provider, stage.ActualModel
	request.AllowCrossPool = false
	next := *parent
	next.OriginModelName = stage.ActualModel
	next.PoolRequestedPool, next.PoolRequestedProvider, next.PoolRequestedModel = request.RequestedPool, request.RequestedProvider, request.RequestedModel
	next.PoolActualProvider, next.PoolUpstreamModel = stage.ProviderID, stage.UpstreamModel
	next.Billing = &PoolStageBillingSettler{request: request, info: &next, stage: -1, admissionManifest: manifest}
	return &next, nil
}
