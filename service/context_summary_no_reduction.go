package service

import (
	"errors"

	"github.com/QuantumNous/new-api/model"
)

// A schema-valid summary can still fail to shorten its source. Keep this
// measured local outcome separate from malformed output and upstream failure.
// It never authorizes another model invocation or publication of a larger body.
var ErrContextSummaryNoReduction = errors.New("context_summary_no_reduction")

func contextSummaryObservedBlockError(job *model.ContextSummaryJob) error {
	if job != nil && job.State == "failed" && job.LastError == ErrContextSummaryNoReduction.Error() {
		return ErrContextSummaryNoReduction
	}
	return nil
}
