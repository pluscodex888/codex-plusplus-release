package model

import (
	"context"
	"errors"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ContextSummaryCompactionLock is a short-lived, durable session fence for
// the provider-owned (Codex) compaction request. It is deliberately separate
// from ContextSummarySession.MutationSequence: acquiring a lock must not look
// like a history mutation and must not invalidate the client's checkpoint.
type ContextSummaryCompactionLock struct {
	ID          string `gorm:"primaryKey;size:64"`
	OwnerUserID int    `gorm:"index"`
	SessionID   string `gorm:"size:256;index"`
	LockOwner   string `gorm:"size:128"`
	AcquiredAt  int64
	LeaseUntil  int64 `gorm:"index"`
}

const (
	// The official client gives one native compaction transaction a 10-minute
	// end-to-end deadline. Keep a small server-side tail so a timed-out request
	// cannot race its final response cleanup.
	ContextSummaryCompactionLockDefaultLease = 12 * time.Minute
	ContextSummaryCompactionLockMaximumLease = 15 * time.Minute
)

var (
	ErrContextSummaryCompactionBusy     = errors.New("context_summary_compaction_busy")
	ErrContextSummaryCompactionNotOwner = errors.New("context_summary_compaction_not_owner")
)

// AcquireContextSummaryCompactionLock serializes native compaction admission
// across processes and replicas. The network/provider call happens after this
// short transaction, never while the database row lock is held.
func (s *ContextSummaryStore) AcquireContextSummaryCompactionLock(ctx context.Context, scope ContextSummaryScope, owner string, lease time.Duration) (*ContextSummaryCompactionLock, error) {
	key, err := s.scopeKey(scope)
	if err != nil {
		return nil, err
	}
	owner = strings.TrimSpace(owner)
	if owner == "" || len(owner) > 128 {
		return nil, ErrContextSummaryInvalid
	}
	if lease <= 0 {
		lease = ContextSummaryCompactionLockDefaultLease
	}
	if lease > ContextSummaryCompactionLockMaximumLease {
		lease = ContextSummaryCompactionLockMaximumLease
	}
	now := s.now().UnixMilli()
	until := now + lease.Milliseconds()
	var acquired *ContextSummaryCompactionLock
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var session ContextSummarySession
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_user_id = ?", key, scope.OwnerUserID).First(&session).Error; err != nil {
			return err
		}
		if session.ExpiresAt <= now {
			return ErrContextSummaryExpired
		}
		var lock ContextSummaryCompactionLock
		findErr := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", key).First(&lock).Error
		if findErr != nil && !errors.Is(findErr, gorm.ErrRecordNotFound) {
			return findErr
		}
		if errors.Is(findErr, gorm.ErrRecordNotFound) {
			lock = ContextSummaryCompactionLock{ID: key, OwnerUserID: scope.OwnerUserID, SessionID: scope.SessionID}
		} else if lock.LeaseUntil > now && lock.LockOwner != "" && lock.LockOwner != owner {
			return ErrContextSummaryCompactionBusy
		}
		lock.OwnerUserID = scope.OwnerUserID
		lock.SessionID = scope.SessionID
		lock.LockOwner = owner
		lock.AcquiredAt = now
		lock.LeaseUntil = until
		if errors.Is(findErr, gorm.ErrRecordNotFound) {
			if err := tx.Create(&lock).Error; err != nil {
				return err
			}
		} else if err := tx.Model(&ContextSummaryCompactionLock{}).Where("id = ?", key).Updates(map[string]interface{}{
			"owner_user_id": lock.OwnerUserID,
			"session_id":    lock.SessionID,
			"lock_owner":    lock.LockOwner,
			"acquired_at":   lock.AcquiredAt,
			"lease_until":   lock.LeaseUntil,
		}).Error; err != nil {
			return err
		}
		acquired = &lock
		return nil
	})
	return acquired, err
}

// ReleaseContextSummaryCompactionLock is idempotent for the owner that holds
// the lease. A stale request cannot release a newer compaction lease.
func (s *ContextSummaryStore) ReleaseContextSummaryCompactionLock(ctx context.Context, scope ContextSummaryScope, owner string) error {
	key, err := s.scopeKey(scope)
	if err != nil {
		return err
	}
	owner = strings.TrimSpace(owner)
	if owner == "" || len(owner) > 128 {
		return ErrContextSummaryInvalid
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var lock ContextSummaryCompactionLock
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", key).First(&lock).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if lock.LockOwner != owner {
			return ErrContextSummaryCompactionNotOwner
		}
		return tx.Model(&ContextSummaryCompactionLock{}).Where("id = ? AND lock_owner = ?", key, owner).Updates(map[string]interface{}{
			"lock_owner":  "",
			"acquired_at": 0,
			"lease_until": 0,
		}).Error
	})
}
