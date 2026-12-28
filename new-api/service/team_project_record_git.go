package service

import (
	"context"
	"errors"
	"math"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const recordGitImplementation = "record-git-r493.1"
const recordGitSchema = "team.project-record.git/v1"

type recordGitCursor struct {
	Stage   string `json:"stage"`
	Source  int    `json:"source"`
	Page    int64  `json:"page"`
	Ordinal int    `json:"ordinal"`
}

type recordGitObject struct {
	Kind      string                 `json:"kind"`
	Before    recordGitCursor        `json:"before"`
	After     recordGitCursor        `json:"after"`
	Archive   TeamProjectBlobArchive `json:"archive"`
	Execution *executionGitPointer   `json:"execution,omitempty"`
}

func (s TeamProjectArchiveService) recordGitScope(ctx context.Context, db *gorm.DB, h model.TeamProjectRecordGit) (model.TeamProjectRepositoryBinding, TeamProjectRepositoryEntry, error) {
	var project model.TeamProject
	if err := db.WithContext(ctx).Select("id", "ai_enabled").First(&project, "id = ? AND owner_key = ?", h.ProjectID, h.OwnerKey).Error; err != nil {
		return model.TeamProjectRepositoryBinding{}, TeamProjectRepositoryEntry{}, err
	}
	if !project.AIEnabled {
		return model.TeamProjectRepositoryBinding{}, TeamProjectRepositoryEntry{}, errors.New("team_records_not_enabled")
	}
	var cut model.TeamProjectFactCapture
	if err := db.WithContext(ctx).First(&cut, "id = ? AND owner_key = ? AND project_id = ?", h.CaptureID, h.OwnerKey, h.ProjectID).Error; err != nil {
		return model.TeamProjectRepositoryBinding{}, TeamProjectRepositoryEntry{}, err
	}
	if cut.State != "ready" || cut.CancelRequested || cut.SourceDigest != h.FactDigest || cut.BindingID != h.BindingID || cut.BindingRevision != h.BindingRevision {
		return model.TeamProjectRepositoryBinding{}, TeamProjectRepositoryEntry{}, errors.New("team_record_git_cut_changed_or_canceled")
	}
	return s.executionGitScope(ctx, db, model.TeamProjectExecutionGit{OwnerKey: h.OwnerKey, ProjectID: h.ProjectID, BindingID: h.BindingID, BindingRevision: h.BindingRevision})
}

func recordGitCursorRead(h model.TeamProjectRecordGit) (recordGitCursor, error) {
	var cursor recordGitCursor
	if len(h.CursorJSON) > 4096 || TeamBytesDigest([]byte(h.CursorJSON)) != h.CursorSHA256 || common.DecodeJsonStrict([]byte(h.CursorJSON), &cursor) != nil || cursor.Source < 0 || cursor.Source > len(model.TeamProjectFactSourceSpecs()) || cursor.Page < 0 || cursor.Ordinal < 0 || cursor.Ordinal > 256 {
		return cursor, errors.New("team_record_git_cursor_invalid")
	}
	switch cursor.Stage {
	case "facts", "documents", "audit", "root", "done":
	default:
		return cursor, errors.New("team_record_git_stage_invalid")
	}
	return cursor, nil
}

func recordGitSetCursor(h *model.TeamProjectRecordGit, cursor recordGitCursor) error {
	raw, err := common.Marshal(cursor)
	if err != nil {
		return err
	}
	h.CursorJSON = model.TeamDocument(raw)
	h.CursorSHA256 = TeamBytesDigest(raw)
	return nil
}

// One durable bounded action, independent of the active-capture selector.
// It never creates a task, resets a business clock, or calls a model/tool.
func (s TeamProjectArchiveService) AdvanceProjectRecordGit(ctx context.Context, userID int, projectID, cutID, worker string) (*model.TeamProjectRecordGit, error) {
	if s.DB == nil || worker == "" || len(worker) > 128 {
		return nil, errors.New("team_record_git_worker_required")
	}
	ctx, cancel := context.WithTimeout(ctx, 70*time.Second)
	defer cancel()
	p, b, err := recordProjectScope(ctx, s, userID, projectID)
	if err != nil {
		return nil, err
	}
	cut, err := (TeamProjectFactPageService{DB: s.DB, Now: s.Now}).scope(ctx, s.DB, userID, projectID, cutID)
	if err != nil {
		return nil, err
	}
	if cut.State != "ready" {
		return nil, errors.New("team_record_git_facts_not_ready")
	}
	key := teamScopeKey(recordGitSchema, p.OwnerKey, p.ID, cutID, b.ID, b.Revision)
	var h model.TeamProjectRecordGit
	err = s.DB.WithContext(ctx).Where("source_key = ?", key).First(&h).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		if err = VerifyTeamProjectFactReady(ctx, s.DB, *cut); err != nil {
			return nil, err
		}
		h = model.TeamProjectRecordGit{ID: common.GetUUID(), SourceKey: key, OwnerKey: p.OwnerKey, ProjectID: p.ID, CaptureID: cutID, BindingID: b.ID, BindingRevision: b.Revision, FactDigest: cut.SourceDigest, State: "pending", Revision: 1, ObjectJSON: "null", ObjectSHA256: TeamBytesDigest([]byte("null")), TailJSON: "null", TailSHA256: TeamBytesDigest([]byte("null")), AuditTailSHA256: TeamBytesDigest([]byte("null")), CreatedAt: s.now(), UpdatedAt: s.now()}
		if err = recordGitSetCursor(&h, recordGitCursor{Stage: "facts"}); err != nil {
			return nil, err
		}
		if err = s.DB.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&h).Error; err != nil {
			return nil, err
		}
		if err = s.DB.WithContext(ctx).Where("source_key = ?", key).First(&h).Error; err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	if h.OwnerKey != p.OwnerKey || h.ProjectID != p.ID || h.CaptureID != cutID || h.BindingID != b.ID || h.BindingRevision != b.Revision || h.FactDigest != cut.SourceDigest || !executionGitValidPublicationID(h.ID) || h.Revision < 1 || h.Revision > math.MaxInt64-2 || h.StepCount < 0 || h.StepCount > math.MaxInt64-2 || h.AuditSequence < 0 || h.AuditSequence > h.StepCount || h.NextFile < 0 || h.FailureCount < 0 || h.FailureCount == math.MaxInt64 || h.ConsecutiveFailures < 0 || h.ConsecutiveFailures > h.FailureCount {
		return &h, errors.New("team_record_git_identity_invalid")
	}
	cursor, err := recordGitCursorRead(h)
	if err != nil {
		return &h, err
	}
	if _, _, err = s.recordGitScope(ctx, s.DB, h); err != nil {
		return &h, err
	}
	if err = s.recordGitTailCheck(ctx, h, b); err != nil {
		return &h, err
	}
	if h.State == "verified" {
		return &h, s.recordGitCompleted(ctx, h, b, cursor)
	}
	if h.State != "pending" && h.State != "retry_pending" && h.State != "needs_review" {
		return &h, errors.New("team_record_git_state_invalid")
	}
	if h.State == "needs_review" && h.FailedImplementation == recordGitImplementation {
		return &h, errors.New("team_record_git_repair_required")
	}
	if h.NextRetryAt > s.now() {
		return &h, errors.New("team_record_git_not_due")
	}
	claim := s.DB.WithContext(ctx).Model(&model.TeamProjectRecordGit{}).Where("id = ? AND revision = ? AND lease_until <= ?", h.ID, h.Revision, s.now()).Updates(map[string]any{"revision": h.Revision + 1, "lease_owner": worker, "lease_until": s.now() + 90, "state": "pending"})
	if claim.Error != nil {
		return &h, claim.Error
	}
	if claim.RowsAffected != 1 {
		return &h, errors.New("team_record_git_busy")
	}
	h.Revision++
	h.LeaseOwner = worker
	h.State = "pending"
	next := h
	var step *model.TeamProjectRecordGitStep
	if cursor.Stage == "audit" {
		err = s.recordGitAudit(ctx, &next, b)
	} else if h.ObjectJSON == "null" {
		err = s.recordGitPrepare(ctx, &next, *cut, *p, b, cursor)
	} else {
		step, err = s.recordGitPublish(ctx, &next, b, cursor)
	}
	if err == nil {
		next.Revision++
		next.LeaseOwner = ""
		next.LeaseUntil = 0
		next.NextRetryAt = 0
		next.ConsecutiveFailures = 0
		next.FailureCode = ""
		next.FailedImplementation = ""
		next.UpdatedAt = s.now()
		err = s.recordGitSave(ctx, h, next, step)
	}
	if err == nil {
		return &next, nil
	}
	finish, done := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer done()
	// Unknown COMMIT is reconciled from the exact persisted continuation.
	var current model.TeamProjectRecordGit
	if next.Revision > h.Revision && s.DB.WithContext(finish).First(&current, "id = ?", h.ID).Error == nil && current.Revision == next.Revision && current.StepCount == next.StepCount && current.CursorSHA256 == next.CursorSHA256 && current.ObjectSHA256 == next.ObjectSHA256 && current.NextFile == next.NextFile && current.TailSHA256 == next.TailSHA256 && current.AuditSequence == next.AuditSequence && current.AuditTailSHA256 == next.AuditTailSHA256 && current.State == next.State {
		if _, _, e := s.recordGitScope(finish, s.DB, current); e == nil {
			if e = s.recordGitTailCheck(finish, current, b); e == nil {
				return &current, nil
			}
		}
	}
	if e := s.recordGitFailure(finish, h, err); e != nil {
		return &h, e
	}
	return &h, err
}

