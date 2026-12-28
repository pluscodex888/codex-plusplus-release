package model

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"gorm.io/gorm"
)

const (
	// ContextSummaryProjectionPolicy identifies a derived destination view. It
	// never replaces the one authoritative ContextSummarySnapshot.
	ContextSummaryProjectionPolicy   = "aiot.context-summary.destination-projection.v1"
	ContextSummaryProjectionMaxBytes = 256 << 10
)

var ErrContextSummaryProjectionConflict = errors.New("context_summary_projection_conflict")

// ContextSummaryProjection is a durable, encrypted destination view of the
// shared summary. The key includes the exact channel/protocol recipe and the
// source/summary revisions, so a same-channel retry reuses one view while a
// changed source or incompatible destination gets a new derived record.
// It intentionally stores no raw credentials or provider-owned opaque state.
type ContextSummaryProjection struct {
	ID                    string `gorm:"primaryKey;size:64"`
	ScopeKey              string `gorm:"size:64;index:idx_summary_projection_scope,priority:1"`
	BranchKey             string `gorm:"size:64"`
	BranchID              string `gorm:"size:256"`
	LifecycleEpoch        int64  `gorm:"index:idx_summary_projection_scope,priority:2"`
	SourceRevision        int64
	SourceDigest          string `gorm:"size:64"`
	SummaryRevision       int64
	SummarySourceRevision int64
	CoverageDigest        string `gorm:"size:64"`
	DestinationProviderID string `gorm:"size:128;index:idx_summary_projection_destination,priority:1"`
	DestinationChannelID  string `gorm:"size:128;index:idx_summary_projection_destination,priority:2"`
	DestinationModel      string `gorm:"size:128;index:idx_summary_projection_destination,priority:3"`
	WireProtocol          string `gorm:"size:64"`
	Schema                string `gorm:"size:64"`
	RecipeDigest          string `gorm:"size:64"`
	ProjectionDigest      string `gorm:"size:64"`
	ProjectionCiphertext  ContextSummaryCiphertext
	State                 string `gorm:"size:32;index"`
	ActualProviderID      string `gorm:"size:128"`
	ActualModel           string `gorm:"size:128"`
	ActualInvocationID    string `gorm:"size:64"`
	CreatedAt             int64
	UpdatedAt             int64
	ExpiresAt             int64 `gorm:"index"`
}

type ContextSummaryProjectionSpec struct {
	Branch, DestinationProviderID, DestinationChannelID, DestinationModel  string
	WireProtocol, Schema, RecipeDigest, CoverageDigest                     string
	LifecycleEpoch, SourceRevision, SummaryRevision, SummarySourceRevision int64
	SourceDigest, ProjectionDigest                                         string
	ProjectionCiphertext                                                   string
	State, ActualProviderID, ActualModel, ActualInvocationID               string
	ExpiresAt                                                              int64
}

func ContextSummaryProjectionKey(scope ContextSummaryScope, spec ContextSummaryProjectionSpec) (string, error) {
	if scope.OwnerUserID <= 0 || len(scope.SessionID) == 0 || len(scope.SessionID) > 256 || len(spec.Branch) == 0 || len(spec.Branch) > 256 || spec.LifecycleEpoch < 1 || spec.SourceRevision < 1 || spec.SummaryRevision < 0 || spec.SummarySourceRevision < 0 || !validSummaryDigest(spec.SourceDigest) || !validSummaryDigest(spec.ProjectionDigest) {
		return "", ErrContextSummaryInvalid
	}
	for _, value := range []string{spec.DestinationProviderID, spec.DestinationChannelID, spec.DestinationModel, spec.WireProtocol, spec.Schema} {
		if strings.TrimSpace(value) == "" || len(value) > 256 {
			return "", ErrContextSummaryInvalid
		}
	}
	if spec.CoverageDigest != "" && !validSummaryDigest(spec.CoverageDigest) || spec.RecipeDigest != "" && !validSummaryDigest(spec.RecipeDigest) {
		return "", ErrContextSummaryInvalid
	}
	return contextSummaryKey(ContextSummaryProjectionPolicy, fmt.Sprint(scope.OwnerUserID), scope.SessionID, spec.Branch, fmt.Sprint(spec.LifecycleEpoch), fmt.Sprint(spec.SourceRevision), spec.SourceDigest, fmt.Sprint(spec.SummaryRevision), fmt.Sprint(spec.SummarySourceRevision), spec.CoverageDigest, spec.DestinationProviderID, spec.DestinationChannelID, spec.DestinationModel, spec.WireProtocol, spec.Schema, spec.RecipeDigest), nil
}

func validateContextSummaryProjectionSpec(spec ContextSummaryProjectionSpec) error {
	if spec.State != "ready" && spec.State != "pending" && spec.State != "failed" {
		return ErrContextSummaryInvalid
	}
	if spec.State == "ready" && (len(spec.ProjectionCiphertext) == 0 || len(spec.ProjectionCiphertext) > ContextSummaryProjectionMaxBytes) {
		return ErrContextSummaryInvalid
	}
	if len(spec.ProjectionCiphertext) > ContextSummaryProjectionMaxBytes {
		return ErrContextSummaryInvalid
	}
	return nil
}

