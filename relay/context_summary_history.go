package relay

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/contextsummary"
	"github.com/QuantumNous/new-api/pkg/errorregression"
	"github.com/QuantumNous/new-api/pkg/responsescompat"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// contextSummaryProjectionRetryAllowed only treats a same-lifecycle source or
// summary revision change as a transient admission race. A lifecycle change
// means a different session epoch and must remain a hard conflict; an unchanged
// snapshot means the conflict came from provenance validation and must also
// remain a hard conflict.
func contextSummaryProjectionRetryAllowed(previous, current *model.ContextSummarySnapshot) bool {
	if previous == nil || current == nil || previous.LifecycleEpoch != current.LifecycleEpoch {
		return false
	}
	if current.Revision < previous.Revision || current.SummaryRevision < previous.SummaryRevision || current.SummarySourceRevision < previous.SummarySourceRevision {
		return false
	}
	if current.Revision == previous.Revision && current.SourceDigest != previous.SourceDigest {
		return false // Same-version bytes cannot change under the source CAS contract.
	}
	return current.Revision > previous.Revision || current.SummaryRevision > previous.SummaryRevision || current.SummarySourceRevision > previous.SummarySourceRevision
}

func destinationContextSummaryProjectionSpec(info *relaycommon.RelayInfo, snapshot *model.ContextSummarySnapshot) (model.ContextSummaryProjectionSpec, bool) {
	if info == nil || snapshot == nil {
		return model.ContextSummaryProjectionSpec{}, false
	}
	channelNumber := info.ChannelId
	if channelNumber <= 0 && info.ChannelMeta != nil {
		channelNumber = info.ChannelMeta.ChannelId
	}
	if channelNumber <= 0 {
		return model.ContextSummaryProjectionSpec{}, false
	}
	providerID := "channel:" + strconv.Itoa(channelNumber)
	channelID := providerID
	modelName := ""
	wire := "responses"
	modelName = info.UpstreamModelName
	if modelName == "" {
		modelName = info.OriginModelName
	}
	wire = fmt.Sprintf("api:%d/relay:%s", info.ApiType, info.GetFinalRequestRelayFormat())
	recipe := sha256.Sum256([]byte(providerID + "\x00" + channelID + "\x00" + modelName + "\x00" + wire + "\x00" + contextsummary.SchemaVersion))
	return model.ContextSummaryProjectionSpec{
		Branch:                contextSummaryBranch,
		LifecycleEpoch:        snapshot.LifecycleEpoch,
		DestinationProviderID: providerID,
		DestinationChannelID:  channelID,
		DestinationModel:      modelName,
		WireProtocol:          wire,
		Schema:                contextsummary.SchemaVersion,
		RecipeDigest:          hex.EncodeToString(recipe[:]),
		SourceRevision:        snapshot.Revision,
		SourceDigest:          snapshot.SourceDigest,
		SummaryRevision:       snapshot.SummaryRevision,
		SummarySourceRevision: snapshot.SummarySourceRevision,
		State:                 "ready",
	}, true
}