func (s TeamProjectArchiveService) recordGitSave(ctx context.Context, before, next model.TeamProjectRecordGit, step *model.TeamProjectRecordGitStep) error {
	work := func(tx *gorm.DB) error {
		var p model.TeamProject
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&p, "id = ? AND owner_key = ?", before.ProjectID, before.OwnerKey).Error; err != nil {
			return err
		}
		var b model.TeamProjectRepositoryBinding
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&b, "id = ? AND revision = ?", before.BindingID, before.BindingRevision).Error; err != nil {
			return err
		}
		var cut model.TeamProjectFactCapture
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&cut, "id = ?", before.CaptureID).Error; err != nil {
			return err
		}
		if _, _, err := s.recordGitScope(ctx, tx, before); err != nil {
			return err
		}
		if step != nil {
			u := tx.Model(&model.TeamProjectRecordGitStep{}).Where("head_id = ? AND sequence = ? AND state = ? AND plan_sha256 = ?", step.HeadID, step.Sequence, "prepared", step.PlanSHA256).Select("state", "receipt_json", "receipt_sha256", "pointer_json", "pointer_sha256").Updates(step)
			if u.Error != nil {
				return u.Error
			}
			if u.RowsAffected != 1 {
				return errors.New("team_record_git_step_cas")
			}
		}
		u := tx.Model(&model.TeamProjectRecordGit{}).Where("id = ? AND revision = ? AND lease_owner = ?", before.ID, before.Revision, before.LeaseOwner).Select("*").Updates(&next)
		if u.Error != nil {
			return u.Error
		}
		if u.RowsAffected != 1 {
			return errors.New("team_record_git_claim_lost")
		}
		return nil
	}
	if s.recordGitTransaction != nil {
		return s.recordGitTransaction(s.DB.WithContext(ctx), work)
	}
	return s.DB.WithContext(ctx).Transaction(work)
}

