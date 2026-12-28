package model

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	ErrClientHistoryMetadataInvalid  = errors.New("client_history_metadata_invalid")
	ErrClientHistoryMetadataNotFound = errors.New("client_history_metadata_not_found")
	ErrClientHistoryMetadataConflict = errors.New("client_history_metadata_conflict")
	ErrClientHistoryMetadataRevoked  = errors.New("client_history_metadata_revoked")
	ErrClientHistoryMetadataStore    = errors.New("client_history_metadata_store_unavailable")
)

// ClientHistoryMetadata contains no conversation, ciphertext, summary, image,
// provider response, credential or TTL. Epoch fences explicit authorization
// reset/revocation only. Body retention and inactive-session cleanup must never
// delete this row or advance its epoch. The persistent row is also the tombstone
// that prevents a revoked scope from being recreated with epoch one.
type ClientHistoryMetadata struct {
	ID          string `gorm:"primaryKey;size:64"`
	OwnerUserID int    `gorm:"not null;index:idx_client_history_owner"`
	SessionID   string `gorm:"size:256;not null"`
	Epoch       int64  `gorm:"not null"`
	Revoked     bool   `gorm:"not null"`
	CreatedAt   int64  `gorm:"not null;autoCreateTime:false"`
	UpdatedAt   int64  `gorm:"not null;autoUpdateTime:false"`
}

// This store deliberately does not reuse ContextSummarySession lifecycle/TTL.
// ContextSummaryScope is only the existing owner+session value type; callers
// must obtain OwnerUserID from authenticated middleware, never a client packet.
type ClientHistoryMetadataStore struct {
	db  *gorm.DB
	now func() time.Time
}

func NewClientHistoryMetadataStore(db *gorm.DB, now func() time.Time) *ClientHistoryMetadataStore {
	if now == nil {
		now = time.Now
	}
	return &ClientHistoryMetadataStore{db: db, now: now}
}

func clientHistoryMetadataID(scope ContextSummaryScope) (string, error) {
	if scope.OwnerUserID <= 0 || scope.SessionID == "" || len(scope.SessionID) > 256 ||
		!utf8.ValidString(scope.SessionID) || strings.TrimSpace(scope.SessionID) != scope.SessionID ||
		strings.IndexFunc(scope.SessionID, unicode.IsControl) >= 0 {
		return "", ErrClientHistoryMetadataInvalid
	}
	raw, err := common.Marshal([]any{"client-history-authorization-v1", scope.OwnerUserID, scope.SessionID})
	if err != nil {
		return "", ErrClientHistoryMetadataInvalid
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func (s *ClientHistoryMetadataStore) key(scope ContextSummaryScope) (string, error) {
	if s == nil || s.db == nil || s.now == nil {
		return "", ErrClientHistoryMetadataStore
	}
	return clientHistoryMetadataID(scope)
}

func validateClientHistoryMetadata(row *ClientHistoryMetadata, scope ContextSummaryScope, key string) error {
	if row == nil || row.ID != key || row.OwnerUserID != scope.OwnerUserID || row.SessionID != scope.SessionID ||
		row.Epoch < 1 || row.CreatedAt <= 0 || row.UpdatedAt < row.CreatedAt {
		return ErrClientHistoryMetadataInvalid
	}
	return nil
}

// Read never creates, refreshes or repairs metadata. Existing v5 packets MUST
// use Read: a missing row/storage failure cannot be replaced by epoch one or by
// the epoch supplied in the packet. Recheck this metadata before actual dispatch
// if authorization may have changed since opening the packet.
func (s *ClientHistoryMetadataStore) Read(ctx context.Context, scope ContextSummaryScope) (*ClientHistoryMetadata, error) {
	key, err := s.key(scope)
	if err != nil {
		return nil, err
	}
	var row ClientHistoryMetadata
	err = s.db.WithContext(ctx).Where("id = ? AND owner_user_id = ? AND session_id = ?", key, scope.OwnerUserID, scope.SessionID).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrClientHistoryMetadataNotFound
	}
	if err != nil {
		// A failed query is not a missing/revoked authorization record. Keep
		// the database cause while exposing the same store-unavailable class
		// used by request-local admission reuse; a first read still fails.
		return nil, errors.Join(ErrClientHistoryMetadataStore, err)
	}
	if err = validateClientHistoryMetadata(&row, scope, key); err != nil {
		return nil, err
	}
	if row.Revoked {
		return &row, ErrClientHistoryMetadataRevoked
	}
	return &row, nil
}

// GetOrCreate is only for a genuinely new scope without a carried v5 packet.
// The unique key and dialect-aware conflict insert permit simultaneous first
// requests across replicas. Existing rows (including revoked tombstones) are
// never updated, renewed, reset or made valid by this method.
func (s *ClientHistoryMetadataStore) GetOrCreate(ctx context.Context, scope ContextSummaryScope) (*ClientHistoryMetadata, error) {
	key, err := s.key(scope)
	if err != nil {
		return nil, err
	}
	stamp := s.now().UnixMilli()
	if stamp <= 0 {
		return nil, ErrClientHistoryMetadataInvalid
	}
	row := ClientHistoryMetadata{ID: key, OwnerUserID: scope.OwnerUserID, SessionID: scope.SessionID,
		Epoch: 1, CreatedAt: stamp, UpdatedAt: stamp}
	if err = s.db.WithContext(ctx).Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "id"}}, DoNothing: true}).Create(&row).Error; err != nil {
		return nil, err
	}
	return s.Read(ctx, scope)
}

