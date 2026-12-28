package model

import (
	"context"

	"gorm.io/gorm"
)

const ContextSummaryPreflightInputBudget = "local_input_budget_rejected"
const ContextSummaryPreflightArchiveCapacity = "local_archive_capacity_rejected"
const ContextSummaryPreflightExactSource = "local_exact_source_retained"

func contextSummaryPreflightError(code string) bool {
	return code == ContextSummaryPreflightInputBudget || code == ContextSummaryPreflightArchiveCapacity || code == ContextSummaryPreflightExactSource
}

// The next invocation has not been reserved. A previous primary may only be
// definitively failed/released; unknown/dispatched/reserved/succeeded outcomes
// never become local failures or acquire new replay permission here.
func contextSummaryPreflightResumeState(tx *gorm.DB, job *ContextSummaryJob) (string, error) {
	if job.Purpose != ContextSummaryAdvanced || job.FallbackUsed {
		return "", ErrContextSummaryConflict
	}
	var invocations []ContextSummaryInvocation
	if err := tx.Where("scope_key = ? AND job_id = ?", job.ScopeKey, job.ID).Limit(3).Find(&invocations).Error; err != nil {
		return "", err
	}
	if job.InvocationCount == 0 && len(invocations) == 0 && !job.FallbackAuthorized {
		return "pending", nil
	}
	if job.InvocationCount == 1 && len(invocations) == 1 && job.FallbackAuthorized {
		inv := invocations[0]
		if !inv.IsFallback && inv.Fence > 0 && inv.Fence < job.Fence && (inv.State == "failed" || inv.State == "released") {
			return "fallback_ready", nil
		}
	}
	return "", ErrContextSummaryConflict
}

// RejectPreflight closes a local attempt without creating an invocation,
// changing accounting, or modifying the retained snapshot. Failed jobs stay
// out of automatic recovery scans; only authorized ResumeJob can recheck them.
func (s *ContextSummaryStore) RejectPreflight(ctx context.Context, scope ContextSummaryScope, jobID string, expectedFence int64, code string) error {
	if expectedFence < 0 || !contextSummaryPreflightError(code) {
		return ErrContextSummaryInvalid
	}
	// A local receipt may finish after its request deadline, just like an
	// invocation receipt. It never refreshes user activity or the job deadline.
	return s.mutate(ctx, scope, false, func(tx *gorm.DB, session *ContextSummarySession, now int64) error {
		var job ContextSummaryJob
		if err := tx.Where("id = ? AND scope_key = ?", jobID, session.ID).First(&job).Error; err != nil {
			return contextSummaryReadError(err)
		}
		if job.LifecycleEpoch != session.LifecycleEpoch || job.Fence != expectedFence {
			return ErrContextSummaryConflict
		}
		var snapshot ContextSummarySnapshot
		if err := tx.Select("lifecycle_epoch", "revision", "source_digest", "summary_revision").Where("id = ?", job.SnapshotID).First(&snapshot).Error; err != nil {
			return contextSummaryReadError(err)
		}
		if snapshot.LifecycleEpoch != job.LifecycleEpoch || snapshot.Revision != job.SourceRevision || snapshot.SourceDigest != job.SourceDigest || snapshot.SummaryRevision != job.BaseSummaryRevision {
			return ErrContextSummaryConflict
		}
		resumeState, err := contextSummaryPreflightResumeState(tx, &job)
		if err != nil {
			return err
		}
		if job.State == "failed" && job.LastError == code {
			return nil
		}
		if job.State != resumeState {
			return ErrContextSummaryConflict
		}
		updated := tx.Model(&ContextSummaryJob{}).Where("id = ? AND fence = ? AND state = ?", job.ID, expectedFence, resumeState).
			Updates(map[string]interface{}{"state": "failed", "last_error": code, "updated_at": now, "next_attempt_at": 0})
		if updated.Error != nil {
			return updated.Error
		}
		if updated.RowsAffected != 1 {
			return ErrContextSummaryConflict
		}
		return nil
	})
}