// contextSummaryDestinationOwnsOpaque reports ownership only when the
// published summary has an authenticated producer receipt for the selected
// channel. The second return value distinguishes an unknown owner from a
// known foreign owner; unknown ownership must remain a no-op.
func contextSummaryDestinationOwnsOpaque(c *gin.Context, admission *contextSummaryAdmission, info *relaycommon.RelayInfo, snapshot *model.ContextSummarySnapshot) (same, known bool, err error) {
	if c == nil || admission == nil || admission.store == nil || snapshot == nil || snapshot.PublishedInvocationID == "" || info == nil {
		return false, false, nil
	}
	channelNumber := info.ChannelId
	if channelNumber <= 0 && info.ChannelMeta != nil {
		channelNumber = info.ChannelMeta.ChannelId
	}
	if channelNumber <= 0 {
		return false, false, nil
	}
	invocation, err := admission.store.Invocation(c.Request.Context(), admission.scope, snapshot.PublishedInvocationID)
	if errors.Is(err, model.ErrContextSummaryNotFound) {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	provider := invocation.Producer.ProviderID
	if provider == "" {
		provider = invocation.Provider
	}
	if provider == "" {
		return false, false, nil
	}
	return provider == strconv.Itoa(channelNumber), true, nil
}

func projectCompletedConversationHistory(c *gin.Context, info *relaycommon.RelayInfo, body []byte) ([]byte, error) {
	return projectCompletedConversationHistoryWithPlaintextEligibility(c, info, body, false)
}

// The normal GPT wire boundary may check known plaintext reasoning for
// readability before projection. Existing entry points retain their original
// eligibility, including the canonical raw envelope and other destinations.
func projectCompletedConversationHistoryWithPlaintextEligibility(c *gin.Context, info *relaycommon.RelayInfo, body []byte, allowPlaintext bool) ([]byte, error) {
	if c == nil || c.Request == nil || info == nil {
		return body, nil
	}
	if expanded, _, handled, err := expandClientHistory(c, info.UserId, body); handled {
		return expanded, err
	}
	var importErr error
	body, importErr = projectImportedClientCheckpoints(c, info, body)
	if importErr != nil {
		return nil, importErr
	}
	value, exists := c.Get(contextSummaryAdmissionKey)
	admission, ok := value.(*contextSummaryAdmission)
	if !exists {
		if hasClientOwnedCompaction(body) {
			return degradeClientCheckpointHistory(c, info, body, body, nil, nil, "no_server_source_available")
		}
		return body, nil
	}
	if !ok || admission == nil || admission.scope.OwnerUserID != info.UserId || admission.scope.SessionID != contextSummarySessionID(c) {
		if hasClientOwnedCompaction(body) {
			return nil, model.ErrContextSummaryConflict
		}
		return body, nil
	}
	if admission.snapshot == nil {
		if !hasClientOwnedCompaction(body) {
			return body, nil
		}
		// A fresh admitted session has no completed source yet. Only an explicit
		// NotFound result can authorize that conclusion; database/epoch/owner
		// failures must not be reclassified as an unreadable checkpoint.
		if !errors.Is(admission.snapshotReadError, model.ErrContextSummaryNotFound) || admission.store == nil || admission.epoch <= 0 {
			if admission.snapshotReadError != nil {
				return nil, admission.snapshotReadError
			}
			return nil, model.ErrContextSummaryConflict
		}
		before, readErr := admission.store.Session(c.Request.Context(), admission.scope)
		if readErr != nil {
			return nil, readErr
		}
		if before.LifecycleEpoch != admission.epoch {
			return nil, model.ErrContextSummaryConflict
		}
		current, readErr := admission.store.Current(c.Request.Context(), admission.scope, admission.branch)
		if errors.Is(readErr, model.ErrContextSummaryNotFound) {
			// Current's join can also miss after an epoch change. Verify the
			// lifecycle again, and reject a concurrent mutation rather than
			// deleting history based on a stale absence observation.
			after, sessionErr := admission.store.Session(c.Request.Context(), admission.scope)
			if sessionErr != nil {
				return nil, sessionErr
			}
			if after.LifecycleEpoch != admission.epoch || after.MutationSequence != before.MutationSequence {
				return nil, model.ErrContextSummaryConflict
			}
			return degradeClientCheckpointHistory(c, info, body, body, admission, nil, "no_completed_server_source")
		}
		if readErr != nil {
			return nil, readErr
		}
		if current == nil || current.LifecycleEpoch != admission.epoch {
			return nil, model.ErrContextSummaryConflict
		}
		// A preceding completion arrived after admission. Read from that actual
		// source, while retaining admission's original revision for finalization
		// CAS so this attempt cannot overwrite the concurrent completion.
		c.Set(historyProjectionSnapshotKey, historyProjectionSnapshot{admission, current})
		// The earlier response-observer binding saw no snapshot. Bind the
		// newly observed source's signed portable view without changing the
		// original admission used for completion CAS.
		portableAdmission := *admission
		portableAdmission.snapshot = current
		bindNativeCheckpointPortableRequest(c, &portableAdmission)
	}
	input := gjson.GetBytes(body, "input")
	opaque := false
	for _, item := range input.Array() {
		opaque = opaque || item.Get("encrypted_content").String() != "" || item.Get("encrypted_reasoning").String() != ""
	}
	if !input.IsArray() {
		return body, nil
	}
	if !opaque {
		// Readable input still needs the no-reuse decision when an authenticated
		// supplemental prefix differs. Keep this branch separate from opaque
		// recovery, native checkpoint conversion and destination projection.
		// The service validates scope/epoch/source before exposing old material
		// to the durable observer; it cannot change this delivery copy.
		var request dto.OpenAIResponsesRequest
		if common.ValidateJSONNoDuplicateObjectKeys(body) != nil || common.Unmarshal(body, &request) != nil {
			// This observer does not add a new dependency to incomplete input.
			// Its existing continuation/recovery path retains responsibility.
			return body, nil
		}
		if !contextSummarySelfContainedInput(&request) {
			if !allowPlaintext {
				return body, nil
			}
			// A fully understood GPT plaintext-reasoning item is readable, but
			// the conservative admission classifier only accepts message items.
			// Use a wire copy solely for that eligibility check. The comparison
			// below must still receive the original canonical input, so caller
			// edits remain visible and no transformed view gains source trust.
			readable, projectionErr := responsescompat.ProjectPlaintextReasoningForGPT(body, responseTargetModels(info, body)...)
			var readableRequest dto.OpenAIResponsesRequest
			if projectionErr != nil || bytes.Equal(readable, body) || common.Unmarshal(readable, &readableRequest) != nil ||
				!contextSummarySelfContainedInput(&readableRequest) {
				return body, nil
			}
		}
		var evidenceErr error
		out, compareErr := withCurrentHistorySnapshot(c, admission, func(snapshot *model.ContextSummarySnapshot) ([]byte, error) {
			_, _, err := service.ProjectContextSummaryHistory(c.Request.Context(), admission.store, admission.cipher,
				admission.scope, admission.branch, snapshot, []byte(input.Raw), func(decision service.ContextSummaryHistoryDecision) error {
					evidenceErr = recordContextSummaryHistoryDecision(c, info, admission, body, decision)
					return evidenceErr
				})
			if err != nil {
				return nil, err
			}
			return body, nil
		})
		if evidenceErr != nil {
			var diagnostic *contextSummaryDecisionEvidenceError
			if !errors.As(evidenceErr, &diagnostic) {
				return nil, evidenceErr
			}
			// No current input was changed. Optional diagnostic persistence is
			// not authority for this complete request and cannot reject it.
			if err := recordContextSummaryDiagnosticFailure(c, info.RequestId, "context_summary_history", diagnostic.cause); err != nil {
				return nil, err
			}
			return body, nil
		}
		if compareErr != nil {
			if err := recordUnavailableReadableHistory(c, info, admission, body, compareErr); err != nil {
				return nil, err
			}
			return body, nil
		}
		return out, nil
	}
	var usedSnapshot *model.ContextSummarySnapshot
	projected, err := withCurrentHistorySnapshot(c, admission, func(snapshot *model.ContextSummarySnapshot) ([]byte, error) {
		usedSnapshot = snapshot
		return projectCompletedConversationHistoryAtSnapshot(c, info, admission, snapshot, body)
	})
	if errors.Is(err, service.ErrNativeCheckpointBindingNotFound) && hasClientOwnedCompaction(body) {
		return degradeClientCheckpointHistory(c, info, body, projected, admission, usedSnapshot, "no_authenticated_binding")
	}
	return projected, err
}

// Only a complete, independently readable current request reaches this helper.
// An invalid or foreign *stored* bundle cannot authorize reuse, but it also
// cannot invalidate that current request. Do not expose/decrypt foreign source
// bytes while recording why this optional comparison was discarded.
func recordUnavailableReadableHistory(c *gin.Context, info *relaycommon.RelayInfo, admission *contextSummaryAdmission, body []byte, cause error) error {
	if c == nil || c.Request == nil || info == nil || info.UserId <= 0 || admission == nil ||
		admission.scope.OwnerUserID != info.UserId || admission.scope.SessionID != contextSummarySessionID(c) ||
		admission.scope.SessionID == "" || admission.branch != contextSummaryBranch {
		return model.ErrContextSummaryConflict
	}
	if c.Request.Context().Err() != nil {
		return c.Request.Context().Err()
	}
	if errors.Is(cause, context.Canceled) || errors.Is(cause, context.DeadlineExceeded) ||
		errors.Is(cause, model.ErrContextSummaryQuota) {
		return cause
	}
	causeType := "auxiliary_storage_unavailable"
	switch {
	case errors.Is(cause, service.ErrContextSummaryCipher):
		causeType = "stored_source_authentication_failed"
	case errors.Is(cause, model.ErrContextSummaryConflict):
		causeType = "stored_source_revision_unavailable"
	case errors.Is(cause, model.ErrContextSummaryInvalid):
		causeType = "stored_source_invalid"
	case errors.Is(cause, model.ErrContextSummaryNotFound):
		causeType = "stored_source_not_found"
	case errors.Is(cause, model.ErrContextSummaryExpired):
		causeType = "stored_source_expired"
	}
	revision, epoch := int64(0), admission.epoch
	if admission.snapshot != nil {
		revision, epoch = admission.snapshot.Revision, admission.snapshot.LifecycleEpoch
	}
	fragment, err := common.Marshal(map[string]any{
		"schema": "aiot.auxiliary-summary-decision.v1", "decision": errorregression.AuxiliarySourceIgnored,
		"read_stage": "history_source_compare", "cause_type": causeType,
		"source_material_available": false, "current_input_unchanged": true,
		"source_epoch": epoch, "source_revision": revision,
	})
	if err != nil {
		return fmt.Errorf("auxiliary_summary_evidence_unavailable: %w", err)
	}
	scope := fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%d\x00%s\x00%s",
		admission.scope.OwnerUserID, admission.scope.SessionID, admission.branch))))
	receipt, err := errorregression.RecordDegradation(c.Request.Context(), "auxiliary_summary_unavailable", body, body,
		errorregression.DegradationMetadata{
			RequestID: info.RequestId, Model: info.OriginModelName, Stage: "context_summary_history",
			Reason: causeType, Scope: scope, SourceEpoch: epoch, SourceRevision: revision,
			Disposition: errorregression.AuxiliarySourceIgnored, EvidenceFormat: "rendered_request",
			Fragments: []json.RawMessage{fragment},
		})
	if err != nil {
		return recordContextSummaryDiagnosticFailure(c, info.RequestId, "context_summary_history", err)
	}
	errorregression.Stage(c.Request.Context(), "context_summary_auxiliary_ignored", map[string]any{
		"evidence_id": receipt.ID, "indexed": receipt.Indexed, "read_stage": "history_source_compare",
		"cause_type": causeType, "disposition": errorregression.AuxiliarySourceIgnored, "input_unchanged": true,
	})
	return nil
}

