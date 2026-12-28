package service

import (
	"context"
	"errors"
	"path"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const recordLookupImplementation = "record-lookup-r496.1"

// Every descriptor includes a 64-byte SHA and was frozen under a 2 MiB bound.
const recordLookupFileLimit = (2 << 20) / 64

func (s TeamProjectArchiveService) recordLookupHead(ctx context.Context, userID int, projectID, publicationID string) (*model.TeamProjectRecordGit, model.TeamProjectRepositoryBinding, error) {
	p, b, err := recordProjectScope(ctx, s, userID, projectID)
	if err != nil {
		return nil, b, err
	}
	var h model.TeamProjectRecordGit
	if !executionGitValidPublicationID(publicationID) {
		return nil, b, model.ErrTeamNotFound
	}
	if err = s.DB.WithContext(ctx).First(&h, "id = ? AND owner_key = ? AND project_id = ?", publicationID, p.OwnerKey, p.ID).Error; err != nil {
		return nil, b, err
	}
	if h.State != "verified" {
		return nil, b, errors.New("team_record_git_not_verified")
	}
	_, err = s.verifyRecordStatusHead(ctx, h, b)
	return &h, b, err
}

// Read one exact receipt and its immediate predecessor, not the full prefix.
func (s TeamProjectArchiveService) recordLookupStep(ctx context.Context, h model.TeamProjectRecordGit, b model.TeamProjectRepositoryBinding, sequence int64) (model.TeamProjectRecordGitStep, *recordGitPlan, error) {
	var step model.TeamProjectRecordGitStep
	if sequence < 1 || sequence > h.StepCount {
		return step, nil, errors.New("team_record_lookup_sequence_invalid")
	}
	if err := s.DB.WithContext(ctx).First(&step, "head_id = ? AND sequence = ?", h.ID, sequence).Error; err != nil {
		return step, nil, err
	}
	plan, _, err := recordGitReadStep(step, b.Branch)
	if err != nil {
		return step, nil, err
	}
	if plan.Root != path.Join(b.EvidencePrefix, "records", h.ID, plan.Version) || plan.Manifest.TotalFiles < 2 || plan.Manifest.TotalFiles > recordLookupFileLimit {
		return step, nil, errors.New("team_record_lookup_scope_invalid")
	}
	previousSHA := TeamBytesDigest([]byte("null"))
	if sequence > 1 {
		var previous model.TeamProjectRecordGitStep
		if err = s.DB.WithContext(ctx).First(&previous, "head_id = ? AND sequence = ?", h.ID, sequence-1).Error; err != nil {
			return step, nil, err
		}
		if _, _, err = recordGitReadStep(previous, b.Branch); err != nil {
			return step, nil, err
		}
		previousSHA = previous.PointerSHA256
	}
	raw, err := common.Marshal(plan.Manifest.Previous)
	if err != nil {
		return step, nil, err
	}
	if TeamBytesDigest(raw) != previousSHA {
		return step, nil, errors.New("team_record_lookup_chain_invalid")
	}
	if plan.Manifest.Kind != "root" {
		if err = s.recordGitCoverage(ctx, h, step, *plan, b.Branch); err != nil {
			return step, nil, err
		}
	} else if sequence != h.StepCount {
		return step, nil, errors.New("team_record_lookup_root_invalid")
	}
	return step, plan, nil
}

func (s TeamProjectArchiveService) recordLookupDocument(ctx context.Context, h model.TeamProjectRecordGit, plan recordGitPlan) (string, error) {
	if plan.Manifest.Kind != "documents" {
		return "", nil
	}
	c := plan.Manifest.Before
	var stored model.TeamProjectFactPage
	if err := s.DB.WithContext(ctx).First(&stored, "capture_id = ? AND page_kind = ? AND page_no = ?", h.CaptureID, "document_versions", c.Page).Error; err != nil {
		return "", err
	}
	page, err := teamFactPageDecode(stored)
	if err != nil {
		return "", err
	}
	if c.Ordinal < 0 || c.Ordinal >= len(page.Entries) {
		return "", errors.New("team_record_lookup_document_invalid")
	}
	return page.Entries[c.Ordinal].ID, nil
}

// Backfill old verified publications in bounded transactions. No Git writes,
// model calls, task clocks, or immutable publication rows are changed.
func (s TeamProjectArchiveService) AdvanceRecordLookup(ctx context.Context, userID int, projectID, publicationID string) (*model.TeamProjectRecordLookup, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	h, b, err := s.recordLookupHead(ctx, userID, projectID, publicationID)
	if err != nil {
		return nil, err
	}
	idx := model.TeamProjectRecordLookup{HeadID: h.ID, NextSequence: 1, Revision: 1, State: "pending"}
	if err = s.DB.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&idx).Error; err != nil {
		return nil, err
	}
	if err = s.DB.WithContext(ctx).First(&idx, "head_id = ?", h.ID).Error; err != nil {
		return nil, err
	}
	if idx.NextSequence < 1 || idx.NextSequence > h.StepCount+1 || idx.Revision < 1 {
		return &idx, errors.New("team_record_lookup_state_invalid")
	}
	if idx.State == "indexed" {
		if idx.NextSequence != h.StepCount+1 || idx.OpenFirstSequence != 0 {
			return &idx, errors.New("team_record_lookup_state_invalid")
		}
		return &idx, nil
	}
	if idx.State == "needs_review" && idx.FailedImplementation == recordLookupImplementation {
		return &idx, errors.New("team_record_lookup_repair_required")
	}
	if idx.NextRetryAt > s.now() {
		return &idx, errors.New("team_record_lookup_not_due")
	}
	before := idx
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var locked model.TeamProjectRecordLookup
		if e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&locked, "head_id = ?", h.ID).Error; e != nil {
			return e
		}
		if locked.Revision != before.Revision {
			return errors.New("team_record_lookup_busy")
		}
		scoped := s
		scoped.DB = tx
		if _, _, e := scoped.recordLookupHead(ctx, userID, projectID, publicationID); e != nil {
			return e
		}
		for n := 0; n < 32 && idx.NextSequence <= h.StepCount; n++ {
			step, plan, e := scoped.recordLookupStep(ctx, *h, b, idx.NextSequence)
			if e != nil {
				return e
			}
			m := plan.Manifest
			var object model.TeamProjectRecordObject
			if m.StartFile == 0 {
				if idx.OpenFirstSequence != 0 {
					return errors.New("team_record_lookup_parts_incomplete")
				}
				doc, e := scoped.recordLookupDocument(ctx, *h, *plan)
				if e != nil {
					return e
				}
				object = model.TeamProjectRecordObject{HeadID: h.ID, FirstSequence: step.Sequence, ObjectRef: m.ObjectRef, DocumentVersionID: doc, FirstPlanSHA256: step.PlanSHA256, TotalFiles: m.TotalFiles, State: "pending"}
				if e = tx.Create(&object).Error; e != nil {
					return e
				}
				idx.OpenFirstSequence = step.Sequence
			} else {
				if idx.OpenFirstSequence < 1 {
					return errors.New("team_record_lookup_parts_incomplete")
				}
				if e = tx.First(&object, "head_id = ? AND first_sequence = ?", h.ID, idx.OpenFirstSequence).Error; e != nil {
					return e
				}
			}
			if object.ObjectRef != m.ObjectRef || object.TotalFiles != m.TotalFiles || object.NextFile != m.StartFile {
				return errors.New("team_record_lookup_parts_incomplete")
			}
			object.NextFile = m.EndFile
			object.LastSequence = step.Sequence
			if m.EndFile == m.TotalFiles {
				object.State = "complete"
				idx.OpenFirstSequence = 0
			}
			if e = tx.Save(&object).Error; e != nil {
				return e
			}
			idx.NextSequence++
		}
		idx.State = "pending"
		if idx.NextSequence == h.StepCount+1 {
			if idx.OpenFirstSequence != 0 {
				return errors.New("team_record_lookup_parts_incomplete")
			}
			idx.State = "indexed"
		}
		idx.Revision++
		idx.FailureCode = ""
		idx.NextRetryAt = 0
		idx.ConsecutiveFailures = 0
		idx.FailedImplementation = ""
		update := tx.Model(&model.TeamProjectRecordLookup{}).Where("head_id = ? AND revision = ?", h.ID, before.Revision).Select("*").Updates(&idx)
		if update.Error != nil {
			return update.Error
		}
		if update.RowsAffected != 1 {
			return errors.New("team_record_lookup_busy")
		}
		return nil
	})
	if err == nil {
		return &idx, nil
	}
	finish, done := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer done()
	var persisted model.TeamProjectRecordLookup
	if s.DB.WithContext(finish).First(&persisted, "head_id = ?", h.ID).Error == nil && persisted.Revision == idx.Revision && idx.Revision > before.Revision && persisted.NextSequence == idx.NextSequence && persisted.OpenFirstSequence == idx.OpenFirstSequence && persisted.State == idx.State && persisted.FailureCount == idx.FailureCount && persisted.FailureCode == "" {
		return &persisted, nil
	}
	if err.Error() == "team_record_lookup_busy" {
		return &before, err
	}
	code := teamRecordSafeError(err)
	count := int64(1)
	if before.FailureCode == code && before.FailedImplementation == recordLookupImplementation {
		count = before.ConsecutiveFailures + 1
	}
	state := "retry_pending"
	if count >= 3 {
		state = "needs_review"
	}
	failureErr := s.DB.WithContext(finish).Transaction(func(tx *gorm.DB) error {
		u := tx.Model(&model.TeamProjectRecordLookup{}).Where("head_id = ? AND revision = ?", h.ID, before.Revision).Updates(map[string]any{"revision": before.Revision + 1, "state": state, "failure_code": code, "failure_count": before.FailureCount + 1, "consecutive_failures": count, "failed_implementation": recordLookupImplementation, "next_retry_at": s.now() + 60})
		if u.Error != nil {
			return u.Error
		}
		if u.RowsAffected != 1 {
			return errors.New("team_record_lookup_busy")
		}
		return tx.Create(&model.TeamProjectRecordLookupFailure{HeadID: h.ID, Revision: before.Revision + 1, Sequence: before.NextSequence, Code: code, OccurredAt: s.now()}).Error
	})
	if failureErr != nil {
		return &before, failureErr
	}
	return &before, err
}
