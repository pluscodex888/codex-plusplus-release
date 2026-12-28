package relay

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/errorregression"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// This is a no-reuse decision, not an authorization to remove opaque history,
// restore omitted messages, replay tools or publish a new summary revision.
func recordContextSummaryHistoryDecision(c *gin.Context, info *relaycommon.RelayInfo, admission *contextSummaryAdmission, body []byte, decision service.ContextSummaryHistoryDecision) error {
	if c == nil || c.Request == nil || info == nil || admission == nil ||
		info.UserId <= 0 || admission.scope.OwnerUserID != info.UserId ||
		admission.scope.SessionID == "" || admission.scope.SessionID != contextSummarySessionID(c) ||
		admission.branch != contextSummaryBranch {
		return model.ErrContextSummaryConflict
	}
	fragment, err := common.Marshal(struct {
		Reason               string `json:"reason"`
		DifferenceIndexes    []int  `json:"difference_indexes"`
		ComparedSourceBase64 string `json:"compared_source_base64"`
	}{
		Reason: decision.Reason, DifferenceIndexes: decision.DifferenceIndexes,
		ComparedSourceBase64: base64.StdEncoding.EncodeToString(decision.ComparedSource),
	})
	if err != nil {
		return fmt.Errorf("context_summary_decision_evidence_unavailable: %w", err)
	}
	scope := fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%d\x00%s\x00%s",
		admission.scope.OwnerUserID, admission.scope.SessionID, admission.branch))))
	actualModel, channel := info.OriginModelName, ""
	if info.ChannelMeta != nil {
		if info.UpstreamModelName != "" {
			actualModel = info.UpstreamModelName
		}
		channel = strconv.Itoa(info.ChannelId)
	}
	_, err = errorregression.RecordDegradation(c.Request.Context(), "context_summary_source_mismatch", body, body, errorregression.DegradationMetadata{
		RequestID: info.RequestId, Model: actualModel, Channel: channel,
		Stage: "context_summary_history", Reason: decision.Reason, Scope: scope,
		SourceRevision: decision.SourceRevision, SourceEpoch: decision.SourceEpoch,
		Disposition: errorregression.AuxiliarySourceIgnored, EvidenceFormat: "rendered_request",
		Fragments: []json.RawMessage{fragment},
	})
	if err != nil {
		return &contextSummaryDecisionEvidenceError{cause: err}
	}
	return nil
}