func projectCompletedConversationHistoryAtSnapshot(c *gin.Context, info *relaycommon.RelayInfo, admission *contextSummaryAdmission, snapshot *model.ContextSummarySnapshot, body []byte) ([]byte, error) {
	if deferNativeHistoryToCPA(c, info, body) {
		return body, nil
	}
	projected, err := projectCompletedConversationHistoryExactAtSnapshot(c, info, admission, snapshot, body)
	// Only an explicit failed checkpoint lookup can reach the source-miss
	// reader after an error. All source/identity/database failures stay errors.
	if err != nil && !errors.Is(err, service.ErrNativeCheckpointBindingNotFound) {
		return projected, err
	}
	// Desktop checkpoints retain their separate import/degradation contract.
	// A mixed unknown request cannot silently change that contract here.
	internalCPA, _ := nativeHistoryGapCPARoute(c, info)
	if internalCPA || hasClientOwnedCompaction(projected) || !nativeHistoryGapDestinationNeedsPortable(info, projected) {
		return projected, err
	}
	degraded, changed, gapErr := degradeNativeHistoryGaps(c, info, admission, snapshot, body, projected)
	if gapErr != nil {
		return nil, gapErr
	}
	if changed {
		return degraded, nil
	}
	return projected, err
}

func projectCompletedConversationHistoryExactAtSnapshot(c *gin.Context, info *relaycommon.RelayInfo, admission *contextSummaryAdmission, snapshot *model.ContextSummarySnapshot, body []byte) ([]byte, error) {
	input := gjson.GetBytes(body, "input")
	if nativeCheckpointDestinationNeedsPortable(info, body) && hasOpaqueNativeCheckpoint(body) {
		// Validate this admitted source before the ordinary recent-history race
		// refresh. A malformed revision/AAD is not a newer authenticated source.
		if _, sourceErr := service.LoadContextSummarySource(admission.cipher, admission.scope, admission.branch, snapshot); sourceErr != nil {
			return nil, sourceErr
		}
	}
	projected, indexes, err := service.ProjectContextSummaryHistory(c.Request.Context(), admission.store, admission.cipher, admission.scope, admission.branch, snapshot, []byte(input.Raw), func(decision service.ContextSummaryHistoryDecision) error {
		err := recordContextSummaryHistoryDecision(c, info, admission, body, decision)
		var diagnostic *contextSummaryDecisionEvidenceError
		if errors.As(err, &diagnostic) {
			// The source decision was already authenticated. Failure to archive
			// it must not stop this unchanged current view from reaching normal
			// destination recovery; it grants no opaque-source reuse authority.
			return recordContextSummaryDiagnosticFailure(c, info.RequestId, "context_summary_history", diagnostic.cause)
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	if len(indexes) > 0 {
		out, setErr := sjson.SetRawBytes(body, "input", projected)
		if setErr != nil {
			return nil, setErr
		}
		record := map[string]any{"event": "channel_history_conversion", "action": "portable_replaced", "reason": "completed_source_recent_history_preserved", "request_id": info.RequestId, "model": info.OriginModelName, "source_revision": snapshot.Revision, "source_digest": snapshot.SourceDigest, "summary_revision": snapshot.SummaryRevision, "input_indexes": indexes, "before_items": len(input.Array()), "after_items": len(input.Array()), "before_bytes": len(body), "after_bytes": len(out), "compression_calls": 0}
		if info.ChannelMeta != nil {
			record["channel_id"], record["actual_model"] = info.ChannelId, info.UpstreamModelName
		}
		if raw, e := common.Marshal(record); e == nil {
			logger.LogInfo(c, string(raw))
		}
		c.Set("codexpp_history_projection", true)
		body = out
		input = gjson.GetBytes(body, "input")
	}
	// Recent reasoning recovery does not expand an older compaction checkpoint.
	// Inspect the resulting input too, using the same authenticated snapshot;
	// otherwise a successful partial recovery bypasses the summary projection.
	opaque := false
	for _, item := range input.Array() {
		opaque = opaque || item.Get("encrypted_content").String() != "" || item.Get("encrypted_reasoning").String() != ""
	}
	if opaque {
		// An explicit destination switch reaches this boundary before native
		// adaptor validation. Expand the authenticated complete native prefix
		// on this attempt's copy, before foreign checkpoint validation can fail.
		if nativeCheckpointDestinationNeedsPortable(info, body) {
			native, changed, nativeErr := projectNativeCheckpointDestination(c, info, admission, snapshot, body)
			if nativeErr != nil {
				return body, nativeErr
			}
			if changed {
				return native, nil
			}
		}
		if hasClientOwnedCompaction(body) {
			// A published summary alone does not bind a client-generated token
			// to that source. Never substitute an unrelated current summary.
			return nil, responsescompat.ErrHistoryUnavailable
		}
		// When the client still carries a foreign opaque checkpoint, use the
		// authenticated common summary as a destination projection. This path
		// never decodes or replays the provider state and remains a no-op when a
		// complete, current summary lineage is unavailable.
		if snapshot.SummaryRevision > 0 && snapshot.SummarySourceRevision > 0 {
			sameDestination, ownershipKnown, ownershipErr := contextSummaryDestinationOwnsOpaque(c, admission, info, snapshot)
			if ownershipErr != nil {
				return nil, ownershipErr
			}
			if !ownershipKnown {
				return body, nil
			}
			if sameDestination {
				return body, nil
			}
			spec, hasStableDestination := destinationContextSummaryProjectionSpec(info, snapshot)
			if !hasStableDestination {
				return body, nil
			}
			projection, projectionErr := service.LoadOrCreateContextSummaryProjection(c.Request.Context(), admission.store, admission.cipher, admission.scope, admission.branch, snapshot, spec)
			if projectionErr != nil {
				record := map[string]any{"event": "channel_history_conversion", "action": "portable_summary_failed", "reason": "foreign_opaque_checkpoint_projection_unavailable", "request_id": info.RequestId, "model": info.OriginModelName, "source_revision": snapshot.Revision, "source_digest": snapshot.SourceDigest, "summary_revision": snapshot.SummaryRevision, "destination_model": spec.DestinationModel, "destination_wire": spec.WireProtocol, "compression_calls": 0}
				if raw, e := common.Marshal(record); e == nil {
					logger.LogWarn(c, string(raw))
				}
				return nil, projectionErr
			}
			if projection != nil {
				portable, replaced, replaceErr := service.ReplaceOpaqueHistoryWithPortableSummary([]byte(input.Raw), projection.Message)
				if replaceErr != nil {
					return nil, replaceErr
				}
				if len(replaced) > 0 {
					out, setErr := sjson.SetRawBytes(body, "input", portable)
					if setErr != nil {
						return nil, setErr
					}
					record := map[string]any{"event": "channel_history_conversion", "action": "portable_summary_replaced", "reason": "foreign_opaque_checkpoint_replaced_by_authenticated_common_summary", "request_id": info.RequestId, "model": info.OriginModelName, "source_revision": snapshot.Revision, "source_digest": snapshot.SourceDigest, "summary_revision": snapshot.SummaryRevision, "replaced_indexes": replaced, "before_items": len(input.Array()), "after_items": len(gjson.ParseBytes(portable).Array()), "before_bytes": len(body), "after_bytes": len(out), "compression_calls": 0, "projection_reused": projection.Reused}
					if projection.Row != nil {
						record["projection_id"] = projection.Row.ID
					}
					record["destination_model"] = spec.DestinationModel
					record["destination_wire"] = spec.WireProtocol
					if raw, e := common.Marshal(record); e == nil {
						logger.LogInfo(c, string(raw))
					}
					c.Set("codexpp_history_projection", true)
					return out, nil
				}
			}
		}
	}
	return body, nil
}
