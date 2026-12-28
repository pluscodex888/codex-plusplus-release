package service

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/contextsummary"
)

func contextSummaryBlockView(request ContextSummaryRunRequest, snapshot *model.ContextSummarySnapshot, fingerprints map[string]string) model.ContextSummaryBlockView {
	return model.ContextSummaryBlockView{Branch: request.Branch, LifecycleEpoch: snapshot.LifecycleEpoch, SourceRevision: snapshot.Revision, SourceDigest: snapshot.SourceDigest, CurrentSourceFingerprints: fingerprints}
}

func contextSummaryCoverageFingerprints(coverage contextSummaryCoverage) map[string]string {
	result := map[string]string{}
	for _, segment := range coverage.Segments {
		for ref, hash := range segment.Sources {
			result[ref] = hash
		}
	}
	return result
}

func contextSummaryBlockBinding(request ContextSummaryRunRequest, block *model.ContextSummaryBlock) ContextSummaryBinding {
	return ContextSummaryBinding{Scope: request.Scope, Branch: request.Branch, LifecycleEpoch: block.LifecycleEpoch, Revision: block.SourceRevision, Kind: "summary_block", BlockKey: block.BlockKey}
}

func (e *ContextSummaryEngine) addCompletedContextSummaryBlocks(ctx context.Context, request ContextSummaryRunRequest, view model.ContextSummaryBlockView, coverage *contextSummaryCoverage) (bool, error) {
	candidates, err := e.Store.BlockCandidates(ctx, request.Scope, view)
	if err != nil {
		return false, err
	}
	covered, added := contextSummaryCoverageFingerprints(*coverage), false
	for _, candidate := range candidates {
		block, err := e.Store.ReusableBlock(ctx, request.Scope, view, candidate.BlockKey)
		if errors.Is(err, model.ErrContextSummaryConflict) {
			continue // one changed dependency invalidates this entire old block
		}
		if err != nil {
			return false, err
		}
		plain, err := e.Cipher.Open(contextSummaryBlockBinding(request, block), string(block.ResultCiphertext))
		if err != nil || summaryLineageHash(plain) != block.ResultDigest {
			return false, model.ErrContextSummaryConflict
		}
		var segment contextSummarySegment
		if common.DecodeJsonStrict(plain, &segment) != nil || segment.Body == nil || segment.BlockKey != block.BlockKey || segment.JobID != block.JobID || segment.InvocationID != block.InvocationID || len(segment.Sources) != block.MemberCount {
			return false, model.ErrContextSummaryConflict
		}
		key, err := model.ContextSummaryBlockKey(request.Scope, request.Branch, block.LifecycleEpoch, segment.Sources)
		if err != nil || key != block.BlockKey {
			return false, model.ErrContextSummaryConflict
		}
		refs, overlap := make([]string, 0, len(segment.Sources)), 0
		for ref, hash := range segment.Sources {
			if view.CurrentSourceFingerprints[ref] != hash {
				return false, model.ErrContextSummaryConflict
			}
			refs = append(refs, ref)
			if covered[ref] == hash {
				overlap++
			}
		}
		if overlap == len(segment.Sources) {
			continue
		}
		if overlap != 0 {
			return false, model.ErrContextSummaryConflict
		}
		raw, err := common.Marshal(segment.Body)
		if err != nil {
			return false, err
		}
		if _, err := contextsummary.ParseV2(raw, refs, contextsummary.DefaultMaxBytes); err != nil {
			return false, err
		}
		coverage.Segments = append(coverage.Segments, segment)
		for ref, hash := range segment.Sources {
			covered[ref] = hash
		}
		added = true
	}
	return added, nil
}

