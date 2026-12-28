package service

import (
	"context"
	"errors"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

func teamDashboardDocument(row model.TeamProjectDocumentVersion) dto.TeamDashboardDocument {
	adopted := []string{}
	if row.AdoptedTaskIDsJSON != "" {
		_ = common.Unmarshal([]byte(row.AdoptedTaskIDsJSON), &adopted)
	}
	availability := row.Availability
	if availability == "" {
		availability = "unknown"
	}
	var bytes *int64
	if row.ReceivedAt > 0 && row.Bytes >= 0 {
		n := row.Bytes
		bytes = &n
	}
	return dto.TeamDashboardDocument{DocumentID: row.DocumentID, VersionID: row.ID, LogicalPath: row.LogicalPath, Kind: row.Kind, Revision: row.Revision, ContentSHA256: row.ContentSHA256, Bytes: bytes, ReceivedAt: teamDashboardTime(row.ReceivedAt), SourceGitCommit: teamDashboardString(row.SourceGitCommit), ArchiveGitCommit: teamDashboardString(row.ArchiveGitCommit), Availability: availability, AdoptedTaskIDs: adopted}
}

func (s TeamDashboardService) Documents(ctx context.Context, userID int, projectID, documentID string, q TeamDashboardQuery) (*dto.TeamDashboardDocumentList, error) {
	limit, err := teamDashboardLimit(q.Limit)
	if err != nil {
		return nil, err
	}
	p, err := s.project(ctx, userID, projectID)
	if err != nil {
		return nil, err
	}
	if documentID != "" && !validTeamIdentifier(documentID) || q.TaskID != "" && !validTeamIdentifier(q.TaskID) || len(q.Kind) > 64 {
		return nil, teamProtocolError("team_dashboard_filter_invalid", 400, "invalid document filter")
	}
	if teamDocumentCapturedVersion(q.DataVersion) {
		return s.capturedDocuments(ctx, *p, documentID, q, limit)
	}
	query := s.DB.WithContext(ctx).Omit("content", "object_ref").Where("owner_key = ? AND project_id = ? AND (source_kind IS NULL OR source_kind <> ?)", p.OwnerKey, p.ID, "execution_original_frozen")
	if documentID != "" {
		query = query.Where("document_id = ?", documentID)
	}
	if q.Kind != "" {
		query = query.Where("kind = ?", q.Kind)
	}
	var rows []model.TeamProjectDocumentVersion
	if err = query.Order("id").Limit(teamDashboardCaptureLimit + 1).Find(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) > teamDashboardCaptureLimit {
		return nil, teamProtocolError("team_dashboard_capture_limit", 409, "narrow the document filter")
	}
	items := []dto.TeamDashboardDocument{}
	for _, row := range rows {
		item := teamDashboardDocument(row)
		if q.TaskID != "" && !containsTeamString(item.AdoptedTaskIDs, q.TaskID) {
			continue
		}
		items = append(items, item)
	}
	content, err := common.Marshal(items)
	if err != nil {
		return nil, err
	}
	version := "documents-" + TeamBytesDigest(content)
	if q.DataVersion != "" && q.DataVersion != version {
		return nil, teamProtocolError("team_dashboard_version_changed", 409, "document versions changed")
	}
	cursor, err := readTeamDashboardCursor(q.Cursor, teamScopeKey("team-dashboard-documents", p.OwnerKey, p.ID, documentID, q.TaskID, q.Kind), version)
	if err != nil {
		return nil, err
	}
	if cursor.Offset > len(items) {
		return nil, teamProtocolError("team_dashboard_cursor_invalid", 409, "document cursor exceeds this version")
	}
	end := cursor.Offset + limit
	if end > len(items) {
		end = len(items)
	}
	result := &dto.TeamDashboardDocumentList{Items: items[cursor.Offset:end], DataVersion: version, CoverageGaps: []string{}}
	if len(rows) == 0 {
		result.CoverageGaps = append(result.CoverageGaps, "document_catalog_not_received")
	}
	if end < len(items) {
		cursor.Offset = end
		result.NextCursor = writeTeamDashboardCursor(cursor)
	}
	return result, nil
}

func (s TeamDashboardService) DocumentBody(ctx context.Context, userID int, projectID, documentID, versionID string, versions ...string) (*dto.TeamDashboardDocumentBody, error) {
	version := ""
	if len(versions) > 0 {
		version = versions[0]
	}
	p, document, err := s.ResolvedDocumentRecord(ctx, userID, projectID, documentID, versionID, version)
	if err != nil {
		return nil, err
	}
	row := *document
	if row.ReceivedAt <= 0 || row.ContentSHA256 == "" {
		return nil, teamProtocolError("team_document_not_received", 409, "document body has not been received")
	}
	if row.Bytes < 0 || row.Bytes > TeamDashboardDocumentBodyLimit {
		return nil, teamProtocolError("team_document_body_too_large", 413, "document requires the controlled download endpoint")
	}
	var body []byte
	if row.Content != nil {
		body, err = TeamProjectDocumentBytes(row)
		if err != nil {
			return nil, teamProtocolError("team_document_integrity_failed", 409, "stored document body needs reconciliation")
		}
	} else if row.ContentEncoding == "object-v1" {
		store, loadErr := ConfiguredTeamProjectBlobStore(s.DB)
		if loadErr != nil {
			return nil, loadErr
		}
		stream, openErr := store.OpenStream(ctx, p.OwnerKey, p.ID, row.ObjectRef, 0, -1)
		if errors.Is(openErr, gorm.ErrRecordNotFound) {
			return nil, teamProtocolError("team_document_body_unavailable", 409, "stored document body is unavailable; restore the archived version")
		}
		if openErr != nil {
			return nil, openErr
		}
		defer stream.Close()
		body, err = io.ReadAll(io.LimitReader(stream, TeamDashboardDocumentBodyLimit+1))
		if err != nil {
			return nil, teamProtocolError("team_document_integrity_failed", 409, "stored document body needs reconciliation")
		}
	} else if s.ReadContent != nil {
		body, err = s.ReadContent(ctx, row)
		if err != nil {
			return nil, teamProtocolError("team_document_body_unavailable", 409, "stored document body is unavailable")
		}
	} else {
		return nil, teamProtocolError("team_document_body_unavailable", 409, "stored document body is unavailable")
	}
	if len(body) > TeamDashboardDocumentBodyLimit {
		return nil, teamProtocolError("team_document_body_too_large", 413, "document requires the controlled download endpoint")
	}
	if int64(len(body)) != row.Bytes || TeamBytesDigest(body) != row.ContentSHA256 {
		return nil, teamProtocolError("team_document_integrity_failed", 409, "stored document body needs reconciliation")
	}
	if !utf8.Valid(body) || strings.IndexByte(string(body), 0) >= 0 {
		return nil, teamProtocolError("team_document_binary_download_required", 415, "binary document requires the controlled download endpoint")
	}
	return &dto.TeamDashboardDocumentBody{Document: teamDashboardDocument(row), ContentType: row.ContentType, Content: string(body)}, nil
}

func teamDashboardManifest(raw model.TeamDocument) ([]dto.TeamDashboardEvidence, []string, error) {
	if raw == "" {
		return []dto.TeamDashboardEvidence{}, []string{"evidence_manifest_missing"}, nil
	}
	var m struct {
		Evidence     []dto.TeamDashboardEvidence `json:"evidence"`
		CoverageGaps []string                    `json:"coverage_gaps"`
	}
	if err := common.Unmarshal([]byte(raw), &m); err != nil {
		return nil, nil, teamProtocolError("team_evidence_manifest_invalid", 409, "evidence manifest needs reconciliation")
	}
	if m.Evidence == nil {
		m.Evidence = []dto.TeamDashboardEvidence{}
	}
	if m.CoverageGaps == nil {
		m.CoverageGaps = []string{}
	}
	return m.Evidence, m.CoverageGaps, nil
}

func (s TeamDashboardService) EvidenceVersions(ctx context.Context, userID int, projectID string, q TeamDashboardQuery) (*dto.TeamDashboardEvidenceList, error) {
	var result *dto.TeamDashboardEvidenceList
	err := s.readSnapshot(ctx, func(reader TeamDashboardService) error {
		var e error
		result, e = reader.evidenceVersions(ctx, userID, projectID, q)
		return e
	})
	return result, err
}

func (s TeamDashboardService) evidenceVersions(ctx context.Context, userID int, projectID string, q TeamDashboardQuery) (*dto.TeamDashboardEvidenceList, error) {
	limit, err := teamDashboardLimit(q.Limit)
	if err != nil {
		return nil, err
	}
	p, err := s.project(ctx, userID, projectID)
	if err != nil {
		return nil, err
	}
	var rows []model.TeamProjectProgressSnapshot
	query := s.DB.WithContext(ctx).Select("id,data_version,archive_state,manifest_sha256,git_commit,verified_remote_ref,verified_remote_commit,verified_at,archive_error_code").Where("owner_key = ? AND project_id = ?", p.OwnerKey, p.ID)
	if err = query.Order("id").Limit(teamDashboardCaptureLimit + 1).Find(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) > teamDashboardCaptureLimit {
		return nil, teamProtocolError("team_dashboard_capture_limit", 409, "archive directory exceeds the view budget")
	}
	body, err := common.Marshal(rows)
	if err != nil {
		return nil, err
	}
	version := "evidence-" + TeamBytesDigest(body)
	if q.DataVersion != "" && q.DataVersion != version {
		return nil, teamProtocolError("team_dashboard_version_changed", 409, "evidence directory changed")
	}
	cursor, err := readTeamDashboardCursor(q.Cursor, teamScopeKey("team-dashboard-evidence", p.OwnerKey, p.ID), version)
	if err != nil {
		return nil, err
	}
	if cursor.Offset > len(rows) {
		return nil, teamProtocolError("team_dashboard_cursor_invalid", 409, "evidence cursor exceeds this version")
	}
	end := cursor.Offset + limit
	if end > len(rows) {
		end = len(rows)
	}
	result := &dto.TeamDashboardEvidenceList{Items: []dto.TeamDashboardEvidenceVersion{}, DataVersion: version}
	if end < len(rows) {
		next := cursor
		next.Offset = end
		result.NextCursor = writeTeamDashboardCursor(next)
	}
	for _, indexed := range rows[cursor.Offset:end] {
		var row model.TeamProjectProgressSnapshot
		if err = s.DB.WithContext(ctx).Omit("payload_json").Where("id = ? AND owner_key = ? AND project_id = ?", indexed.ID, p.OwnerKey, p.ID).First(&row).Error; err != nil {
			return nil, err
		}
		if row.ManifestJSON != "" && TeamBytesDigest([]byte(row.ManifestJSON)) != row.ManifestSHA256 {
			return nil, teamProtocolError("team_evidence_manifest_invalid", 409, "evidence manifest digest mismatch")
		}
		evidence, gaps, e := teamDashboardManifest(row.ManifestJSON)
		if e != nil {
			return nil, e
		}
		repository, _, e := s.repository(ctx, *p, row.BindingID)
		if e != nil {
			return nil, e
		}
		result.Items = append(result.Items, dto.TeamDashboardEvidenceVersion{DataVersion: row.DataVersion, CapturedAt: teamDashboardTime(row.CapturedAt), Repository: repository, Archive: teamDashboardArchive(&row), VerifiedRemoteRef: teamDashboardString(row.VerifiedRemoteRef), VerifiedRemoteCommit: teamDashboardString(row.VerifiedRemoteCommit), Evidence: evidence, CoverageGaps: gaps})
	}
	return result, nil
}
