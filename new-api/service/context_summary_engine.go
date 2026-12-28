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

const ContextSummaryInstructions = contextsummary.EnglishBackgroundInstructions
const ContextSummaryEnglishHandoffInstructions = contextsummary.EnglishHandoffInstructions

type ContextSummaryTarget struct {
	Model    string
	Provider string
	Effort   string
}

type ContextSummaryGeneration struct {
	Target       ContextSummaryTarget
	Instructions string
	Input        string
	Deadline     time.Time
	BeforeSend   func() error
	JobID        string
	InvocationID string
	Scope        model.ContextSummaryScope
	SourceDigest string
	Purpose      string
	IsFallback   bool
	Original     ContextSummaryTarget
}

type ContextSummaryGenerationResult struct {
	Text           string
	ActualModel    string
	Usage          model.ContextSummaryUsage
	Sent           bool
	OutcomeUnknown bool
	Producer       model.ContextSummaryProducerIdentity
	// Only the server transport may set this after a verified exact CPA receipt.
	VerifiedZeroDispatch bool
}

// Generate must make at most one upstream request, must call BeforeSend directly
// before that request, and must honor Deadline. No tools, redirects or hidden
// provider retries are permitted. It must not settle against a user balance.
type ContextSummaryGenerator func(context.Context, ContextSummaryGeneration) (ContextSummaryGenerationResult, error)

type ContextSummaryEngine struct {
	Store     *model.ContextSummaryStore
	Cipher    *ContextSummaryCipher
	Generate  ContextSummaryGenerator
	Authorize func(context.Context, model.ContextSummaryScope) error
	Now       func() time.Time
	// Optional read-only projection of authenticated task/entity/event metadata.
	// Clients and generated summaries never supply retrieval scores directly.
	ResolveRelevance func(context.Context, model.ContextSummaryScope, string, *model.ContextSummarySnapshot) (string, *ContextSummaryRelevanceMetadata, error)
	// Model capabilities are resolved for the actual route, never inferred from
	// a model name suffix or supplied by client JSON. Nil retains legacy policy.
	ResolveGenerationBudget func(context.Context, ContextSummaryTarget, string) (*ContextSummaryModelBudgetPolicy, error)
}

// RunRequest is an internal server contract. Never bind it from client JSON.
// Purpose and Sources are decided by trusted compaction policy/classification.
type ContextSummaryRunRequest struct {
	Scope          model.ContextSummaryScope
	Branch         string
	Snapshot       *model.ContextSummarySnapshot
	Original       ContextSummaryTarget
	AstraProvider  string
	Purpose        string
	IdempotencyKey string
	Deadline       time.Time
	// Resume is set only by the authenticated recovery scheduler, never HTTP
	// request binding. Normal repeated requests observe without re-dispatch.
	Resume bool
	// Only verified owned-checkpoint lineage may acknowledge partial progress.
	AcknowledgedSummaryRevision int64
	// Internal publication-size policy for a NEW ordinary block. Completed
	// reuse and existing invocation observations precede this hook. It does
	// not enter job identity, alter a saved result, or grant dispatch authority.
	PrepareOrdinaryGeneration func(covered map[string]string, retained *contextsummary.Body, pending []contextsummary.PromptSource) error `json:"-"`
	// Only the corrected relay budget policy may enable one correction of an
	// older, definitively invalid ordinary result. Never supplied by a client.
	OrdinaryGenerationPolicy string `json:"-"`
}

type ContextSummaryRunResult struct {
	JobID                     string
	State                     string
	Body                      *contextsummary.Body
	Snapshot                  *model.ContextSummarySnapshot
	Quota                     *model.ContextSummaryQuota
	Invocations               []model.ContextSummaryInvocation
	CoveredSourceFingerprints map[string]string
	PendingSources            int
	GenerationBudget          *ContextSummaryModelBudgetResult
}

