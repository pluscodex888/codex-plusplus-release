package relay

import (
	"encoding/json"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/contextcompact"
	"github.com/QuantumNous/new-api/pkg/errorregression"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
)

// The rejected auxiliary result is never substituted into the client input.
// All bodies below belong only to the existing private, bounded 72-hour archive;
// the public index receives static codes and authenticated request correlation.
func recordClientCommonFailure(c *gin.Context, parent *relaycommon.RelayInfo, cycle contextcompact.ClientCycle, spec clientCommonWriteSpec, claim *model.ClientHistoryInvocation, planned []byte, round ContextSummaryCommonPaidRoundResult, candidate []byte, codes []string) error {
	adopted := claim.Result.State == model.ClientHistoryInvocationSucceeded
	reason := "common_result_rejected_input_unchanged"
	if adopted {
		reason = "common_candidate_repaired_input_unchanged"
	}
	body, err := common.Marshal(map[string]any{"input": cycle.Common.Items})
	if err != nil {
		return err
	}
	format := "rendered_request"
	if storage, storageErr := common.GetBodyStorage(c); storageErr == nil {
		if raw, readErr := storage.Bytes(); readErr == nil && len(raw) > 0 {
			body, format = raw, "exact_request"
		}
	}
	fragment, err := common.Marshal(map[string]any{
		"schema": "aiot.client-common-failure.v1", "parent_request_id": parent.RequestId,
		"invocation_id": claim.RequestID, "cycle_id": cycle.ID, "source_sha256": cycle.SourceSHA256,
		"source_quality": spec.SourceQuality, "frozen_common_items": cycle.Common.Items,
		"planned_request_sha256": claim.PlannedRequestSHA, "planned_request_base64": planned,
		"delivery_sha256": claim.DeliverySHA, "invocation_state": claim.State,
		"accepted_response_base64": round.RawResponse, "response_text_base64": round.Text,
		"checked_candidate_base64": candidate, "failure_codes": codes,
		"attempted": round.Attempted, "dispatched": round.Dispatched, "billing_confirmed": round.BillingConfirmed,
		"usage": round.Usage, "producer": round.Producer,
		"native_status": cycle.Native.Status, "native_output_sha256": cycle.Native.OutputSHA256,
		"current_input_unchanged": true, "common_result_adopted": adopted,
	})
	if err != nil {
		return err
	}
	scope, err := common.Marshal([]any{spec.Scope.OwnerUserID, spec.Scope.SessionID, cycle.Scope.Branch, cycle.Scope.Epoch})
	if err != nil {
		return err
	}
	actualModel, channel := parent.OriginModelName, ""
	if parent.ChannelMeta != nil {
		channel = strconv.Itoa(parent.ChannelId)
	}
	if round.Info != nil && round.Info.ChannelMeta != nil {
		channel = strconv.Itoa(round.Info.ChannelId)
		if round.Info.UpstreamModelName != "" {
			actualModel = round.Info.UpstreamModelName
		}
	}
	if round.Producer.Kind == "signed_pool_receipt" {
		actualModel = round.Producer.UpstreamModel
		if actualModel == "" {
			actualModel = round.Producer.ActualModel
		}
	}
	// Bind to the outer recorder, with the independent child ID in the immutable
	// fragment. RecordDegradation deduplicates these bytes and does not reset
	// review state/TTL; invocation ownership also prevents retry re-generation.
	_, err = errorregression.RecordDegradation(c.Request.Context(), codes[0], body, body, errorregression.DegradationMetadata{
		RequestID: parent.RequestId, Model: actualModel, Channel: channel, Provider: round.Producer.ProviderID,
		Stage: "context_client_common", Reason: reason,
		Scope: model.PoolStageDigest(scope), SourceRevision: cycle.Boundary.Revision, SourceEpoch: cycle.Scope.Epoch,
		Disposition: errorregression.AuxiliarySourceIgnored, EvidenceFormat: format, Fragments: []json.RawMessage{fragment},
	})
	return err
}
