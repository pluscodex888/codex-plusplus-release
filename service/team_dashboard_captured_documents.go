package service

import (
	"context"
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

const teamDocumentCurrentVersion = "documents-current"
const teamDocumentCapturePrefix = "fact-documents-v1:"

func teamDocumentCapturedVersion(version string) bool {
	return version == teamDocumentCurrentVersion || strings.HasPrefix(version, teamDocumentCapturePrefix)
}

func (s TeamDashboardService) documentCapture(ctx context.Context, p model.TeamProject, version string) (*model.TeamProjectFactCapture, error) {
	id := strings.TrimPrefix(version, teamDocumentCapturePrefix)
	if version == teamDocumentCurrentVersion {
		var head model.TeamProjectFactCaptureHead
		err := s.DB.WithContext(ctx).First(&head, "scope_key = ?", teamScopeKey("project-fact-current/v1", p.OwnerKey, p.ID, p.UserID, p.AnswerUserID)).Error
		if errors.Is(err, gorm.ErrRecordNotFound) || err == nil && head.ActiveCaptureID == "" {
			return nil, teamProtocolError("team_document_capture_pending", 409, "project document version is waiting for maintenance")
		}
		if err != nil {
			return nil, err
		}
		id = head.ActiveCaptureID
	}
	if !strings.HasPrefix(version, teamDocumentCapturePrefix) && version != teamDocumentCurrentVersion || !validTeamIdentifier(id) {
		return nil, teamProtocolError("team_document_capture_invalid", 409, "document data version is invalid")
	}
	_, cut, err := authorizeCapturedExecution(ctx, s.DB, p.UserID, p.ID, id)
	if err != nil && (err.Error() == "team_fact_current_authorization_changed" || err.Error() == "team_captured_execution_authorization_required") {
		return nil, teamProtocolError("team_document_repository_authorization_required", 403, "project repository authorization is no longer available")
	}
	return cut, err
}

func (s TeamDashboardService) capturedDocuments(ctx context.Context, p model.TeamProject, documentID string, q TeamDashboardQuery, limit int) (*dto.TeamDashboardDocumentList, error) {
	if q.Cursor != "" && q.DataVersion == teamDocumentCurrentVersion {
		return nil, teamProtocolError("team_dashboard_version_required", 409, "continuation requires its original data_version")
	}
	cut, err := s.documentCapture(ctx, p, q.DataVersion)
	if err != nil {
		return nil, err
	}
	version := teamDocumentCapturePrefix + cut.ID
	cursor, err := readTeamDashboardCursor(q.Cursor, teamScopeKey("captured-documents/v1", p.OwnerKey, p.ID, documentID, q.TaskID, q.Kind), version)
	if err != nil {
		return nil, err
	}
	if cursor.Offset != 0 {
		return nil, teamProtocolError("team_dashboard_cursor_invalid", 409, "document cursor must use its fixed key")
	}
	query := s.DB.WithContext(ctx).Model(&model.TeamCaptureProjectDocumentVersion{}).Omit("content", "object_ref").Where("capture_id = ? AND owner_key = ? AND project_id = ? AND id > ? AND (source_kind IS NULL OR source_kind <> ?)", cut.ID, p.OwnerKey, p.ID, cursor.After, "execution_original_frozen")
	if documentID != "" {
		query = query.Where("document_id = ?", documentID)
	}
	if q.Kind != "" {
		query = query.Where("kind = ?", q.Kind)
	}
	var rows []model.TeamCaptureProjectDocumentVersion
	if err = query.Order("id").Limit(limit + 1).Find(&rows).Error; err != nil {
		return nil, err
	}
	result := &dto.TeamDashboardDocumentList{Items: []dto.TeamDashboardDocument{}, DataVersion: version, CoverageGaps: []string{}}
	more := len(rows) > limit
	if more {
		rows = rows[:limit]
	}
	for _, row := range rows {
		cursor.After = row.ID
		// A nullable adopted-list cannot assert either adoption or its absence.
		if row.DocumentID == nil || row.LogicalPath == nil || row.Kind == nil || row.Revision == nil || row.ContentSHA256 == nil || row.AdoptedTaskIDsJSON == nil {
			result.CoverageGaps = append(result.CoverageGaps, "document_metadata_incomplete:"+row.ID)
			continue
		}
		adopted := []string{}
		if *row.AdoptedTaskIDsJSON != "" && (common.Unmarshal([]byte(*row.AdoptedTaskIDsJSON), &adopted) != nil || adopted == nil) {
			result.CoverageGaps = append(result.CoverageGaps, "document_adoption_invalid:"+row.ID)
			continue
		}
		if q.TaskID != "" && !containsTeamString(adopted, q.TaskID) {
			continue
		}
		received := (*int64)(nil)
		size := (*int64)(nil)
		if row.ReceivedAt != nil {
			received = teamDashboardTime(*row.ReceivedAt)
		}
		if received != nil && row.Bytes != nil && *row.Bytes >= 0 {
			size = row.Bytes
		}
		availability := "unknown"
		if row.Availability != nil && *row.Availability != "" {
			availability = *row.Availability
		}
		result.Items = append(result.Items, dto.TeamDashboardDocument{DocumentID: *row.DocumentID, VersionID: row.ID, LogicalPath: *row.LogicalPath, Kind: *row.Kind, Revision: *row.Revision, ContentSHA256: *row.ContentSHA256, Bytes: size, ReceivedAt: received, SourceGitCommit: row.SourceGitCommit, ArchiveGitCommit: row.ArchiveGitCommit, Availability: availability, AdoptedTaskIDs: adopted})
	}
	if more {
		result.NextCursor = writeTeamDashboardCursor(cursor)
	}
	if len(rows) == 0 && q.Cursor == "" {
		result.CoverageGaps = append(result.CoverageGaps, "no_documents_matching_fixed_version")
	}
	return result, nil
}

// DocumentRecord is the common selector for preview and streamed download.
// It returns one authorized immutable source row, never a caller path.
func (s TeamDashboardService) DocumentRecord(ctx context.Context, userID int, projectID, documentID, versionID, dataVersion string) (*model.TeamProject, *model.TeamProjectDocumentVersion, error) {
	p, err := s.project(ctx, userID, projectID)
	if err != nil {
		return nil, nil, err
	}
	if !validTeamIdentifier(documentID) || !validTeamIdentifier(versionID) {
		return nil, nil, model.ErrTeamNotFound
	}
	query := s.DB.WithContext(ctx).Model(&model.TeamProjectDocumentVersion{})
	if dataVersion != "" {
		if !strings.HasPrefix(dataVersion, teamDocumentCapturePrefix) {
			return nil, nil, teamProtocolError("team_document_capture_invalid", 409, "document body requires a fixed data version")
		}
		cut, e := s.documentCapture(ctx, *p, dataVersion)
		if e != nil {
			return nil, nil, e
		}
		query = s.DB.WithContext(ctx).Table((model.TeamCaptureProjectDocumentVersion{}).TableName()).Where("capture_id = ? AND bytes IS NOT NULL AND received_at IS NOT NULL AND content_sha256 IS NOT NULL AND content_encoding IS NOT NULL", cut.ID)
	}
	var row model.TeamProjectDocumentVersion
	err = query.Where("id = ? AND document_id = ? AND project_id = ? AND owner_key = ? AND (source_kind IS NULL OR source_kind <> ?)", versionID, documentID, p.ID, p.OwnerKey, "execution_original_frozen").Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil, model.ErrTeamNotFound
	}
	if err != nil {
		return nil, nil, err
	}
	return p, &row, nil
}
