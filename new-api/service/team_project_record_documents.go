package service

import (
	"context"
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

type TeamProjectDocumentRestoreProgress struct {
	State         string `json:"state"`
	VersionID     string `json:"version_id"`
	DataVersion   string `json:"data_version"`
	ReceivedBytes int64  `json:"received_bytes"`
	Bytes         int64  `json:"bytes"`
}

func (s TeamDashboardService) ResolvedDocumentRecord(ctx context.Context, userID int, projectID, documentID, versionID, dataVersion string) (*model.TeamProject, *model.TeamProjectDocumentVersion, error) {
	p, row, err := s.DocumentRecord(ctx, userID, projectID, documentID, versionID, dataVersion)
	if err != nil {
		return nil, nil, err
	}
	if err = s.localRecordDocument(ctx, *p, row, dataVersion); err != nil {
		return nil, nil, err
	}
	return p, row, nil
}

// Bind the derived locator back to its canonical frozen page, not the live
// document table or a caller-supplied object identifier.
func (s TeamProjectArchiveService) recordDocumentObject(ctx context.Context, userID int, projectID, cutID, versionID string) (*model.TeamProjectRecordGit, *model.TeamProjectRecordObject, error) {
	p, b, err := recordProjectScope(ctx, s, userID, projectID)
	if err != nil {
		return nil, nil, err
	}
	var h model.TeamProjectRecordGit
	if err = recordGitQuery(s.DB.WithContext(ctx), *p, b, cutID).First(&h).Error; err != nil {
		return nil, nil, err
	}
	if _, _, err = s.recordLookupHead(ctx, userID, projectID, h.ID); err != nil {
		return nil, nil, err
	}
	var object model.TeamProjectRecordObject
	if err = s.DB.WithContext(ctx).Where("head_id = ? AND document_version_id = ? AND state = ?", h.ID, versionID, "complete").Order("first_sequence").First(&object).Error; err != nil {
		return nil, nil, err
	}
	step, plan, err := s.recordLookupStep(ctx, h, b, object.FirstSequence)
	if err != nil {
		return nil, nil, err
	}
	doc, err := s.recordLookupDocument(ctx, h, *plan)
	if err != nil {
		return nil, nil, err
	}
	if doc != versionID || plan.Manifest.Kind != "documents" || plan.Manifest.StartFile != 0 || plan.Manifest.ObjectRef != object.ObjectRef || step.PlanSHA256 != object.FirstPlanSHA256 {
		return nil, nil, errors.New("team_record_lookup_document_mismatch")
	}
	return &h, &object, nil
}

// GET may use an already local sealed copy, but never creates restoration
// work or changes the frozen row. The actual stream still authenticates bytes.
func (s TeamDashboardService) localRecordDocument(ctx context.Context, p model.TeamProject, row *model.TeamProjectDocumentVersion, dataVersion string) error {
	if row.Content != nil || row.ContentEncoding != "object-v1" || !strings.HasPrefix(dataVersion, teamDocumentCapturePrefix) {
		return nil
	}
	cutID := strings.TrimPrefix(dataVersion, teamDocumentCapturePrefix)
	var candidate model.TeamProjectRecordObject
	err := s.DB.WithContext(ctx).Table("team_project_record_objects AS o").Select("o.*").Joins("JOIN team_project_record_gits AS h ON h.id = o.head_id").Joins("JOIN team_project_blob_objects AS b ON b.id = o.object_ref AND b.owner_key = h.owner_key AND b.project_id = h.project_id").Where("h.capture_id = ? AND h.owner_key = ? AND h.project_id = ? AND h.state = ? AND o.document_version_id = ? AND o.state = ? AND b.state = ? AND b.plain_sha256 = ? AND b.expected_bytes = ?", cutID, p.OwnerKey, p.ID, "verified", row.ID, "complete", "sealed", row.ContentSHA256, row.Bytes).Order("o.first_sequence").Take(&candidate).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	registry := s.RepositoryRegistry
	if registry == nil {
		loaded, loadErr := LoadTeamProjectRepositoryRegistry()
		err = loadErr
		if err != nil {
			return err
		}
		registry = &loaded
	}
	archive := TeamProjectArchiveService{DB: s.DB, Registry: *registry, Now: s.Now}
	_, object, err := archive.recordDocumentObject(ctx, p.UserID, p.ID, cutID, row.ID)
	if err != nil {
		return err
	}
	if object.ObjectRef != candidate.ObjectRef {
		return errors.New("team_record_lookup_document_mismatch")
	}
	row.ObjectRef = object.ObjectRef
	return nil
}

// Explicit, bounded POST preparation. Repeated requests resume the same
// object/receipt; neither the task nor the document/capture identity changes.
func (s TeamProjectObjectRecoveryService) RestoreDocument(ctx context.Context, userID int, projectID, documentID, versionID, dataVersion string) (*TeamProjectDocumentRestoreProgress, error) {
	if !strings.HasPrefix(dataVersion, teamDocumentCapturePrefix) {
		return nil, errors.New("team_document_capture_required")
	}
	view := TeamDashboardService{DB: s.Archive.DB, RepositoryRegistry: &s.Archive.Registry, Now: s.Archive.Now}
	p, row, err := view.DocumentRecord(ctx, userID, projectID, documentID, versionID, dataVersion)
	if err != nil {
		return nil, err
	}
	if row.ReceivedAt <= 0 || row.Bytes < 0 || !teamObjectSHA(row.ContentSHA256) {
		return nil, errors.New("team_document_not_received")
	}
	out := &TeamProjectDocumentRestoreProgress{VersionID: versionID, DataVersion: dataVersion, Bytes: row.Bytes, State: "indexing"}
	if row.Content != nil {
		if _, err = TeamProjectDocumentBytes(*row); err != nil {
			return nil, err
		}
		out.State = "ready"
		out.ReceivedBytes = row.Bytes
		return out, nil
	}
	cutID := strings.TrimPrefix(dataVersion, teamDocumentCapturePrefix)
	_, b, err := recordProjectScope(ctx, s.Archive, userID, projectID)
	if err != nil {
		return nil, err
	}
	var h model.TeamProjectRecordGit
	if err = recordGitQuery(s.Archive.DB.WithContext(ctx), *p, b, cutID).First(&h).Error; err != nil {
		return nil, err
	}
	lookup, err := s.Archive.AdvanceRecordLookup(ctx, userID, projectID, h.ID)
	if err != nil {
		return nil, err
	}
	if lookup.State != "indexed" {
		return out, nil
	}
	_, object, err := s.Archive.recordDocumentObject(ctx, userID, projectID, cutID, versionID)
	if err != nil {
		return nil, err
	}
	restored, err := s.RestoreRecordArchive(ctx, userID, projectID, h.ID, object.ObjectRef, 4)
	if err != nil {
		return nil, err
	}
	out.State = "restoring"
	out.ReceivedBytes = restored.ReceivedBytes
	if restored.State == "sealed" {
		if restored.PlainSHA256 != row.ContentSHA256 || restored.Bytes != row.Bytes {
			return nil, errors.New("team_document_restored_version_mismatch")
		}
		out.State = "ready"
	}
	return out, nil
}
