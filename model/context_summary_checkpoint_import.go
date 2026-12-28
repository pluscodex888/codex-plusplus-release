package model

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	ContextSummaryCheckpointImportMaximum     = 32
	ContextSummaryCheckpointImportBytes       = 2 << 20
	ContextSummaryCheckpointImportCipherBytes = 3 << 20
	ContextSummaryCheckpointImportScopeBytes  = 16 << 20
)

// Client imports are immutable recovery material, never provider completion
// events. They neither replace the canonical source nor enter summary quotas.
type ContextSummaryCheckpointImport struct {
	ID               string `gorm:"primaryKey;size:64"`
	ScopeKey         string `gorm:"size:64;index"`
	SourceID         string `gorm:"size:256"`
	Branch           string `gorm:"size:256"`
	LifecycleEpoch   int64
	SourceRevision   int64
	CheckpointDigest string                   `gorm:"size:64"`
	HistoryDigest    string                   `gorm:"size:64"`
	PayloadDigest    string                   `gorm:"size:64"`
	Ciphertext       ContextSummaryCiphertext `json:"-"`
	CiphertextBytes  int64
	CreatedAt        int64
	ExpiresAt        int64 `gorm:"-"`
	HasPayload       bool  `gorm:"index"`
}

type ContextSummaryCheckpointImportWrite struct {
	SourceID, Branch, CheckpointDigest, HistoryDigest, PayloadDigest, Ciphertext string
	ExpectedEpoch, ExpectedSourceRevision                                        int64
	NewLifecycleFromEpoch                                                        int64
}

// CheckpointImportSession returns lifecycle metadata only. Unlike Session it
// also describes an expired epoch, so foreground callers can explicitly start
// a new lifecycle without a read reviving the old one.
func (s *ContextSummaryStore) CheckpointImportSession(ctx context.Context, scope ContextSummaryScope) (*ContextSummarySession, bool, error) {
	key, err := s.scopeKey(scope)
	if err != nil {
		return nil, false, err
	}
	var session ContextSummarySession
	if err := s.db.WithContext(ctx).Where("id = ? AND owner_user_id = ?", key, scope.OwnerUserID).First(&session).Error; err != nil {
		return nil, false, contextSummaryReadError(err)
	}
	return &session, session.ExpiresAt <= s.now().UnixMilli(), nil
}

func ContextSummaryCheckpointImportID(scope ContextSummaryScope, sourceID, branch string, epoch int64, checkpointDigest string) (string, error) {
	if scope.OwnerUserID <= 0 || scope.SessionID == "" || len(scope.SessionID) > 256 ||
		strings.ContainsAny(scope.SessionID, "\x00\r\n") || sourceID == "" || len(sourceID) > 256 ||
		strings.TrimSpace(sourceID) != sourceID || strings.ContainsAny(sourceID, "\x00\r\n") ||
		branch != "main" || epoch < 1 || !validSummaryDigest(checkpointDigest) {
		return "", ErrContextSummaryInvalid
	}
	return contextSummaryKey("client_checkpoint_import.v1", fmt.Sprint(scope.OwnerUserID), scope.SessionID, sourceID, branch, fmt.Sprint(epoch), checkpointDigest), nil
}