func (e *ContextSummaryEngine) runOrdinaryContextSummaryBlocks(ctx context.Context, request ContextSummaryRunRequest, now func() time.Time) (ContextSummaryRunResult, error) {
	result := ContextSummaryRunResult{Snapshot: request.Snapshot}
	snapshot, err := e.Store.Current(ctx, request.Scope, request.Branch)
	if err != nil {
		return result, err
	}
	if snapshot.LifecycleEpoch != request.Snapshot.LifecycleEpoch || snapshot.Revision != request.Snapshot.Revision || snapshot.SourceDigest != request.Snapshot.SourceDigest || request.AcknowledgedSummaryRevision > snapshot.SummaryRevision {
		return result, model.ErrContextSummaryConflict
	}
	result.Snapshot = snapshot
	bundle, err := LoadContextSummarySource(e.Cipher, request.Scope, request.Branch, snapshot)
	if err != nil {
		return result, err
	}
	sources, err := ContextSummaryQualifiedSources(bundle.Sources)
	if err != nil || len(sources) == 0 {
		if err == nil {
			err = contextsummary.ErrUntrustedSource
		}
		return result, err
	}
	fingerprints, err := contextSummarySourceFingerprints(sources, bundle.Sources)
	if err != nil {
		return result, err
	}
	view := contextSummaryBlockView(request, snapshot, fingerprints)
	legacy, err := e.Store.LegacySourceJob(ctx, request.Scope, view)
	if err != nil && !errors.Is(err, model.ErrContextSummaryNotFound) {
		return result, err
	}
	legacyFound := err == nil
	coverage, pending, err := planContextSummaryIncremental(e.Cipher, request, snapshot, sources, bundle.Sources)
	if err != nil {
		return result, err
	}
	// Keep authenticated legacy coverage intact. Only new, uncovered prompt
	// candidates are filtered; retained literals do not strand a partial job.
	pending = contextSummaryCompressibleSources(pending)
	if legacyFound && snapshot.SummaryRevision > legacy.BaseSummaryRevision && snapshot.SummarySourceRevision == snapshot.Revision && len(pending) == 0 {
		// A newer same-source publication wins over an older ordinary attempt.
		// Observe it without resolving or replaying that attempt, including
		// pending/reserved/unknown/failed states.
		return e.reusePublishedContextSummary(ctx, request, legacy, snapshot)
	}
	if legacyFound && legacy.State != "succeeded" && snapshot.SummaryRevision <= legacy.BaseSummaryRevision {
		result.JobID, result.State = legacy.ID, legacy.State
		return result, nil
	}
	if !legacyFound && snapshot.SummaryRevision > 0 && snapshot.SummarySourceRevision == snapshot.Revision && len(pending) == 0 {
		// An advanced job may have published the first same-source summary
		// before this ordinary block runner ever created its legacy job. Create
		// an observation-only ordinary job fenced below that publication, then
		// reuse the authenticated bytes without dispatching another model call.
		job, _, beginErr := e.Store.BeginJob(ctx, request.Scope, model.ContextSummaryJobSpec{
			Branch: request.Branch, IdempotencyKey: request.IdempotencyKey,
			SourceEpoch: snapshot.LifecycleEpoch, SourceRevision: snapshot.Revision,
			SourceDigest: snapshot.SourceDigest, OriginalModel: request.Original.Model,
			OriginalProvider: request.Original.Provider, OriginalEffort: request.Original.Effort,
			Purpose: model.ContextSummaryOrdinary, Deadline: request.Deadline,
			ReusePublished: true,
		})
		if beginErr != nil {
			return result, beginErr
		}
		return e.reusePublishedContextSummary(ctx, request, job, snapshot)
	}
	added, err := e.addCompletedContextSummaryBlocks(ctx, request, view, &coverage)
	if err != nil {
		return result, err
	}
	covered := contextSummaryCoverageFingerprints(coverage)
	plan, err := planContextSummaryGenerationChunks(ContextSummaryChunkBinding{Scope: request.Scope, Branch: request.Branch, LifecycleEpoch: snapshot.LifecycleEpoch}, bundle.Sources, covered)
	if err != nil {
		return result, err
	}
	result.CoveredSourceFingerprints, result.PendingSources = covered, contextSummaryPendingGenerationSources(sources, covered)
	if len(coverage.Segments) > 0 && !added && snapshot.SummarySourceRevision == snapshot.Revision && (result.PendingSources == 0 || request.AcknowledgedSummaryRevision < snapshot.SummaryRevision) {
		body, err := coverage.merged()
		if err != nil {
			return result, err
		}
		result.JobID, result.Body, result.State = coverage.Segments[len(coverage.Segments)-1].JobID, body, "succeeded"
		if result.PendingSources > 0 {
			result.State = "partial"
		}
		return result, nil
	}
	// A cold successful block whose publication lost CAS is projected before
	// another call. This HTTP only recovers committed work, never also bills a
	// fresh block. Legacy completed coverage remains reusable without migration.
	if len(coverage.Segments) > 0 && (added || len(plan.Blocks) == 0) {
		identity, err := common.Marshal(struct {
			Kind     string
			Revision int64
			Coverage contextSummaryCoverage
		}{"publish-blocks", snapshot.SummaryRevision, coverage})
		if err != nil {
			return result, err
		}
		job, _, err := e.beginOrdinaryBlockJob(ctx, request, snapshot, summaryLineageHash(identity))
		if err != nil {
			return result, err
		}
		result.JobID = job.ID
		return e.publishOrdinaryBlocks(ctx, request, snapshot, view, coverage, job, nil, sources, result)
	}
	if len(plan.Blocks) == 0 {
		if len(contextSummaryCompressibleSources(sources)) == 0 {
			result.State = "preserve_exact_source"
			return result, contextsummary.ErrExactSummarySource
		}
		result.State = "deferred_source_size"
		return result, contextsummary.ErrSummaryTooLarge
	}
	chunk := plan.Blocks[0]
	if err := contextsummary.CheckEnglishSummarySources(chunk.Sources); err != nil {
		result.State = "preserve_exact_source"
		return result, err
	}
	owner, budgetRejected, err := e.prepareOrdinaryContextSummaryGeneration(ctx, request, view, coverage, chunk)
	if err != nil {
		if budgetRejected {
			result.State = "deferred_source_size"
		}
		return result, err
	}
	correcting := canCorrectOrdinaryContextSummary(request, owner)
	if owner != nil && !correcting {
		result.JobID, result.State = owner.ID, owner.State
		return result, contextSummaryObservedBlockError(owner)
	}
	if owner != nil {
		result.JobID, result.State = owner.ID, owner.State
		if request.Original != (ContextSummaryTarget{Model: owner.OriginalModel, Provider: owner.OriginalProvider, Effort: owner.OriginalEffort}) {
			return result, model.ErrContextSummaryConflict
		}
	}
	if err := checkContextSummaryTreeCapacity(coverage, chunk.SourceFingerprints, false); err != nil {
		result.State = "deferred_archive_capacity"
		return result, err
	}
	input, err := common.Marshal(struct {
		Sources []contextsummary.PromptSource `json:"sources"`
	}{chunk.Sources})
	if err != nil || len(input) > contextsummary.DefaultMaxBytes {
		return result, contextsummary.ErrSummaryTooLarge
	}
	// A fresh block's target is the request's authenticated mapped destination;
	// an eligible correction was already matched to the failed job's frozen
	// target above. Measure before creating a pending job/block so local policy
	// rejection cannot strand an owner or authorize a different target later.
	budget, budgetErr := e.checkGenerationBudget(ctx, request.Original, request.Purpose, ContextSummaryInstructions, string(input))
	result.GenerationBudget = &budget
	if budgetErr != nil {
		result.State = "deferred_input_budget"
		return result, budgetErr
	}
	if err := e.Authorize(ctx, request.Scope); err != nil {
		return result, err
	}
	job := owner
	var block *model.ContextSummaryBlock
	if !correcting {
		job, _, err = e.beginOrdinaryBlockJob(ctx, request, snapshot, chunk.Key)
		if err != nil {
			return result, err
		}
		if request.Original != (ContextSummaryTarget{Model: job.OriginalModel, Provider: job.OriginalProvider, Effort: job.OriginalEffort}) {
			result.JobID, result.State = job.ID, job.State
			return result, model.ErrContextSummaryConflict
		}
		var exists bool
		block, exists, err = e.Store.BindBlock(ctx, request.Scope, model.ContextSummaryBlockSpec{View: view, BlockKey: chunk.Key, JobID: job.ID, SourceFingerprints: chunk.SourceFingerprints})
		if err != nil {
			return result, err
		}
		if exists {
			owner, err := e.Store.GetJob(ctx, request.Scope, block.JobID)
			if err != nil {
				return result, err
			}
			result.JobID, result.State = owner.ID, owner.State
			return result, contextSummaryObservedBlockError(owner)
		}
	}
	result.JobID, result.State = job.ID, job.State
	request.Original = ContextSummaryTarget{Model: job.OriginalModel, Provider: job.OriginalProvider, Effort: job.OriginalEffort}
	lease := now().Add(90 * time.Second)
	if lease.After(request.Deadline) {
		lease = request.Deadline
	}
	spec := model.ContextSummaryInvocationSpec{Model: job.OriginalModel, Provider: job.OriginalProvider, Effort: job.OriginalEffort, LeaseUntil: lease}
	var inv *model.ContextSummaryInvocation
	if correcting {
		job, block, inv, err = e.Store.ReserveOrdinaryCorrection(ctx, request.Scope, view, job.ID, spec, request.Deadline)
	} else {
		inv, err = e.Store.ReserveInvocation(ctx, request.Scope, job.ID, job.Fence, spec)
	}
	if err != nil {
		return result, err
	}
	var sendMu sync.Mutex
	called, dispatched := false, false
	before := func() error {
		sendMu.Lock()
		defer sendMu.Unlock()
		if called {
			return model.ErrContextSummaryConflict
		}
		called = true
		if err := e.Authorize(ctx, request.Scope); err != nil {
			return err
		}
		err := e.Store.MarkDispatched(ctx, request.Scope, inv.ID, inv.Fence)
		dispatched = err == nil
		return err
	}
	callCtx, cancel := context.WithDeadline(ctx, lease)
	generated, callErr := e.Generate(callCtx, ContextSummaryGeneration{Target: request.Original, Original: request.Original, Instructions: ContextSummaryInstructions, Input: string(input), Deadline: lease, BeforeSend: before, Scope: request.Scope, JobID: job.ID, InvocationID: inv.ID, SourceDigest: job.SourceDigest, Purpose: job.Purpose})
	if callErr == nil && !generated.OutcomeUnknown {
		refs := make([]string, 0, len(chunk.Sources))
		for _, source := range chunk.Sources { refs = append(refs, source.Ref) }
		generated.Text = string(CompressEnglishSummaryJSON(callCtx, []byte(generated.Text), refs))
	}
	cancel()
	sendMu.Lock()
	wasDispatched := dispatched
	sendMu.Unlock()
	receiptCtx, receiptCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer receiptCancel()
	if !wasDispatched {
		err := e.Store.ReleaseUnsent(receiptCtx, request.Scope, inv.ID, inv.Fence)
		result.State = "failed"
		if generated.Sent {
			err = model.ErrContextSummaryConflict
		}
		if err != nil {
			return result, err
		}
		return result, callErr
	}
	outcome := model.ContextSummaryOutcome{State: "succeeded", ActualModel: generated.ActualModel, Usage: generated.Usage, Producer: generated.Producer}
	var body *contextsummary.Body
	if callErr != nil || generated.OutcomeUnknown {
		outcome.State, outcome.ErrorCode = "failed", "generation_failed"
		if generated.OutcomeUnknown {
			outcome.State, outcome.ErrorCode = "unknown", "generation_unknown"
		} else {
			var rejection interface{ SummaryAdmissionRejected() bool }
			if errors.As(callErr, &rejection) && rejection.SummaryAdmissionRejected() && generated.Text == "" &&
				generated.Usage == (model.ContextSummaryUsage{}) {
				// Only the transport can prove rejection before any response. Keep
				// it distinct from unknown/paid failures for a later bounded retry.
				outcome.ErrorCode = model.ContextSummaryAdmissionRejected
			}
		}
	} else if generated.ActualModel != "" && generated.ActualModel != job.OriginalModel {
		outcome.State, outcome.ErrorCode, callErr = "failed", "unexpected_model", model.ErrContextSummaryConflict
	} else {
		refs := make([]string, 0, len(chunk.Sources))
		for _, source := range chunk.Sources {
			refs = append(refs, source.Ref)
		}
		body, callErr = contextsummary.ParseV2([]byte(generated.Text), refs, contextsummary.DefaultMaxBytes)
		if callErr == nil && len(body.BackgroundFacts)+len(body.Decisions)+len(body.Uncertainties) == 0 {
			callErr = contextsummary.ErrInvalidSummary
		}
		if callErr != nil {
			outcome.State, outcome.ErrorCode = "failed", "invalid_summary"
		} else if len(generated.Text) >= len(input) {
			callErr = ErrContextSummaryNoReduction
			outcome.State, outcome.ErrorCode = "failed", ErrContextSummaryNoReduction.Error()
		}
	}
	inv.State, inv.ActualModel, inv.Producer = outcome.State, outcome.ActualModel, outcome.Producer
	inv.InputTokens, inv.OutputTokens = outcome.Usage.InputTokens, outcome.Usage.OutputTokens
	inv.CacheReadTokens, inv.CacheWriteTokens, inv.ReasoningTokens = outcome.Usage.CacheReadTokens, outcome.Usage.CacheWriteTokens, outcome.Usage.ReasoningTokens
	inv.UpstreamCostMicros, inv.CostKnown = outcome.Usage.UpstreamCostMicros, outcome.Usage.CostKnown
	result.Invocations, result.State = []model.ContextSummaryInvocation{*inv}, outcome.State
	if outcome.State != "succeeded" {
		if err := e.Store.FinishInvocation(receiptCtx, request.Scope, inv.ID, inv.Fence, outcome); err != nil {
			return result, err
		}
		return result, callErr
	}
	actualModel := generated.ActualModel
	if actualModel == "" {
		actualModel = inv.Model
	}
	segment := contextSummarySegment{Sources: chunk.SourceFingerprints, Body: body, JobID: job.ID, InvocationID: inv.ID, Model: actualModel, Provider: inv.Provider, Producer: generated.Producer, BlockKey: chunk.Key}
	raw, err := common.Marshal(segment)
	var sealed string
	if err == nil {
		sealed, err = e.Cipher.Seal(contextSummaryBlockBinding(request, block), raw)
	}
	if err == nil {
		_, err = e.Store.CompleteBlockResult(receiptCtx, request.Scope, block.BlockKey, inv.ID, inv.Fence, outcome, summaryLineageHash(raw), sealed)
	}
	if err != nil {
		// Preserve the real receipt even if the lifecycle or cold save failed.
		// The bound block still forbids another send of this output.
		if receiptErr := e.Store.FinishInvocation(receiptCtx, request.Scope, inv.ID, inv.Fence, outcome); receiptErr != nil {
			return result, receiptErr
		}
		return result, err
	}
	coverage.Segments = append(coverage.Segments, segment)
	result.State = "validating"
	return e.publishOrdinaryBlocks(receiptCtx, request, snapshot, view, coverage, job, inv, sources, result)
}

