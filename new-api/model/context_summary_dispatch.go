package model

import (
	"context"

	"gorm.io/gorm"
)

// ReleaseVerifiedUnsent is only for a server-verified, exact-bound CPA receipt
// proving a terminal zero-upstream attempt. A status/error/timeout is not proof.
// Retain dispatch time and invocation count: releasing budget never permits the
// same primary attempt to execute again, and fallback is still separately fenced.
func (s *ContextSummaryStore) ReleaseVerifiedUnsent(ctx context.Context, scope ContextSummaryScope, id string, fence int64) error {
	return s.mutate(ctx, scope, false, func(tx *gorm.DB, session *ContextSummarySession, now int64) error {
		var inv ContextSummaryInvocation
		if err := tx.Where("id = ? AND scope_key = ? AND fence = ?", id, session.ID, fence).First(&inv).Error; err != nil {
			return contextSummaryReadError(err)
		}
		if inv.State == "released" && inv.ErrorCode == "verified_not_dispatched" {
			return nil
		}
		if inv.State != "dispatched" || inv.Purpose != ContextSummaryAdvanced || inv.BillingOwner != "platform" || inv.InputTokens != 0 || inv.OutputTokens != 0 || inv.CacheReadTokens != 0 || inv.CacheWriteTokens != 0 || inv.ReasoningTokens != 0 || inv.UpstreamCostMicros != 0 {
			return ErrContextSummaryConflict
		}
		job, err := contextSummaryCurrentJob(tx, session, inv.JobID, now)
		if err != nil {
			return err
		}
		if job.Fence != fence || job.State != "running" {
			return ErrContextSummaryConflict
		}
		if err = tx.Model(&inv).Updates(map[string]interface{}{"state": "released", "error_code": "verified_not_dispatched", "cost_known": true, "finished_at": now}).Error; err != nil {
			return err
		}
		state := "failed"
		if !inv.IsFallback {
			state = "primary_failed"
		}
		return tx.Model(job).Updates(map[string]interface{}{"state": state, "updated_at": now, "last_error": "verified_not_dispatched", "next_attempt_at": now}).Error
	})
}