// PutCheckpointImport serializes budget, source CAS and receipt publication with
// the session fence. Epoch zero creates only an absent session; a retry can only
// read its identical prior receipt. Neither retries nor reads renew retention.
func (s *ContextSummaryStore) PutCheckpointImport(ctx context.Context, scope ContextSummaryScope, spec ContextSummaryCheckpointImportWrite) (*ContextSummaryCheckpointImport, error) {
	key, err := s.scopeKey(scope)
	if err != nil || spec.ExpectedEpoch < 0 || spec.ExpectedSourceRevision < 0 || spec.NewLifecycleFromEpoch < 0 ||
		(spec.NewLifecycleFromEpoch > 0 && (spec.ExpectedEpoch <= spec.NewLifecycleFromEpoch || spec.ExpectedEpoch != spec.NewLifecycleFromEpoch+1 || spec.ExpectedSourceRevision != 0)) ||
		(spec.ExpectedEpoch == 0 && spec.ExpectedSourceRevision != 0) || !validSummaryDigest(spec.HistoryDigest) || !validSummaryDigest(spec.PayloadDigest) ||
		len(spec.Ciphertext) == 0 || len(spec.Ciphertext) > ContextSummaryCheckpointImportCipherBytes {
		return nil, ErrContextSummaryInvalid
	}
	epoch := spec.ExpectedEpoch
	if epoch == 0 {
		epoch = 1
	}
	id, err := ContextSummaryCheckpointImportID(scope, spec.SourceID, spec.Branch, epoch, spec.CheckpointDigest)
	if err != nil {
		return nil, err
	}
	var result ContextSummaryCheckpointImport
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		now := s.now().UnixMilli()
		created := false
		if spec.ExpectedEpoch == 0 {
			session := ContextSummarySession{ID: key, OwnerUserID: scope.OwnerUserID, SessionID: scope.SessionID,
				LifecycleEpoch: 1, LastUserActivityAt: now, ExpiresAt: now + ContextSummaryRetention.Milliseconds()}
			insert := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&session)
			if insert.Error != nil {
				return insert.Error
			}
			created = insert.RowsAffected == 1
		}
		lock := tx.Model(&ContextSummarySession{}).Where("id = ? AND owner_user_id = ?", key, scope.OwnerUserID).
			UpdateColumn("mutation_sequence", gorm.Expr("mutation_sequence + 1"))
		if lock.Error != nil {
			return lock.Error
		}
		if lock.RowsAffected != 1 {
			return ErrContextSummaryNotFound
		}
		var session ContextSummarySession
		if err := tx.Where("id = ?", key).First(&session).Error; err != nil {
			return err
		}
		if spec.NewLifecycleFromEpoch > 0 && session.LifecycleEpoch == spec.NewLifecycleFromEpoch {
			if session.ExpiresAt > now {
				return ErrContextSummaryConflict
			}
			// This explicit authenticated foreground write begins a new epoch;
			// it never restores the expired epoch. Publish the new receipt in
			// the same transaction, so any later validation/write failure rolls
			// back the activity and lifecycle transition too.
			update := tx.Model(&ContextSummarySession{}).
				Where("id = ? AND lifecycle_epoch = ? AND expires_at <= ?", key, spec.NewLifecycleFromEpoch, now).
				Updates(map[string]interface{}{"lifecycle_epoch": epoch, "last_user_activity_at": now, "expires_at": now + ContextSummaryRetention.Milliseconds()})
			if update.Error != nil {
				return update.Error
			}
			if update.RowsAffected != 1 {
				return ErrContextSummaryConflict
			}
			session.LifecycleEpoch, session.LastUserActivityAt, session.ExpiresAt = epoch, now, now+ContextSummaryRetention.Milliseconds()
		}
		if session.ExpiresAt <= now {
			return ErrContextSummaryExpired
		}
		if session.LifecycleEpoch != epoch {
			if epoch < session.LifecycleEpoch {
				return ErrContextSummaryExpired
			}
			return ErrContextSummaryConflict
		}
		err := tx.Where("id = ? AND scope_key = ?", id, key).First(&result).Error
		if err == nil {
			if !result.HasPayload {
				return ErrContextSummaryExpired
			}
			if result.SourceID != spec.SourceID || result.Branch != spec.Branch || result.LifecycleEpoch != epoch ||
				result.CheckpointDigest != spec.CheckpointDigest || result.HistoryDigest != spec.HistoryDigest || result.PayloadDigest != spec.PayloadDigest {
				return ErrContextSummaryConflict
			}
			result.ExpiresAt = session.ExpiresAt
			return nil // Preserve original ciphertext, revision and acceptance time.
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if spec.ExpectedEpoch == 0 && !created {
			return ErrContextSummaryConflict
		}
		var snapshot ContextSummarySnapshot
		read := tx.Select("lifecycle_epoch", "revision").Where("id = ?", contextSummaryKey(key, spec.Branch)).First(&snapshot).Error
		if read != nil && !errors.Is(read, gorm.ErrRecordNotFound) {
			return read
		}
		revision := int64(0)
		if read == nil && snapshot.LifecycleEpoch == epoch {
			revision = snapshot.Revision
		}
		if revision != spec.ExpectedSourceRevision {
			return ErrContextSummaryConflict
		}
		var budget struct {
			Count int64
			Bytes int64
		}
		if err := tx.Model(&ContextSummaryCheckpointImport{}).Select("COUNT(*) AS count, COALESCE(SUM(ciphertext_bytes), 0) AS bytes").
			Where("scope_key = ? AND lifecycle_epoch = ? AND has_payload = ?", key, epoch, true).Scan(&budget).Error; err != nil {
			return err
		}
		if budget.Count >= ContextSummaryCheckpointImportMaximum || budget.Bytes+int64(len(spec.Ciphertext)) > ContextSummaryCheckpointImportScopeBytes {
			return ErrContextSummaryQuota
		}
		result = ContextSummaryCheckpointImport{ID: id, ScopeKey: key, SourceID: spec.SourceID, Branch: spec.Branch,
			LifecycleEpoch: epoch, SourceRevision: revision, CheckpointDigest: spec.CheckpointDigest, HistoryDigest: spec.HistoryDigest, PayloadDigest: spec.PayloadDigest,
			Ciphertext: ContextSummaryCiphertext(spec.Ciphertext), CiphertextBytes: int64(len(spec.Ciphertext)), CreatedAt: now,
			ExpiresAt: session.ExpiresAt, HasPayload: true}
		return tx.Create(&result).Error
	})
	if err != nil {
		return nil, err
	}
	return &result, nil
}

