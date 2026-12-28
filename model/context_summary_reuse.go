package model

import (
	"context"

	"gorm.io/gorm"
)

// ObserveReused records a newer published result that can serve this source.
// It never resolves an unknown invocation, changes the original job state, or
// authorizes another send. A late accounting receipt still belongs to its
// original invocation. The caller validates the authenticated summary first.
func (s *ContextSummaryStore) ObserveReused(ctx context.Context, scope ContextSummaryScope, jobID string, summaryRevision int64) error {
	if summaryRevision < 1 {
		return ErrContextSummaryInvalid
	}
	return s.mutate(ctx, scope, true, func(tx *gorm.DB, session *ContextSummarySession, _ int64) error {
		var job ContextSummaryJob
		if err := tx.Where("id = ? AND scope_key = ?", jobID, session.ID).First(&job).Error; err != nil {
			return contextSummaryReadError(err)
		}
		if job.LifecycleEpoch != session.LifecycleEpoch {
			return ErrContextSummaryExpired
		}
		var snapshot ContextSummarySnapshot
		if err := tx.Select("lifecycle_epoch", "revision", "source_digest", "summary_revision", "summary_source_revision").Where("id = ?", job.SnapshotID).First(&snapshot).Error; err != nil {
			return contextSummaryReadError(err)
		}
		if snapshot.LifecycleEpoch != job.LifecycleEpoch || snapshot.Revision != job.SourceRevision || snapshot.SourceDigest != job.SourceDigest ||
			snapshot.SummaryRevision != summaryRevision || snapshot.SummarySourceRevision != job.SourceRevision || summaryRevision <= job.BaseSummaryRevision {
			return ErrContextSummaryConflict
		}
		return tx.Model(&job).UpdateColumn("reused_summary_revision", summaryRevision).Error
	})
}

// PublishReused commits a source-current projection of already completed
// segments. It cannot fabricate a model invocation, usage, or quota consumption.
// The service supplies authenticated ciphertext bound to this source revision;
// the same short session transaction and summary CAS fence new generations.
func (s *ContextSummaryStore) PublishReused(ctx context.Context, scope ContextSummaryScope, jobID string, baseSummaryRevision int64, ciphertext, coverage string) (*ContextSummarySnapshot, error) {
	if baseSummaryRevision < 1 || len(ciphertext) == 0 || len(ciphertext) > 4<<20 || len(coverage) == 0 || len(coverage) > 1<<20 {
		return nil, ErrContextSummaryInvalid
	}
	var snapshot ContextSummarySnapshot
	err := s.mutate(ctx, scope, true, func(tx *gorm.DB, session *ContextSummarySession, now int64) error {
		job, err := contextSummaryCurrentJob(tx, session, jobID, now)
		if err != nil {
			return err
		}
		if job.State != "pending" || job.InvocationCount != 0 || job.Fence != 0 || job.BaseSummaryRevision != baseSummaryRevision {
			return ErrContextSummaryConflict
		}
		if err := tx.Where("id = ?", job.SnapshotID).First(&snapshot).Error; err != nil {
			return err
		}
		if snapshot.SummaryRevision != baseSummaryRevision || len(snapshot.SummaryCoverageCiphertext) == 0 {
			return ErrContextSummaryConflict
		}
		snapshot.SummaryCiphertext = ContextSummaryCiphertext(ciphertext)
		snapshot.SummaryCoverageCiphertext = ContextSummaryCiphertext(coverage)
		snapshot.SummaryRevision++
		snapshot.SummarySourceRevision = job.SourceRevision
		snapshot.PublishedInvocationID = ""
		snapshot.HasPayload = true
		snapshot.UpdatedAt = now
		snapshot.ExpiresAt = session.ExpiresAt
		if err := tx.Save(&snapshot).Error; err != nil {
			return err
		}
		return tx.Model(job).Updates(map[string]interface{}{"state": "succeeded", "reused_summary_revision": baseSummaryRevision, "updated_at": now, "last_error": ""}).Error
	})
	return &snapshot, err
}
