package service

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/model"
)

type ContextSummaryRecoveryResult struct {
	JobID     string
	State     string
	ErrorCode string
}

// The supervisor has no implicit credentials or permission to start. A runtime
// must supply a factory which rechecks the current user's/session's authority
// and builds a fresh platform-funded transport. It never reuses an HTTP token
// or gin context retained from an old request.
type ContextSummaryRecovery struct {
	Store          *model.ContextSummaryStore
	EngineForScope func(context.Context, model.ContextSummaryScope) (*ContextSummaryEngine, error)
	AstraProvider  string
	running        atomic.Bool
}

// Tick claims at most two due jobs concurrently, with a bounded overall deadline.
// No model network operation is performed under a store/session lock. A later
// tick observes the durable result; it cannot replay an old unknown Astra call.
func (s *ContextSummaryRecovery) Tick(ctx context.Context) ([]ContextSummaryRecoveryResult, error) {
	if s == nil || s.Store == nil || s.EngineForScope == nil {
		return nil, model.ErrContextSummaryInvalid
	}
	// Two workers is a process resource ceiling, not a per-timer invitation
	// to accumulate more workers while a previous tick is still in flight.
	if !s.running.CompareAndSwap(false, true) {
		return nil, errors.New("context_summary_recovery_busy")
	}
	defer s.running.Store(false)
	ctx, cancel := context.WithTimeout(ctx, 180*time.Second)
	defer cancel()
	jobs, err := s.Store.ListDueJobs(ctx, 2)
	if err != nil {
		return nil, err
	}
	results := make([]ContextSummaryRecoveryResult, len(jobs))
	var wg sync.WaitGroup
	for index, job := range jobs {
		wg.Add(1)
		go func(index int, job model.ContextSummaryDueJob) {
			defer wg.Done()
			out := ContextSummaryRecoveryResult{JobID: job.ID, State: job.State}
			scope := model.ContextSummaryScope{OwnerUserID: job.OwnerUserID, SessionID: job.SessionID}
			engine, err := s.EngineForScope(ctx, scope)
			if err != nil || engine == nil {
				out.ErrorCode = "authorization_unavailable"
				results[index] = out
				return
			}
			snapshot, err := s.Store.Metadata(ctx, scope, job.Branch)
			if err != nil {
				out.ErrorCode = "source_unavailable"
				results[index] = out
				return
			}
			run, err := engine.Run(ctx, ContextSummaryRunRequest{Scope: scope, Branch: job.Branch, Snapshot: snapshot, Original: ContextSummaryTarget{Model: job.OriginalModel, Provider: job.OriginalProvider, Effort: job.OriginalEffort}, AstraProvider: s.AstraProvider, Purpose: job.Purpose, IdempotencyKey: job.ID, Resume: true})
			out.State = run.State
			if err != nil {
				switch {
				case errors.Is(err, model.ErrContextSummaryQuota):
					out.ErrorCode = "quota_exhausted"
				case errors.Is(err, model.ErrContextSummaryConflict):
					out.ErrorCode = "claim_or_source_changed"
				case errors.Is(err, model.ErrContextSummaryExpired):
					out.ErrorCode = "session_expired"
				default:
					out.ErrorCode = "recovery_failed"
				}
			}
			results[index] = out
		}(index, job)
	}
	wg.Wait()
	return results, nil
}