// GetCheckpointImport never touches activity or changes a receipt. A real user
// event may extend the same session epoch; imported material follows that TTL.
func (s *ContextSummaryStore) GetCheckpointImport(ctx context.Context, scope ContextSummaryScope, receiptID string) (*ContextSummaryCheckpointImport, error) {
	key, err := s.scopeKey(scope)
	if err != nil || !validSummaryDigest(receiptID) {
		return nil, ErrContextSummaryInvalid
	}
	var result struct {
		ContextSummaryCheckpointImport
		EffectiveExpiresAt int64
	}
	err = s.db.WithContext(ctx).Table("context_summary_checkpoint_imports AS client_import").
		Select("client_import.*, summary_session.expires_at AS effective_expires_at").
		Joins("JOIN context_summary_sessions AS summary_session ON summary_session.id = client_import.scope_key").
		Where("client_import.id = ? AND client_import.scope_key = ? AND client_import.branch = ? AND client_import.has_payload = ? AND summary_session.expires_at > ? AND client_import.lifecycle_epoch = summary_session.lifecycle_epoch",
			receiptID, key, "main", true, s.now().UnixMilli()).First(&result).Error
	if err != nil {
		return nil, contextSummaryReadError(err)
	}
	result.ContextSummaryCheckpointImport.ExpiresAt = result.EffectiveExpiresAt
	return &result.ContextSummaryCheckpointImport, nil
}

func (s *ContextSummaryStore) ExpireCheckpointImportsBatch(ctx context.Context, limit int) (int64, error) {
	if s == nil || s.db == nil || limit < 1 || limit > 1000 {
		return 0, ErrContextSummaryInvalid
	}
	var candidates []ContextSummaryCheckpointImport
	err := s.db.WithContext(ctx).Table("context_summary_checkpoint_imports AS client_import").
		Select("client_import.id, client_import.scope_key, client_import.lifecycle_epoch").
		Joins("JOIN context_summary_sessions AS summary_session ON summary_session.id = client_import.scope_key").
		Where("client_import.has_payload = ? AND (summary_session.expires_at <= ? OR client_import.lifecycle_epoch <> summary_session.lifecycle_epoch)", true, s.now().UnixMilli()).
		Order("client_import.id ASC").Limit(limit).Find(&candidates).Error
	if err != nil {
		return 0, err
	}
	var count int64
	for _, candidate := range candidates {
		var changed int64
		err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			lock := tx.Model(&ContextSummarySession{}).Where("id = ?", candidate.ScopeKey).UpdateColumn("mutation_sequence", gorm.Expr("mutation_sequence + 1"))
			if lock.Error != nil {
				return lock.Error
			}
			if lock.RowsAffected == 0 {
				return nil
			}
			var session ContextSummarySession
			if err := tx.Where("id = ?", candidate.ScopeKey).First(&session).Error; err != nil {
				return err
			}
			if session.ExpiresAt > s.now().UnixMilli() && candidate.LifecycleEpoch == session.LifecycleEpoch {
				return nil
			}
			update := tx.Model(&ContextSummaryCheckpointImport{}).Where("id = ? AND has_payload = ?", candidate.ID, true).
				Updates(map[string]interface{}{"ciphertext": "", "ciphertext_bytes": 0, "has_payload": false})
			changed = update.RowsAffected
			return update.Error
		})
		if err != nil {
			return count, err
		}
		count += changed
	}
	return count, nil
}