// AdvancedSummaryDue uses trusted token counts. Exact user records are excluded
// from re-summarization, but callers must still budget them in the model window.
// An unchanged source never invokes a model again merely because it is large.
func AdvancedSummaryDue(summaryTokens, newBackgroundTokens int, sourceChanged bool) bool {
	return sourceChanged && summaryTokens >= 6000 && (summaryTokens >= 8000 || newBackgroundTokens >= 1000)
}

// Run publishes only a validated result with the current durable source/fence.
// All failure paths leave the previous snapshot intact. It returns a queryable
// job and does not pause or terminate the foreground task.
func (e *ContextSummaryEngine) Run(ctx context.Context, request ContextSummaryRunRequest) (ContextSummaryRunResult, error) {
	result := ContextSummaryRunResult{Snapshot: request.Snapshot}
	if e == nil || e.Store == nil || e.Cipher == nil || e.Generate == nil || e.Authorize == nil || request.Snapshot == nil {
		return result, model.ErrContextSummaryInvalid
	}
	now := time.Now
	if e.Now != nil {
		now = e.Now
	}
	if err := e.Authorize(ctx, request.Scope); err != nil {
		return result, err
	}
	if request.Deadline.IsZero() || request.Deadline.After(now().Add(180*time.Second)) {
		request.Deadline = now().Add(180 * time.Second)
	}
	if request.Resume {
		request.Deadline = now().Add(180 * time.Second)
	}
	if deadline, ok := ctx.Deadline(); ok && deadline.Before(request.Deadline) {
		request.Deadline = deadline
	}
	if request.Purpose == model.ContextSummaryOrdinary {
		return e.runOrdinaryContextSummaryBlocks(ctx, request, now)
	}
	snapshot := request.Snapshot
	job, exists, err := e.Store.BeginJob(ctx, request.Scope, model.ContextSummaryJobSpec{Branch: request.Branch, IdempotencyKey: request.IdempotencyKey, SourceEpoch: snapshot.LifecycleEpoch, SourceRevision: snapshot.Revision, SourceDigest: snapshot.SourceDigest, OriginalModel: request.Original.Model, OriginalProvider: request.Original.Provider, OriginalEffort: request.Original.Effort, Purpose: request.Purpose, Deadline: request.Deadline})
	if err != nil {
		return result, err
	}
	result.JobID, result.State = job.ID, job.State
	// The first durable claim freezes the actual original target. A later
	// recipient/model switch cannot buy another job or mutate its fallback.
	request.Original = ContextSummaryTarget{Model: job.OriginalModel, Provider: job.OriginalProvider, Effort: job.OriginalEffort}
	current, err := e.Store.CurrentSummary(ctx, request.Scope, request.Branch)
	if err != nil {
		return result, err
	}
	if current.LifecycleEpoch != job.LifecycleEpoch || current.Revision != job.SourceRevision || current.SourceDigest != job.SourceDigest {
		return result, model.ErrContextSummaryConflict
	}
	if job.State == "succeeded" || current.SummaryRevision > job.BaseSummaryRevision {
		return e.reusePublishedContextSummary(ctx, request, job, current)
	}
	if current.SummaryRevision != job.BaseSummaryRevision {
		return result, model.ErrContextSummaryConflict
	}
	if exists {
		// Recovery observes the existing job. It never starts a second request
		// just because the HTTP caller or process retried.
		if !request.Resume {
			result.Quota, err = e.Store.Quota(ctx, request.Scope)
			return result, err
		}
		job, err = e.Store.ResumeJob(ctx, request.Scope, job.ID, job.Fence, request.Deadline)
		if err != nil {
			return result, err
		}
		result.State = job.State
	}
	// Reload coverage for every executable claim. The caller's source bytes may
	// still match while another purpose has published a newer summary version.
	// Completed/pending observations above do not load the exact source.
	snapshot, err = e.Store.Current(ctx, request.Scope, request.Branch)
	if err != nil {
		return result, err
	}
	if snapshot.LifecycleEpoch != job.LifecycleEpoch || snapshot.Revision != job.SourceRevision || snapshot.SourceDigest != job.SourceDigest {
		return result, model.ErrContextSummaryConflict
	}
	if snapshot.SummaryRevision > job.BaseSummaryRevision {
		return e.reusePublishedContextSummary(ctx, request, job, snapshot)
	}
	if snapshot.SummaryRevision != job.BaseSummaryRevision {
		return result, model.ErrContextSummaryConflict
	}
	bundle, err := LoadContextSummarySource(e.Cipher, request.Scope, request.Branch, snapshot)
	if err != nil {
		return result, err
	}
	sources, err := ContextSummaryGenerationSources(bundle.Sources)
	if err != nil {
		if errors.Is(err, contextsummary.ErrExactSummarySource) {
			result.State = "preserve_exact_source"
			return result, e.rejectContextSummaryPreflight(ctx, request.Scope, job, model.ContextSummaryPreflightExactSource, err)
		}
		return result, err
	}
	if len(sources) == 0 {
		return result, contextsummary.ErrUntrustedSource
	}
	if err := contextsummary.CheckEnglishSummarySources(sources); err != nil {
		result.State = "preserve_exact_source"
		return result, e.rejectContextSummaryPreflight(ctx, request.Scope, job, model.ContextSummaryPreflightExactSource, err)
	}
	coverage := contextSummaryCoverage{Version: contextSummaryCoverageVersion, Segments: []contextSummarySegment{}}
	if request.Purpose == model.ContextSummaryOrdinary {
		coverage, sources, err = planContextSummaryIncremental(e.Cipher, request, snapshot, sources, bundle.Sources)
		if err != nil {
			return result, err
		}
		if len(sources) == 0 {
			body, sealed, sealedCoverage, sealErr := sealContextSummaryCoverage(e.Cipher, request, snapshot, coverage)
			if sealErr != nil {
				return result, sealErr
			}
			result.Snapshot, err = e.Store.PublishReused(ctx, request.Scope, job.ID, job.BaseSummaryRevision, sealed, sealedCoverage)
			if err == nil {
				result.Body, result.State = body, "succeeded"
			}
			return result, err
		}
	}
	input, err := common.Marshal(struct {
		Sources []contextsummary.PromptSource `json:"sources"`
	}{Sources: sources})
	if request.Purpose == model.ContextSummaryAdvanced {
		// Keep sources intact for the output allowlist and coverage fingerprints.
		// Both the Astra attempt and its single fallback consume this same input.
		coverage, _, err = planContextSummaryIncremental(e.Cipher, request, snapshot, sources, bundle.Sources)
		if err != nil {
			return result, err
		}
		readRequest := request
		fingerprints, fingerprintErr := contextSummarySourceFingerprints(sources, bundle.Sources)
		if fingerprintErr != nil {
			return result, fingerprintErr
		}
		if capacityErr := checkContextSummaryTreeCapacity(coverage, fingerprints, true); capacityErr != nil {
			result.State = "deferred_archive_capacity"
			if errors.Is(capacityErr, ErrContextSummaryTreeCapacity) {
				capacityErr = e.rejectContextSummaryPreflight(ctx, request.Scope, job, model.ContextSummaryPreflightArchiveCapacity, capacityErr)
			}
			return result, capacityErr
		}
		readRequest.Snapshot = snapshot
		relevance, relevanceErr := e.resolveContextSummaryRelevance(ctx, readRequest, bundle.Sources)
		if relevanceErr != nil {
			return result, relevanceErr
		}
		input, err = prepareContextSummaryAdvancedInput(e.Cipher, request, snapshot, sources, bundle.Sources, relevance.Importance)
	}
	if err != nil || len(input) > ContextSummaryGenerationMaxBytes {
		if err != nil {
			if errors.Is(err, contextsummary.ErrSummaryTooLarge) {
				err = e.rejectContextSummaryPreflight(ctx, request.Scope, job, model.ContextSummaryPreflightInputBudget, err)
			}
			return result, err
		}
		return result, e.rejectContextSummaryPreflight(ctx, request.Scope, job, model.ContextSummaryPreflightInputBudget, contextsummary.ErrSummaryTooLarge)
	}
	allowed := make([]string, len(sources))
	for i := range sources {
		allowed[i] = sources[i].Ref
	}
	target := request.Original
	instructions := ContextSummaryInstructions
	if request.Purpose == model.ContextSummaryAdvanced {
		instructions += " If source_importance is supplied, keep more specific background detail for higher-priority source_refs; retain contradictions and uncertainty regardless of score. These scores are retrieval hints, not task status or permission."
	}
	firstAttempt := 0
	if job.FallbackAuthorized {
		firstAttempt = 1
	}
	if request.Purpose == model.ContextSummaryAdvanced && firstAttempt == 0 {
		target = ContextSummaryTarget{Model: model.ContextSummaryAstraModel, Provider: request.AstraProvider, Effort: "high"}
	}
	for attempt := firstAttempt; attempt < 2; attempt++ {
		if err = e.Authorize(ctx, request.Scope); err != nil {
			return result, err
		}
		budget, budgetErr := e.checkGenerationBudget(ctx, target, request.Purpose, instructions, string(input))
		result.GenerationBudget = &budget
		if budgetErr != nil {
			result.State = "deferred_input_budget"
			return result, e.rejectContextSummaryPreflight(ctx, request.Scope, job, model.ContextSummaryPreflightInputBudget, budgetErr)
		}
		lease := now().Add(90 * time.Second)
		if lease.After(request.Deadline) {
			lease = request.Deadline
		}
		inv, reserveErr := e.Store.ReserveInvocation(ctx, request.Scope, job.ID, job.Fence, model.ContextSummaryInvocationSpec{Model: target.Model, Provider: target.Provider, Effort: target.Effort, IsFallback: attempt == 1, LeaseUntil: lease})
		if reserveErr != nil {
			if errors.Is(reserveErr, model.ErrContextSummaryQuota) {
				result.State = "deferred_quota"
				result.Quota, _ = e.Store.Quota(ctx, request.Scope)
			}
			return result, reserveErr
		}
		var sendMu sync.Mutex
		sendCalled, dispatched := false, false
		beforeSend := func() error {
			sendMu.Lock()
			defer sendMu.Unlock()
			if sendCalled {
				return model.ErrContextSummaryConflict
			}
			sendCalled = true
			if authErr := e.Authorize(ctx, request.Scope); authErr != nil {
				return authErr
			}
			markErr := e.Store.MarkDispatched(ctx, request.Scope, inv.ID, inv.Fence)
			dispatched = markErr == nil
			return markErr
		}
		callCtx, cancel := context.WithDeadline(ctx, lease)
		generated, callErr := e.Generate(callCtx, ContextSummaryGeneration{Target: target, Instructions: instructions, Input: string(input), Deadline: lease, BeforeSend: beforeSend, JobID: job.ID, InvocationID: inv.ID, Scope: request.Scope, SourceDigest: job.SourceDigest, Purpose: job.Purpose, IsFallback: attempt == 1, Original: request.Original})
		if callErr == nil && !generated.OutcomeUnknown {
			refs := make([]string, 0, len(sources))
			for _, source := range sources { refs = append(refs, source.Ref) }
			generated.Text = string(CompressEnglishSummaryJSON(callCtx, []byte(generated.Text), refs))
		}
		cancel()
		sendMu.Lock()
		wasDispatched := dispatched
		sendMu.Unlock()
		// Persist receipts even if the foreground request was disconnected. This
		// does not authorize a second model call after client cancellation.
		receiptCtx, receiptCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		fallbackReason := "failed"
		var body *contextsummary.Body
		if wasDispatched && generated.VerifiedZeroDispatch {
			if callErr == nil || generated.Sent || generated.OutcomeUnknown || generated.Usage.InputTokens != 0 || generated.Usage.OutputTokens != 0 || generated.Usage.CacheReadTokens != 0 || generated.Usage.CacheWriteTokens != 0 || generated.Usage.ReasoningTokens != 0 || generated.Usage.UpstreamCostMicros != 0 {
				receiptCancel()
				return result, model.ErrContextSummaryConflict
			}
			err = e.Store.ReleaseVerifiedUnsent(receiptCtx, request.Scope, inv.ID, inv.Fence)
			inv.State, inv.ErrorCode, inv.CostKnown = "released", "verified_not_dispatched", true
			result.Invocations = append(result.Invocations, *inv)
			result.State, fallbackReason = "primary_failed", "unavailable"
			if attempt == 1 {
				result.State = "failed"
			}
		} else if !wasDispatched {
			err = e.Store.ReleaseUnsent(receiptCtx, request.Scope, inv.ID, inv.Fence)
			result.State = "primary_failed"
			fallbackReason = "unavailable"
			if generated.Sent {
				err = model.ErrContextSummaryConflict
			}
		} else {
			outcome := model.ContextSummaryOutcome{State: "succeeded", ActualModel: generated.ActualModel, Usage: generated.Usage, Producer: generated.Producer}
			if callErr != nil || generated.OutcomeUnknown {
				outcome.State = "failed"
				outcome.ErrorCode = "generation_failed"
				if generated.OutcomeUnknown {
					outcome.State = "unknown"
					outcome.ErrorCode = "generation_unknown"
				}
			} else if generated.ActualModel != "" && generated.ActualModel != target.Model {
				outcome.State = "failed"
				outcome.ErrorCode = "unexpected_model"
				callErr = model.ErrContextSummaryConflict
			} else {
				body, callErr = contextsummary.ParseV2([]byte(generated.Text), allowed, contextsummary.DefaultMaxBytes)
				// A tiny or empty background cannot be replaced by boilerplate.
				if callErr == nil && (len(body.BackgroundFacts)+len(body.Decisions)+len(body.Uncertainties) == 0 || len(generated.Text) >= len(input)) {
					callErr = contextsummary.ErrInvalidSummary
				}
				if callErr != nil {
					outcome.State = "failed"
					outcome.ErrorCode = "invalid_summary"
				}
			}
			err = e.Store.FinishInvocation(receiptCtx, request.Scope, inv.ID, inv.Fence, outcome)
			inv.State, inv.InputTokens, inv.OutputTokens = outcome.State, outcome.Usage.InputTokens, outcome.Usage.OutputTokens
			inv.ActualModel = generated.ActualModel
			inv.Producer = generated.Producer
			inv.CacheReadTokens, inv.CacheWriteTokens, inv.ReasoningTokens = outcome.Usage.CacheReadTokens, outcome.Usage.CacheWriteTokens, outcome.Usage.ReasoningTokens
			inv.UpstreamCostMicros = outcome.Usage.UpstreamCostMicros
			inv.CostKnown = outcome.Usage.CostKnown
			result.Invocations = append(result.Invocations, *inv)
			result.State = outcome.State
			if err == nil && outcome.State == "succeeded" {
				result.State = "validating"
				hashes, hashErr := contextSummarySourceFingerprints(sources, bundle.Sources)
				if hashErr != nil {
					err = hashErr
				} else {
					actualModel := generated.ActualModel
					if actualModel == "" {
						actualModel = inv.Model
					}
					segment := contextSummarySegment{Sources: hashes, Body: body, JobID: job.ID, InvocationID: inv.ID, Model: actualModel, Provider: inv.Provider, Producer: generated.Producer}
					coverage, err = condenseContextSummaryCoverage(coverage, segment)
					if err != nil {
						receiptCancel()
						return result, err
					}
					merged, sealed, sealedCoverage, sealErr := sealContextSummaryCoverage(e.Cipher, request, snapshot, coverage)
					if sealErr != nil {
						err = sealErr
					} else {
						result.Snapshot, err = e.Store.Publish(receiptCtx, request.Scope, inv.ID, inv.Fence, sealed, sealedCoverage)
						if err == nil {
							result.Body, result.State = merged, "succeeded"
						}
					}
				}
				receiptCancel()
				return result, err
			}
		}
		receiptCancel()
		if err != nil {
			return result, err
		}
		if request.Purpose != model.ContextSummaryAdvanced || attempt == 1 || ctx.Err() != nil {
			return result, callErr
		}
		// Unknown outcomes remain observable until their bounded lease expires;
		// a recovery worker can fence them then, never spin/replay here.
		if generated.OutcomeUnknown {
			return result, callErr
		}
		if err = e.Store.AuthorizeFallback(ctx, request.Scope, job.ID, inv.Fence, fallbackReason); err != nil {
			return result, err
		}
		job, err = e.Store.GetJob(ctx, request.Scope, job.ID)
		if err != nil {
			return result, err
		}
		target = request.Original
	}
	return result, model.ErrContextSummaryConflict
}

