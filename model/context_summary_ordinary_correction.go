package model

import (
	"context"
	"fmt"
	"time"

	"gorm.io/gorm"
)

// This marks the policy which limits the prompt to BOTH the final historical
// envelope and the ordinary engine's actual input. Empty means an older job,
// not permission to repeat an unknown or still-running provider request.
const ContextSummaryOrdinaryInputBudgetPolicy = "ordinary-input-budget.v1"

const ContextSummaryAdmissionRejected = "admission_rejected"

// Assigned only after exact request/attempt reconciliation proves a local
// generation rejection before any upstream transport. Unknown outcomes do not
// qualify merely because their counters are zero.
const ContextSummaryLocalGenerationRejected = "local_generation_rejected"

// An old invalid summary can be corrected by the new budget policy. A definite
// authentication rejection can be retried once by a fresh authorized request.
// Both preserve the original invocation; unknown work is never eligible.
func ContextSummaryOrdinaryCorrectionEligible(job *ContextSummaryJob) bool {
	return job != nil && ((job.GenerationPolicy == "" && job.LastError == "invalid_summary") ||
		((job.GenerationPolicy == "" || job.GenerationPolicy == ContextSummaryOrdinaryInputBudgetPolicy) &&
			(job.LastError == ContextSummaryAdmissionRejected || job.LastError == ContextSummaryLocalGenerationRejected)))
}

// ReserveOrdinaryCorrection admits one correction of a confirmed invalid result
// produced before the corrected budget policy. The authenticated caller must
// first revalidate that policy against current cold sources. The old invocation
// and its usage remain immutable. This does not reopen general retries, change
// the chosen model, reset quota, extend session lifetime, or release block owners.
func (s *ContextSummaryStore) ReserveOrdinaryCorrection(ctx context.Context, scope ContextSummaryScope, view ContextSummaryBlockView, jobID string, spec ContextSummaryInvocationSpec, deadline time.Time) (*ContextSummaryJob, *ContextSummaryBlock, *ContextSummaryInvocation, error) {
	if validateContextSummaryBlockView(view) != nil || !validSummaryDigest(jobID) || spec.IsFallback {
		return nil, nil, nil, ErrContextSummaryInvalid
	}
	var job ContextSummaryJob
	var block ContextSummaryBlock
	var invocation ContextSummaryInvocation
	err := s.mutate(ctx, scope, true, func(tx *gorm.DB, session *ContextSummarySession, now int64) error {
		snapshot, err := contextSummaryBlockSnapshot(tx, session, view)
		if err != nil {
			return err
		}
		if deadline.UnixMilli() <= now || deadline.UnixMilli() > now+(180*time.Second).Milliseconds() || spec.LeaseUntil.UnixMilli() <= now || spec.LeaseUntil.After(deadline) {
			return ErrContextSummaryInvalid
		}
		// The old attempt's deadline may have elapsed; only this fresh request's
		// deadline is renewed, after checking the unchanged session and source.
		if err := tx.Where("id = ? AND scope_key = ?", jobID, session.ID).First(&job).Error; err != nil {
			return contextSummaryReadError(err)
		}
		if job.Purpose != ContextSummaryOrdinary || job.BillingOwner != "user" || !ContextSummaryOrdinaryCorrectionEligible(&job) || job.BlockKey == "" ||
			job.State != "failed" || job.InvocationCount != 1 || job.Fence != 1 ||
			job.LifecycleEpoch != session.LifecycleEpoch || job.SnapshotID != snapshot.ID || job.SourceRevision != snapshot.Revision || job.SourceDigest != snapshot.SourceDigest ||
			job.FallbackUsed || job.FallbackAuthorized || spec.Model != job.OriginalModel || spec.Provider != job.OriginalProvider || spec.Effort != job.OriginalEffort {
			return ErrContextSummaryConflict
		}
		if err := contextSummaryRequireBase(tx, &job); err != nil {
			return err
		}
		if err := tx.Where("id = ? AND job_id = ?", contextSummaryKey(session.ID, job.BlockKey), job.ID).First(&block).Error; err != nil {
			return contextSummaryReadError(err)
		}
		if block.ScopeKey != session.ID || block.SnapshotID != snapshot.ID || block.LifecycleEpoch != session.LifecycleEpoch || block.SourceRevision != job.SourceRevision || block.SourceDigest != job.SourceDigest || block.CompletedAt != 0 || block.InvocationID != "" || len(block.ResultCiphertext) != 0 {
			return ErrContextSummaryConflict
		}
		matches, err := contextSummaryBlockMembersMatch(tx, &block, view.CurrentSourceFingerprints)
		if err != nil {
			return err
		}
		if !matches {
			return ErrContextSummaryConflict
		}
		var previous []ContextSummaryInvocation
		if err := tx.Where("job_id = ?", job.ID).Limit(2).Find(&previous).Error; err != nil {
			return err
		}
		if len(previous) != 1 {
			return ErrContextSummaryConflict
		}
		old := previous[0]
		if old.ID != contextSummaryKey(job.ID, "1") || old.ScopeKey != session.ID || old.Fence != 1 || old.State != "failed" || old.ErrorCode != job.LastError ||
			old.DispatchedAt <= 0 || old.FinishedAt < old.DispatchedAt || old.IsFallback || old.AstraQuota || old.Purpose != ContextSummaryOrdinary || old.BillingOwner != "user" ||
			old.Model != job.OriginalModel || (old.ActualModel != "" && old.ActualModel != job.OriginalModel) || old.Provider != job.OriginalProvider || old.Effort != job.OriginalEffort {
			return ErrContextSummaryConflict
		}
		if job.LastError == ContextSummaryAdmissionRejected || job.LastError == ContextSummaryLocalGenerationRejected {
			if old.InputTokens != 0 || old.OutputTokens != 0 || old.CacheReadTokens != 0 || old.CacheWriteTokens != 0 || old.ReasoningTokens != 0 || old.UpstreamCostMicros != 0 {
				return ErrContextSummaryConflict
			}
		} else if old.ActualModel != job.OriginalModel {
			return ErrContextSummaryConflict
		}
		job.Fence++
		job.InvocationCount++
		job.State, job.LastError, job.GenerationPolicy = "running", "", ContextSummaryOrdinaryInputBudgetPolicy
		job.UpdatedAt, job.Deadline, job.NextAttemptAt = now, deadline.UnixMilli(), spec.LeaseUntil.UnixMilli()
		invocation = ContextSummaryInvocation{ID: contextSummaryKey(job.ID, fmt.Sprint(job.Fence)), ScopeKey: session.ID, JobID: job.ID, Fence: job.Fence,
			Model: job.OriginalModel, Provider: job.OriginalProvider, Effort: job.OriginalEffort, Purpose: job.Purpose, BillingOwner: job.BillingOwner,
			State: "reserved", ReservedAt: now, LeaseUntil: spec.LeaseUntil.UnixMilli()}
		if err := tx.Create(&invocation).Error; err != nil {
			return err
		}
		return tx.Save(&job).Error
	})
	return &job, &block, &invocation, err
}