func (s TeamProjectArchiveService) recordGitFailure(ctx context.Context, h model.TeamProjectRecordGit, cause error) error {
	code := teamRecordSafeError(cause)
	count := int64(1)
	if h.FailureCode == code && h.FailedImplementation == recordGitImplementation {
		count = h.ConsecutiveFailures + 1
	}
	state := "retry_pending"
	if count >= 3 {
		state = "needs_review"
	}
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		f := model.TeamProjectRecordGitFailure{HeadID: h.ID, AttemptRevision: h.Revision, Step: h.StepCount + 1, Code: code, Implementation: recordGitImplementation, OccurredAt: s.now()}
		if err := tx.Create(&f).Error; err != nil {
			return err
		}
		u := tx.Model(&model.TeamProjectRecordGit{}).Where("id = ? AND revision = ? AND lease_owner = ?", h.ID, h.Revision, h.LeaseOwner).Updates(map[string]any{"state": state, "lease_owner": "", "lease_until": 0, "next_retry_at": s.now() + (int64(60) << min(count-1, 5)), "failure_count": h.FailureCount + 1, "consecutive_failures": count, "failure_code": code, "failed_implementation": recordGitImplementation, "updated_at": s.now()})
		if u.Error != nil {
			return u.Error
		}
		if u.RowsAffected != 1 {
			return errors.New("team_record_git_failure_receipt_pending")
		}
		return nil
	})
}