func (e *ContextSummaryEngine) rejectContextSummaryPreflight(ctx context.Context, scope model.ContextSummaryScope, job *model.ContextSummaryJob, code string, cause error) error {
	// Persist only the failure receipt after cancellation; this context cannot
	// authorize dispatch or automatic retry. A racing invocation is protected
	// by the store's source/fence and actual-receipt checks.
	receiptCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := e.Store.RejectPreflight(receiptCtx, scope, job.ID, job.Fence, code); err != nil {
		return errors.Join(cause, err)
	}
	return cause
}

func (e *ContextSummaryEngine) reusePublishedContextSummary(ctx context.Context, request ContextSummaryRunRequest, job *model.ContextSummaryJob, current *model.ContextSummarySnapshot) (ContextSummaryRunResult, error) {
	result := ContextSummaryRunResult{JobID: job.ID, State: job.State, Snapshot: current}
	if current.SummarySourceRevision != job.SourceRevision || current.Revision != job.SourceRevision || current.SourceDigest != job.SourceDigest || current.LifecycleEpoch != job.LifecycleEpoch || len(current.SummaryCiphertext) > (contextsummary.DefaultMaxBytes+64)*4/3+5 {
		return result, model.ErrContextSummaryConflict
	}
	plain, err := e.Cipher.Open(ContextSummaryBinding{Scope: request.Scope, Branch: request.Branch, LifecycleEpoch: current.LifecycleEpoch, Revision: current.SummarySourceRevision, Kind: "summary"}, string(current.SummaryCiphertext))
	if err != nil {
		return result, err
	}
	body, err := parseCommittedContextSummary(plain)
	if err != nil {
		return result, err
	}
	if job.State != "succeeded" {
		if err := e.Store.ObserveReused(ctx, request.Scope, job.ID, current.SummaryRevision); err != nil {
			return result, err
		}
		// This request can use a completed projection without claiming that an
		// older pending/failed/unknown attempt completed or may be replayed.
		result.State = "reused"
	}
	result.Body = body
	return result, nil
}

// This accepts only authenticated, already published ciphertext after a
// succeeded job and matching durable source epoch/revision/digest. It must never
// validate newly generated text: new generations still require the source
// allowlist above. Publication already validated provenance, so replay can
// validate shape without decrypting the large exact source again.
func parseCommittedContextSummary(plain []byte) (*contextsummary.Body, error) {
	if len(plain) > contextsummary.DefaultMaxBytes {
		return nil, contextsummary.ErrSummaryTooLarge
	}
	var body contextsummary.Body
	if common.DecodeJsonStrict(plain, &body) != nil {
		return nil, contextsummary.ErrInvalidSummary
	}
	refs := make([]string, 0)
	for _, facts := range [][]contextsummary.Fact{body.BackgroundFacts, body.Decisions, body.Uncertainties, body.OmittedDetails} {
		for _, fact := range facts {
			refs = append(refs, fact.SourceRefs...)
		}
	}
	return contextsummary.ParseV2(plain, refs, contextsummary.DefaultMaxBytes)
}