func (e *ContextSummaryEngine) beginOrdinaryBlockJob(ctx context.Context, request ContextSummaryRunRequest, snapshot *model.ContextSummarySnapshot, key string) (*model.ContextSummaryJob, bool, error) {
	return e.Store.BeginJob(ctx, request.Scope, model.ContextSummaryJobSpec{Branch: request.Branch, IdempotencyKey: request.IdempotencyKey, BlockKey: key, SourceEpoch: snapshot.LifecycleEpoch, SourceRevision: snapshot.Revision, SourceDigest: snapshot.SourceDigest, OriginalModel: request.Original.Model, OriginalProvider: request.Original.Provider, OriginalEffort: request.Original.Effort, Purpose: model.ContextSummaryOrdinary, Deadline: request.Deadline, GenerationPolicy: request.OrdinaryGenerationPolicy})
}

func (e *ContextSummaryEngine) publishOrdinaryBlocks(ctx context.Context, request ContextSummaryRunRequest, snapshot *model.ContextSummarySnapshot, view model.ContextSummaryBlockView, coverage contextSummaryCoverage, job *model.ContextSummaryJob, inv *model.ContextSummaryInvocation, sources []contextsummary.PromptSource, result ContextSummaryRunResult) (ContextSummaryRunResult, error) {
	if err := e.Authorize(ctx, request.Scope); err != nil {
		return result, err
	}
	body, sealed, sealedCoverage, err := sealContextSummaryCoverage(e.Cipher, request, snapshot, coverage)
	if err != nil {
		return result, err
	}
	raw, err := common.Marshal(body)
	if err != nil || len(raw) > 32<<10 {
		return result, contextsummary.ErrSummaryTooLarge
	}
	publication := model.ContextSummaryBlockPublication{View: view, JobID: job.ID, Fence: job.Fence, BaseSummaryRevision: job.BaseSummaryRevision, SummaryCiphertext: sealed, CoverageCiphertext: sealedCoverage}
	for _, segment := range coverage.Segments {
		if segment.BlockKey != "" {
			publication.BlockKeys = append(publication.BlockKeys, segment.BlockKey)
		}
	}
	if inv != nil {
		publication.InvocationID, publication.Fence = inv.ID, inv.Fence
	}
	if len(publication.BlockKeys) == 0 {
		result.Snapshot, err = e.Store.PublishReused(ctx, request.Scope, job.ID, job.BaseSummaryRevision, sealed, sealedCoverage)
	} else {
		result.Snapshot, err = e.Store.PublishBlockResult(ctx, request.Scope, publication)
	}
	if err != nil {
		return result, err
	}
	result.CoveredSourceFingerprints = contextSummaryCoverageFingerprints(coverage)
	result.PendingSources = contextSummaryPendingGenerationSources(sources, result.CoveredSourceFingerprints)
	result.Body, result.State = body, "succeeded"
	if result.PendingSources > 0 {
		result.State = "partial"
	}
	return result, nil
}
