package model

import (
	"context"

	"gorm.io/gorm"
)

// ContextSummaryBlockOwner observes an already bound block before a caller
// considers a NEW invocation. It grants no dispatch authority, writes no rows,
// and does not extend session lifetime. Absence is only an observation: the
// existing BeginJob/BindBlock transaction must still recheck concurrent owners.
func (s *ContextSummaryStore) ContextSummaryBlockOwner(ctx context.Context, scope ContextSummaryScope, view ContextSummaryBlockView, blockKey string) (*ContextSummaryJob, error) {
	if validateContextSummaryBlockView(view) != nil || !validSummaryDigest(blockKey) {
		return nil, ErrContextSummaryInvalid
	}
	key, err := s.scopeKey(scope)
	if err != nil {
		return nil, err
	}
	var owner ContextSummaryJob
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var session ContextSummarySession
		if err := tx.Where("id = ? AND owner_user_id = ?", key, scope.OwnerUserID).First(&session).Error; err != nil {
			return contextSummaryReadError(err)
		}
		if session.ExpiresAt <= s.now().UnixMilli() {
			return ErrContextSummaryExpired
		}
		snapshot, err := contextSummaryBlockSnapshot(tx, &session, view)
		if err != nil {
			return err
		}
		var block ContextSummaryBlock
		if err := tx.Where("id = ? AND scope_key = ?", contextSummaryKey(session.ID, blockKey), session.ID).First(&block).Error; err != nil {
			return contextSummaryReadError(err)
		}
		matches, err := contextSummaryBlockMembersMatch(tx, &block, view.CurrentSourceFingerprints)
		if err != nil {
			return err
		}
		if !matches || block.SnapshotID != snapshot.ID || block.LifecycleEpoch != session.LifecycleEpoch {
			return ErrContextSummaryConflict
		}
		if err := tx.Where("id = ? AND scope_key = ?", block.JobID, session.ID).First(&owner).Error; err != nil {
			return contextSummaryReadError(err)
		}
		if owner.Purpose != ContextSummaryOrdinary || owner.SnapshotID != snapshot.ID || owner.LifecycleEpoch != session.LifecycleEpoch {
			return ErrContextSummaryConflict
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &owner, nil
}
