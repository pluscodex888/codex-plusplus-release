package service

import (
	"context"
	"errors"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/contextsummary"
)

// The policy runs only for a new ordinary block, after completed coverage has
// had its normal reuse opportunity. Existing failed/unknown owners remain
// observations even if the current publication has no positive text budget.
// A known-invalid result from the old budget policy is the sole exception:
// its corrected budget must pass before the store can reserve one correction.
func (e *ContextSummaryEngine) prepareOrdinaryContextSummaryGeneration(ctx context.Context, request ContextSummaryRunRequest, view model.ContextSummaryBlockView, coverage contextSummaryCoverage, chunk ContextSummaryChunk) (*model.ContextSummaryJob, bool, error) {
	if request.PrepareOrdinaryGeneration == nil {
		return nil, false, nil
	}
	owner, err := e.Store.ContextSummaryBlockOwner(ctx, request.Scope, view, chunk.Key)
	if err == nil {
		if !canCorrectOrdinaryContextSummary(request, owner) {
			return owner, false, nil
		}
	}
	if err != nil && !errors.Is(err, model.ErrContextSummaryNotFound) {
		return nil, false, err
	}
	if err != nil {
		owner = nil
	}
	covered := contextSummaryCoverageFingerprints(coverage)
	for ref, fingerprint := range chunk.SourceFingerprints {
		covered[ref] = fingerprint
	}
	var retained *contextsummary.Body
	if len(coverage.Segments) != 0 {
		retained, err = coverage.merged()
		if err != nil {
			return nil, false, err
		}
	}
	err = request.PrepareOrdinaryGeneration(covered, retained, append([]contextsummary.PromptSource(nil), chunk.Sources...))
	return owner, err != nil, err
}

func canCorrectOrdinaryContextSummary(request ContextSummaryRunRequest, job *model.ContextSummaryJob) bool {
	return request.PrepareOrdinaryGeneration != nil && request.OrdinaryGenerationPolicy == model.ContextSummaryOrdinaryInputBudgetPolicy &&
		job != nil && model.ContextSummaryOrdinaryCorrectionEligible(job) && job.Purpose == model.ContextSummaryOrdinary && job.BlockKey != "" &&
		job.State == "failed" && job.InvocationCount == 1 && job.Fence == 1 &&
		request.Original == (ContextSummaryTarget{Model: job.OriginalModel, Provider: job.OriginalProvider, Effort: job.OriginalEffort})
}
