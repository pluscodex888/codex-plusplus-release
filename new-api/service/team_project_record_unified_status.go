package service

import (
	"context"
	"errors"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

func (s TeamProjectArchiveService) readUnifiedRecordStatus(ctx context.Context, userID int, projectID string, captureID *string) (*dto.TeamProjectUnifiedRecordStatus, error) {
	p, b, err := recordProjectScope(ctx, s, userID, projectID)
	if err != nil {
		return nil, err
	}
	out := &dto.TeamProjectUnifiedRecordStatus{Scope: "captured_project_records", CaptureID: captureID, Stage: "waiting"}
	db := s.DB.WithContext(ctx)
	verified := db.Model(&model.TeamProjectRecordGit{}).Select("1").Where("capture_id = team_project_fact_captures.id AND owner_key = ? AND project_id = ? AND binding_id = ? AND binding_revision = ? AND state = ?", p.OwnerKey, p.ID, b.ID, b.Revision, "verified")
	backlog := db.Model(&model.TeamProjectFactCapture{}).Where("owner_key = ? AND project_id = ? AND binding_id = ? AND binding_revision = ? AND state = ? AND cancel_requested = ?", p.OwnerKey, p.ID, b.ID, b.Revision, "ready", false).Where("NOT EXISTS (?)", verified)
	if err = backlog.Session(&gorm.Session{}).Count(&out.PendingCaptures).Error; err != nil {
		return nil, err
	}
	recordReview := db.Model(&model.TeamProjectRecordGit{}).Select("1").Where("capture_id = team_project_fact_captures.id AND owner_key = ? AND project_id = ? AND binding_id = ? AND binding_revision = ? AND state = ?", p.OwnerKey, p.ID, b.ID, b.Revision, "needs_review")
	executionReview := db.Model(&model.TeamProjectExecutionGit{}).Select("1").Where("capture_id = team_project_fact_captures.id AND owner_key = ? AND project_id = ? AND binding_id = ? AND binding_revision = ? AND state = ?", p.OwnerKey, p.ID, b.ID, b.Revision, "needs_review")
	indexReview := db.Model(&model.TeamProjectExecutionIndex{}).Select("1").Where("capture_id = team_project_fact_captures.id AND owner_key = ? AND project_id = ? AND state = ?", p.OwnerKey, p.ID, "needs_review")
	if err = backlog.Session(&gorm.Session{}).Where("EXISTS (?) OR EXISTS (?) OR EXISTS (?)", recordReview, executionReview, indexReview).Count(&out.ReviewCaptures).Error; err != nil {
		return nil, err
	}
	current := ""
	if captureID != nil {
		current = *captureID
	}
	out.Restoration, err = s.readRestorationStatus(ctx, *p, b, current)
	if err != nil {
		return nil, err
	}
	var previous model.TeamProjectRecordGit
	err = db.Where("owner_key = ? AND project_id = ? AND binding_id = ? AND binding_revision = ? AND state = ? AND capture_id <> ?", p.OwnerKey, p.ID, b.ID, b.Revision, "verified", current).Order("verified_at DESC,id DESC").First(&previous).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	if err == nil {
		if _, e := s.verifyRecordStatusHead(ctx, previous, b); e != nil {
			out.PreviousFailureCode = teamDashboardString(teamRecordSafeError(e))
		} else {
			out.PreviousVerifiedCaptureID = teamDashboardString(previous.CaptureID)
			out.PreviousVerifiedCommit = teamDashboardString(previous.GitCommit)
		}
	}
	if current == "" {
		return out, nil
	}
	var h model.TeamProjectRecordGit
	err = recordGitQuery(db, *p, b, current).First(&h).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	cursor, err := s.verifyRecordStatusHead(ctx, h, b)
	if err != nil {
		out.Stage = "integrity_failed"
		out.FailureCode = teamDashboardString(teamRecordSafeError(err))
		return out, nil
	}
	out.Stage = cursor.Stage
	out.PublishedSteps, out.AuditedSteps, out.FailureCount = &h.StepCount, &h.AuditSequence, &h.FailureCount
	out.FailureCode, out.NextRetryAt = teamDashboardString(h.FailureCode), teamRecordTime(h.NextRetryAt)
	switch {
	case h.State == "verified":
		out.Stage = "verified"
		out.GitCommit, out.VerifiedAt = teamDashboardString(h.GitCommit), teamRecordTime(h.VerifiedAt)
	case h.State == "needs_review":
		out.Stage = "needs_review"
	case h.NextRetryAt > s.now():
		out.Stage = "retry_wait"
	}
	return out, nil
}

// Verify server receipts without loading document bodies, contacting Git or
// repairing state. Invalid proof must never produce a successful UI badge.
func (s TeamProjectArchiveService) verifyRecordStatusHead(ctx context.Context, h model.TeamProjectRecordGit, b model.TeamProjectRepositoryBinding) (recordGitCursor, error) {
	if h.SourceKey != teamScopeKey(recordGitSchema, h.OwnerKey, h.ProjectID, h.CaptureID, b.ID, b.Revision) || !executionGitValidPublicationID(h.ID) || h.Revision < 1 || h.StepCount < 0 || h.AuditSequence < 0 || h.AuditSequence > h.StepCount || h.FailureCount < 0 {
		return recordGitCursor{}, errors.New("team_record_git_status_identity")
	}
	cursor, err := recordGitCursorRead(h)
	if err != nil {
		return cursor, err
	}
	if h.State != "pending" && h.State != "retry_pending" && h.State != "needs_review" && h.State != "verified" || h.State != "verified" && cursor.Stage == "done" {
		return cursor, errors.New("team_record_git_status_state")
	}
	if _, _, err = s.recordGitScope(ctx, s.DB, h); err != nil {
		return cursor, err
	}
	if err = s.recordGitTailCheck(ctx, h, b); err != nil {
		return cursor, err
	}
	if h.State == "verified" {
		err = s.recordGitCompleted(ctx, h, b, cursor)
	}
	return cursor, err
}