// SaveProjection is idempotent for one immutable source/recipe key. A ready
// row is never overwritten by a different payload; callers must use the
// existing ciphertext. Pending/failed rows also cannot be silently retried,
// preserving uncertain external work for reconciliation.
func (s *ContextSummaryStore) SaveProjection(ctx context.Context, scope ContextSummaryScope, snapshot *ContextSummarySnapshot, spec ContextSummaryProjectionSpec) (*ContextSummaryProjection, bool, error) {
	if s == nil || snapshot == nil || validateContextSummaryProjectionSpec(spec) != nil || snapshot.SourceRevisionInvalid() {
		return nil, false, ErrContextSummaryInvalid
	}
	key, err := ContextSummaryProjectionKey(scope, spec)
	if err != nil {
		return nil, false, err
	}
	if snapshot.BranchID != spec.Branch || snapshot.LifecycleEpoch != spec.LifecycleEpoch || snapshot.Revision != spec.SourceRevision || snapshot.SourceDigest != spec.SourceDigest || snapshot.SummaryRevision != spec.SummaryRevision || snapshot.SummarySourceRevision != spec.SummarySourceRevision {
		return nil, false, ErrContextSummaryConflict
	}
	var row ContextSummaryProjection
	reused := false
	err = s.mutate(ctx, scope, true, func(tx *gorm.DB, session *ContextSummarySession, now int64) error {
		if session.LifecycleEpoch != snapshot.LifecycleEpoch {
			return ErrContextSummaryConflict
		}
		var current ContextSummarySnapshot
		if err := tx.Where("id = ? AND lifecycle_epoch = ?", snapshot.ID, session.LifecycleEpoch).First(&current).Error; err != nil {
			return contextSummaryReadError(err)
		}
		if current.BranchID != spec.Branch || current.LifecycleEpoch != spec.LifecycleEpoch || current.Revision != spec.SourceRevision || current.SourceDigest != spec.SourceDigest || current.SummaryRevision != spec.SummaryRevision || current.SummarySourceRevision != spec.SummarySourceRevision {
			return ErrContextSummaryConflict
		}
		err := tx.Where("id = ?", key).First(&row).Error
		if err == nil {
			if row.ScopeKey != session.ID || row.LifecycleEpoch != session.LifecycleEpoch || row.ProjectionDigest != spec.ProjectionDigest || row.State != "ready" || spec.State != "ready" {
				return ErrContextSummaryProjectionConflict
			}
			reused = true
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		row = ContextSummaryProjection{ID: key, ScopeKey: session.ID, BranchKey: contextSummaryKey(spec.Branch), BranchID: spec.Branch, LifecycleEpoch: session.LifecycleEpoch, SourceRevision: spec.SourceRevision, SourceDigest: spec.SourceDigest, SummaryRevision: spec.SummaryRevision, SummarySourceRevision: spec.SummarySourceRevision, CoverageDigest: spec.CoverageDigest, DestinationProviderID: spec.DestinationProviderID, DestinationChannelID: spec.DestinationChannelID, DestinationModel: spec.DestinationModel, WireProtocol: spec.WireProtocol, Schema: spec.Schema, RecipeDigest: spec.RecipeDigest, ProjectionDigest: spec.ProjectionDigest, ProjectionCiphertext: ContextSummaryCiphertext(spec.ProjectionCiphertext), State: spec.State, ActualProviderID: spec.ActualProviderID, ActualModel: spec.ActualModel, ActualInvocationID: spec.ActualInvocationID, CreatedAt: now, UpdatedAt: now, ExpiresAt: spec.ExpiresAt}
		return tx.Create(&row).Error
	})
	return &row, reused, err
}

// Projection returns a destination view only when its source epoch/revision
// still matches the authenticated current snapshot. It is a cache/derived
// view, never authorization for a request or a tool replay.
func (s *ContextSummaryStore) Projection(ctx context.Context, scope ContextSummaryScope, snapshot *ContextSummarySnapshot, spec ContextSummaryProjectionSpec) (*ContextSummaryProjection, error) {
	if s == nil || snapshot == nil {
		return nil, ErrContextSummaryInvalid
	}
	key, err := ContextSummaryProjectionKey(scope, spec)
	if err != nil {
		return nil, err
	}
	session, err := s.Session(ctx, scope)
	if err != nil || session.LifecycleEpoch != snapshot.LifecycleEpoch || session.ExpiresAt <= s.now().UnixMilli() {
		if err != nil {
			return nil, err
		}
		return nil, ErrContextSummaryExpired
	}
	current, err := s.Metadata(ctx, scope, spec.Branch)
	if err != nil || current.BranchID != spec.Branch || current.LifecycleEpoch != snapshot.LifecycleEpoch || current.LifecycleEpoch != spec.LifecycleEpoch || current.Revision != spec.SourceRevision || current.SourceDigest != spec.SourceDigest || current.SummaryRevision != spec.SummaryRevision || current.SummarySourceRevision != spec.SummarySourceRevision {
		if err != nil {
			return nil, err
		}
		return nil, ErrContextSummaryConflict
	}
	var row ContextSummaryProjection
	if err = s.db.WithContext(ctx).Where("id = ? AND scope_key = ? AND lifecycle_epoch = ? AND state = ?", key, session.ID, session.LifecycleEpoch, "ready").First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrContextSummaryNotFound
		}
		return nil, err
	}
	return &row, nil
}

// SourceRevisionInvalid is a small guard used by projection callers to avoid
// accepting an uninitialized snapshot from a failed admission path.
func (s *ContextSummarySnapshot) SourceRevisionInvalid() bool {
	return s == nil || s.Revision < 1 || !validSummaryDigest(s.SourceDigest)
}
