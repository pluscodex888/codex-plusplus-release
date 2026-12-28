package relay

import (
	"crypto/sha256"
	"fmt"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/contextcompact"
	"github.com/QuantumNous/new-api/pkg/errorregression"
	"github.com/QuantumNous/new-api/pkg/responsescompat"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

// Unlike desktop-owned markers, a provider checkpoint may still be valid for
// GPT. Its shape or missing local witness cannot authorize a lossy GPT request.
func nativeHistoryGapDestinationNeedsPortable(info *relaycommon.RelayInfo, body []byte) bool {
	if info == nil || info.ChannelMeta == nil {
		return false
	}
	for _, candidate := range responseTargetModels(info, body) {
		name := strings.ToLower(strings.TrimSpace(candidate))
		if contextcompact.SupportsModel(name) {
			return true
		}
		if strings.HasPrefix(name, "gpt-") || strings.HasPrefix(name, "chatgpt-") || name == "o1" || strings.HasPrefix(name, "o1-") || name == "o3" || strings.HasPrefix(name, "o3-") || name == "o4" || strings.HasPrefix(name, "o4-") {
			return false
		}
	}
	return false
}

func degradeNativeHistoryGaps(c *gin.Context, info *relaycommon.RelayInfo, admission *contextSummaryAdmission, snapshot *model.ContextSummarySnapshot, original, prepared []byte) ([]byte, bool, error) {
	if !nativeHistoryGapDestinationNeedsPortable(info, prepared) {
		return prepared, false, nil
	}
	indexes := []int{}
	for index, item := range gjson.GetBytes(prepared, "input").Array() {
		if responsescompat.RecognizedNativeHistoryGapItem([]byte(item.Raw)) {
			indexes = append(indexes, index)
		}
	}
	if len(indexes) == 0 {
		return prepared, false, nil
	}
	if c == nil || c.Request == nil || info.UserId <= 0 || admission == nil || admission.store == nil || admission.cipher == nil || snapshot == nil || admission.scope.OwnerUserID != info.UserId || admission.scope.SessionID == "" || admission.scope.SessionID != contextSummarySessionID(c) || admission.epoch != snapshot.LifecycleEpoch || admission.branch != contextSummaryBranch {
		return nil, false, model.ErrContextSummaryConflict
	}
	gaps, err := service.QualifyNativeHistoryGaps(c.Request.Context(), admission.store, admission.cipher, admission.scope, admission.branch, snapshot, []byte(gjson.GetBytes(prepared, "input").Raw), indexes)
	if err != nil {
		return nil, false, err
	}
	projection, err := responsescompat.ProjectNativeHistoryGaps(prepared, gaps)
	if err != nil {
		return nil, false, err
	}
	if len(projection.Indexes) == 0 {
		return prepared, false, nil
	}
	// Preserve the intact ingress, including fields omitted by DTO conversion.
	// Removed fragments and positions refer to the prepared attempt and are
	// saved separately; the authenticated source revision is recorded below.
	if storage, readErr := common.GetBodyStorage(c); readErr == nil {
		if ingress, readErr := storage.Bytes(); readErr == nil && gjson.ValidBytes(ingress) && gjson.GetBytes(ingress, "input").IsArray() {
			original = ingress
		}
	}
	scopeDigest := fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%d\x00%s\x00%s", admission.scope.OwnerUserID, admission.scope.SessionID, admission.branch))))
	metadata := errorregression.DegradationMetadata{
		RequestID: info.RequestId, Model: info.UpstreamModelName, Channel: strconv.Itoa(info.ChannelId),
		Stage: "context_native_history_degradation", Reason: "authenticated_native_history_source_miss", Scope: scopeDigest,
		SourceRevision: snapshot.Revision, SourceEpoch: snapshot.LifecycleEpoch,
		RemovedIndexes: projection.Indexes, Fragments: projection.Fragments,
	}
	if metadata.Model == "" {
		metadata.Model = info.OriginModelName
	}
	receipt, err := errorregression.RecordDegradation(c.Request.Context(), "context_native_history_degraded", original, projection.Body, metadata)
	if err != nil {
		return nil, false, fmt.Errorf("%w: native history degradation evidence could not be persisted", responsescompat.ErrHistoryUnavailable)
	}
	// Persist first, then fence the exact authority once more before handoff.
	// A concurrent replacement leaves a useful pending archive, never permission
	// to send a projection based on a different owner's/lifecycle's source.
	current, err := admission.store.Metadata(c.Request.Context(), admission.scope, admission.branch)
	if err != nil {
		return nil, false, err
	}
	if current.ID != snapshot.ID || current.ScopeKey != snapshot.ScopeKey || current.BranchKey != snapshot.BranchKey || current.LifecycleEpoch != snapshot.LifecycleEpoch || current.Revision != snapshot.Revision || current.SourceDigest != snapshot.SourceDigest {
		return nil, false, model.ErrContextSummaryConflict
	}
	c.Set("codexpp_history_projection", true)
	c.Writer.Header().Del("X-AiOpenTool-Compaction-Recovery")
	// Do not register a readable/native-completed proof or change admission.input.
	if raw, marshalErr := common.Marshal(map[string]any{"event": "channel_history_conversion", "action": "native_history_gap_archived", "request_id": info.RequestId, "regression_id": receipt.ID, "regression_indexed": receipt.Indexed, "source_revision": snapshot.Revision, "source_epoch": snapshot.LifecycleEpoch, "input_indexes": projection.Indexes, "model_requests": 0}); marshalErr == nil {
		logger.LogInfo(c, string(raw))
	}
	return projection.Body, true, nil
}
