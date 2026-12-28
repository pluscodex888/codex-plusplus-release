package relay

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/responsescompat"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

const historyProjectionSnapshotKey = "context_summary_projection_snapshot"

type historyProjectionSnapshot struct {
	admission *contextSummaryAdmission
	snapshot  *model.ContextSummarySnapshot
}

// Refresh only local history preparation, never a provider request. The source
// can advance while a preceding stream is committing its completion. Every
// candidate still runs the full provenance/epoch checks on immutable input.
// Keep this read version separate from summary generation's admission/lease.
func withCurrentHistorySnapshot(c *gin.Context, admission *contextSummaryAdmission, project func(*model.ContextSummarySnapshot) ([]byte, error)) ([]byte, error) {
	snapshot := admission.snapshot
	if value, ok := c.Get(historyProjectionSnapshotKey); ok {
		if cached, ok := value.(historyProjectionSnapshot); ok && cached.admission == admission {
			snapshot = cached.snapshot
		}
	}
	var out []byte
	var err error
	for attempt := 0; attempt <= 2; attempt++ {
		out, err = project(snapshot)
		if err == nil {
			c.Set(historyProjectionSnapshotKey, historyProjectionSnapshot{admission, snapshot})
			return out, nil
		}
		if !errors.Is(err, model.ErrContextSummaryConflict) || admission.store == nil || attempt == 2 {
			break
		}
		current, readErr := admission.store.Current(c.Request.Context(), admission.scope, admission.branch)
		if readErr != nil {
			return nil, readErr
		}
		if !contextSummaryProjectionRetryAllowed(snapshot, current) {
			break
		}
		if raw, e := common.Marshal(map[string]any{"event": "channel_history_conversion", "action": "source_revision_refresh", "reason": "same_lifecycle_source_revision_refresh", "old_revision": snapshot.Revision, "source_revision": current.Revision, "attempt": attempt + 1, "model_requests": 0}); e == nil {
			logger.LogInfo(c, string(raw))
		}
		snapshot = current
	}
	return out, err
}

func contextSummaryHistoryFailure(err *types.NewAPIError) *types.NewAPIError {
	if errors.Is(err, errClientCheckpointImport) {
		status, code := http.StatusServiceUnavailable, "checkpoint_import_store_unavailable"
		if errors.Is(err, model.ErrContextSummaryConflict) || errors.Is(err, model.ErrContextSummaryNotFound) || errors.Is(err, model.ErrContextSummaryExpired) {
			status, code = http.StatusConflict, "checkpoint_import_conflict"
		} else if errors.Is(err, model.ErrContextSummaryInvalid) {
			status, code = http.StatusBadRequest, "checkpoint_import_invalid"
		}
		return types.NewErrorWithStatusCode(err, types.ErrorCode(code), status, types.ErrOptionWithSkipRetry())
	}
	if errors.Is(err, responsescompat.ErrHistoryUnavailable) {
		return types.NewErrorWithStatusCode(responsescompat.ErrHistoryUnavailable, types.ErrorCode("context_compaction_history_unavailable"), http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	// Native checkpoint preparation runs before the ordinary generation path.
	// Keep authenticated local history/snapshot failures out of the generic
	// 502 bucket; a provider retry cannot repair malformed or unverifiable
	// local input and the original history remains untouched.
	if errors.Is(err, errContextSummaryNoTextBudget) || errors.Is(err, errContextSummaryNoReduction) {
		return types.NewErrorWithStatusCode(err, types.ErrorCode("context_summary_v2_no_reduction"), http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	if isContextSummaryV2LocalInputError(err) ||
		errors.Is(err, model.ErrContextSummaryInvalid) ||
		errors.Is(err, service.ErrContextSummaryCompletionInvalid) {
		return types.NewErrorWithStatusCode(err, types.ErrorCode("context_summary_v2_invalid"), http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	if !errors.Is(err, model.ErrContextSummaryConflict) {
		return err
	}
	// A source conflict is not a provider outage. A provider fallback cannot
	// bypass the same history checks or turn an unverified prefix into authority.
	return types.NewErrorWithStatusCode(fmt.Errorf("%w: history changed during preparation or its source could not be verified; original history is preserved", model.ErrContextSummaryConflict), types.ErrorCode("context_summary_conflict"), http.StatusConflict, types.ErrOptionWithSkipRetry())
}
