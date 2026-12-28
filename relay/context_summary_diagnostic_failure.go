package relay

import (
	"fmt"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/pkg/errorregression"
	"github.com/gin-gonic/gin"
)

// This type identifies only persistence failure after an authenticated history
// decision. Continuing the current input grants no source or opaque-state
// authority; destination recovery, identity checks and cancellation still apply.
type contextSummaryDecisionEvidenceError struct {
	cause error
}

func (err *contextSummaryDecisionEvidenceError) Error() string {
	return fmt.Sprintf("context_summary_decision_evidence_unavailable: %v", err.cause)
}

func (err *contextSummaryDecisionEvidenceError) Unwrap() error { return err.cause }

// The full decision archive/outbox was attempted first. Record the failure in
// the ordinary request index/log without pretending that archive succeeded.
// This grants no source, projection, summary dispatch or tool authority.
func recordContextSummaryDiagnosticFailure(c *gin.Context, requestID, stage string, cause error) error {
	if c == nil || c.Request == nil {
		return cause
	}
	if err := c.Request.Context().Err(); err != nil {
		return err
	}
	metadata := map[string]any{
		"event": "context_summary_diagnostic_failure", "request_id": requestID,
		"read_stage": stage, "cause_type": fmt.Sprintf("%T", cause),
		"input_unchanged": true, "decision_evidence_archived": false,
		"error_code": "context_summary_diagnostic_unavailable",
	}
	errorregression.Failure(c.Request.Context(), stage, 0, "context_summary_diagnostic_unavailable")
	errorregression.Stage(c.Request.Context(), "context_summary_diagnostic_failure", metadata)
	// Error strings may contain private paths, database values or source text.
	// Persist only bounded structural metadata in the ordinary business log.
	if raw, err := common.Marshal(metadata); err == nil {
		logger.LogWarn(c, string(raw))
	}
	return nil
}