// Reset explicitly invalidates previous packets in an active scope. It cannot
// undo revocation; Reactivate is a separate authorized action. expectedEpoch is
// a CAS fence, not authorization. Only the normal authenticated reset handler
// may call this; a history-read failure must never call it as recovery.
func (s *ClientHistoryMetadataStore) Reset(ctx context.Context, scope ContextSummaryScope, expectedEpoch int64) (*ClientHistoryMetadata, error) {
	return s.transition(ctx, scope, expectedEpoch, false, false)
}

// Revoke advances the epoch and leaves a persistent denied tombstone. Repeated
// stale operations fail their fence instead of incrementing the epoch again.
func (s *ClientHistoryMetadataStore) Revoke(ctx context.Context, scope ContextSummaryScope, expectedEpoch int64) (*ClientHistoryMetadata, error) {
	return s.transition(ctx, scope, expectedEpoch, false, true)
}

// Reactivate requires an explicit authorized restore action on the current
// revoked epoch. It advances once more so packets predating revocation remain
// invalid. It is not called by GetOrCreate, ordinary reads or TTL cleanup.
func (s *ClientHistoryMetadataStore) Reactivate(ctx context.Context, scope ContextSummaryScope, expectedEpoch int64) (*ClientHistoryMetadata, error) {
	return s.transition(ctx, scope, expectedEpoch, true, false)
}

func (s *ClientHistoryMetadataStore) transition(ctx context.Context, scope ContextSummaryScope, expectedEpoch int64, wasRevoked, revoked bool) (*ClientHistoryMetadata, error) {
	key, err := s.key(scope)
	if err != nil {
		return nil, err
	}
	const maxEpoch = int64(1<<63 - 1)
	if expectedEpoch <= 0 || expectedEpoch >= maxEpoch {
		return nil, ErrClientHistoryMetadataInvalid
	}
	stamp := s.now().UnixMilli()
	if stamp <= 0 {
		return nil, ErrClientHistoryMetadataInvalid
	}
	var row ClientHistoryMetadata
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		result := tx.Model(&ClientHistoryMetadata{}).
			Where("id = ? AND owner_user_id = ? AND session_id = ? AND epoch = ? AND revoked = ? AND updated_at <= ?",
				key, scope.OwnerUserID, scope.SessionID, expectedEpoch, wasRevoked, stamp).
			Updates(map[string]any{"epoch": expectedEpoch + 1, "revoked": revoked, "updated_at": stamp})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrClientHistoryMetadataConflict
		}
		if err := tx.Where("id = ? AND owner_user_id = ? AND session_id = ?", key, scope.OwnerUserID, scope.SessionID).Take(&row).Error; err != nil {
			return err
		}
		if err := validateClientHistoryMetadata(&row, scope, key); err != nil {
			return err
		}
		if row.Epoch != expectedEpoch+1 || row.Revoked != revoked {
			return ErrClientHistoryMetadataConflict
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &row, nil
}
