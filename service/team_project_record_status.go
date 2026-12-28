package service

import (
	"context"
	"errors"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

// ReadProjectRecordStatus only reads existing control-plane receipts. No
// creation, copy, model, object write, or network request is reachable here.
func (s TeamProjectArchiveService) ReadProjectRecordStatus(ctx context.Context, userID int, projectID string) (*dto.TeamProjectRecordStatus, error) {
	out, err := s.readExecutionRecordStatus(ctx, userID, projectID)
	if err != nil || !out.Available {
		return out, err
	}
	out.ProjectRecords, err = s.readUnifiedRecordStatus(ctx, userID, projectID, out.CaptureID)
	return out, err
}

func (s TeamProjectArchiveService) readExecutionRecordStatus(ctx context.Context, userID int, projectID string) (*dto.TeamProjectRecordStatus, error) {
	p, err := (TeamDashboardService{DB: s.DB, Now: s.Now}).project(ctx, userID, projectID)
	if err != nil {
		return nil, err
	}
	out := &dto.TeamProjectRecordStatus{SchemaVersion: "team-project-record-status/v1", ProjectID: p.ID, Scope: "execution_evidence", Stage: "waiting"}
	_, b, err := recordProjectScope(ctx, s, userID, projectID)
	if err != nil {
		out.Stage = "unavailable"
		out.UnavailableReason = teamDashboardString(teamRecordSafeError(err))
		return out, nil
	}
	out.Available = true
	var head model.TeamProjectFactCaptureHead
	err = s.DB.WithContext(ctx).First(&head, "scope_key = ?", teamScopeKey("project-fact-current/v1", p.OwnerKey, p.ID, p.UserID, p.AnswerUserID)).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	out.LastCheckedAt = teamRecordTime(head.LastCheckedAt)
	if head.ActiveCaptureID == "" {
		out.FailureCode = teamDashboardString(head.CopyFailureCode)
		out.NextRetryAt = teamRecordTime(head.NextCheckAt)
		return out, nil
	}
	var cut model.TeamProjectFactCapture
	if err = s.DB.WithContext(ctx).First(&cut, "id = ? AND owner_key = ? AND project_id = ?", head.ActiveCaptureID, p.OwnerKey, p.ID).Error; err != nil {
		return nil, err
	}
	if cut.BindingID != b.ID || cut.BindingRevision != b.Revision {
		out.Stage = "waiting"
		out.FailureCode = teamDashboardString("team_records_binding_successor_pending")
		return out, nil
	}
	out.CaptureID = teamDashboardString(cut.ID)
	out.DataVersion = teamDashboardString(cut.DataVersion)
	out.CapturedAt = teamRecordTime(cut.ObservedAt)
	out.Stage = "capture"
	out.FailureCode = teamDashboardString(cut.FailureCode)
	out.NextRetryAt = teamRecordTime(cut.NextRetryAt)
	counts, err := recordFactCounts(ctx, s.DB, cut.ID)
	if err != nil {
		return nil, err
	}
	if cut.State == "staged" || cut.State == "paging" || cut.State == "ready" {
		out.FactPages = &counts.Pages
		out.FactRows = &counts.Rows
		out.Stage = "paging"
	}
	var previous model.TeamProjectExecutionGit
	e := s.DB.WithContext(ctx).Where("owner_key = ? AND project_id = ? AND binding_id = ? AND binding_revision = ? AND state = ? AND capture_id <> ?", p.OwnerKey, p.ID, b.ID, b.Revision, "verified", cut.ID).Order("verified_at DESC,id DESC").First(&previous).Error
	if e != nil && !errors.Is(e, gorm.ErrRecordNotFound) {
		return nil, e
	}
	if e == nil {
		if err = s.executionGitVerifyCompletion(ctx, previous, b); err != nil {
			return nil, err
		}
		out.PreviousVerifiedCaptureID = teamDashboardString(previous.CaptureID)
		out.PreviousVerifiedCommit = teamDashboardString(previous.GitCommit)
	}
	if cut.State != "ready" {
		return out, nil
	}
	out.Stage = "execution_index"
	var index model.TeamProjectExecutionIndex
	err = s.DB.WithContext(ctx).First(&index, "capture_id = ? AND owner_key = ? AND project_id = ?", cut.ID, p.OwnerKey, p.ID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	out.ExecutionPages = &index.PageCount
	out.FailureCode = teamDashboardString(index.FailureCode)
	out.NextRetryAt = teamRecordTime(index.NextRetryAt)
	if index.State == "needs_review" {
		out.Stage = "needs_review"
		return out, nil
	}
	if index.State != "indexed" {
		return out, nil
	}
	out.Stage = "preparation"
	var publication model.TeamProjectExecutionGit
	err = recordGitQuery(s.DB.WithContext(ctx), *p, b, cut.ID).First(&publication).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	out.PublishedSteps = &publication.StepCount
	out.FailureCode = teamDashboardString(publication.FailureCode)
	out.NextRetryAt = teamRecordTime(publication.NextRetryAt)
	if publication.State == "verified" {
		if err = s.executionGitVerifyCompletion(ctx, publication, b); err != nil {
			return nil, err
		}
		out.Stage = "verified"
		out.GitCommit = teamDashboardString(publication.GitCommit)
		out.VerifiedAt = teamRecordTime(publication.VerifiedAt)
		return out, nil
	}
	if publication.State == "needs_review" {
		out.Stage = "needs_review"
		return out, nil
	}
	var prep model.TeamProjectExecutionArchivePage
	err = s.DB.WithContext(ctx).Select("state,failure_code,next_retry_at").Where("source_key = ?", teamScopeKey(teamExecutionArchiveSchema, p.OwnerKey, p.ID, cut.ID, publication.NextPage, b.ID, b.Revision)).First(&prep).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	if prep.FailureCode != "" {
		out.FailureCode = teamDashboardString(prep.FailureCode)
		out.NextRetryAt = teamRecordTime(prep.NextRetryAt)
	}
	if prep.State == "needs_review" {
		out.Stage = "needs_review"
	} else if prep.State == "prepared" || publication.NextPage > publication.PageCount {
		out.Stage = "publishing"
	}
	return out, nil
}

func teamRecordTime(value int64) *int64 {
	if value <= 0 {
		return nil
	}
	return &value
}
