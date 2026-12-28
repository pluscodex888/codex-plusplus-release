package service

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestTeamCapturedDocumentsAuthorizationAndDatabaseFailureStayDistinct(t *testing.T) {
	facts, p := teamFactCaptureFixture(t)
	require.NotEmpty(t, p.RepositoryBindingID)
	view := TeamDashboardService{DB: facts.DB}
	dbFailure := errors.New("synthetic binding database failure")
	const callback = "test:document-binding-failure"
	require.NoError(t, facts.DB.Callback().Query().Before("gorm:query").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Table == "team_project_repository_bindings" {
			tx.AddError(dbFailure)
		}
	}))
	_, err := view.documentCapture(context.Background(), p, teamDocumentCapturePrefix+"unread-cut")
	require.ErrorIs(t, err, dbFailure)
	var protocol *dto.TeamProtocolError
	require.False(t, errors.As(err, &protocol), "database fault must not be mislabeled as revoked permission")
	require.NoError(t, facts.DB.Callback().Query().Remove(callback))
	require.NoError(t, facts.DB.Model(&model.TeamProjectRepositoryBinding{}).Where("id = ?", p.RepositoryBindingID).Update("state", "revoked").Error)
	_, err = view.documentCapture(context.Background(), p, teamDocumentCapturePrefix+"unread-cut")
	require.ErrorAs(t, err, &protocol)
	require.Equal(t, 403, protocol.HTTPStatus)
	require.Equal(t, "team_document_repository_authorization_required", protocol.Code)
}

func TestTeamCapturedDocumentsLargeCatalogAndExactBody(t *testing.T) {
	facts, p := teamFactCaptureFixture(t)
	ctx := context.Background()
	view := TeamDashboardService{DB: facts.DB, Now: facts.Now}
	original := model.TeamDocument("original project document\r\n")
	for start := 0; start < 5003; start += 100 {
		rows := []model.TeamProjectDocumentVersion{}
		for i := start; i < min(start+100, 5003); i++ {
			adopted := model.TeamDocument("[]")
			if i == 5002 {
				adopted = `["task-a"]`
			}
			rows = append(rows, model.TeamProjectDocumentVersion{ID: fmt.Sprintf("version-%05d", i), DocumentID: fmt.Sprintf("document-%05d", i), OwnerKey: p.OwnerKey, ProjectID: p.ID, LogicalPath: fmt.Sprintf("docs/%05d.md", i), Kind: "design", Revision: 1, Content: &original, ContentEncoding: "utf8", Bytes: int64(len(original)), ContentSHA256: TeamBytesDigest([]byte(original)), ReceivedAt: 100, Availability: "received", AdoptedTaskIDsJSON: adopted})
		}
		require.NoError(t, facts.DB.Create(&rows).Error)
	}
	current, err := facts.EnsureCurrent(ctx, p.UserID, p.ID)
	require.NoError(t, err)
	first, err := view.Documents(ctx, p.UserID, p.ID, "", TeamDashboardQuery{DataVersion: teamDocumentCurrentVersion, Limit: 100})
	require.NoError(t, err)
	require.Len(t, first.Items, 100)
	require.Equal(t, teamDocumentCapturePrefix+current.Capture.ID, first.DataVersion)
	require.NoError(t, facts.DB.Model(&model.TeamProjectDocumentVersion{}).Where("project_id = ?", p.ID).Updates(map[string]any{"logical_path": "changed.md", "content": model.TeamDocument("changed"), "content_sha256": TeamBytesDigest([]byte("changed")), "bytes": 7}).Error)
	seen := map[string]bool{}
	page := first
	for n := 0; n < 60; n++ {
		for _, d := range page.Items {
			require.False(t, seen[d.VersionID])
			seen[d.VersionID] = true
			require.NotEqual(t, "changed.md", d.LogicalPath)
		}
		if page.NextCursor == nil {
			break
		}
		page, err = view.Documents(ctx, p.UserID, p.ID, "", TeamDashboardQuery{DataVersion: first.DataVersion, Cursor: *page.NextCursor, Limit: 100})
		require.NoError(t, err)
	}
	require.Len(t, seen, 5003)
	require.Nil(t, page.NextCursor)
	doc := first.Items[0]
	body, err := view.DocumentBody(ctx, p.UserID, p.ID, doc.DocumentID, doc.VersionID, first.DataVersion)
	require.NoError(t, err)
	require.Equal(t, string(original), body.Content)
	_, record, err := view.DocumentRecord(ctx, p.UserID, p.ID, doc.DocumentID, doc.VersionID, first.DataVersion)
	require.NoError(t, err)
	bytes, err := TeamProjectDocumentBytes(*record)
	require.NoError(t, err)
	require.Equal(t, string(original), string(bytes))
	history, err := view.Documents(ctx, p.UserID, p.ID, doc.DocumentID, TeamDashboardQuery{DataVersion: first.DataVersion})
	require.NoError(t, err)
	require.Len(t, history.Items, 1)
	// Filtering scans only one bounded batch; empty results still carry a cursor.
	filtered, err := view.Documents(ctx, p.UserID, p.ID, "", TeamDashboardQuery{DataVersion: first.DataVersion, TaskID: "task-a", Limit: 100})
	require.NoError(t, err)
	require.Empty(t, filtered.Items)
	require.NotNil(t, filtered.NextCursor)
	for n := 0; n < 60 && filtered.NextCursor != nil; n++ {
		filtered, err = view.Documents(ctx, p.UserID, p.ID, "", TeamDashboardQuery{DataVersion: first.DataVersion, Cursor: *filtered.NextCursor, TaskID: "task-a", Limit: 100})
		require.NoError(t, err)
	}
	require.Len(t, filtered.Items, 1)
	require.Equal(t, "version-05002", filtered.Items[0].VersionID)
	_, err = view.Documents(ctx, p.UserID, p.ID, "", TeamDashboardQuery{DataVersion: first.DataVersion, Cursor: *first.NextCursor, Kind: "other"})
	require.Error(t, err)
	_, err = view.Documents(ctx, p.UserID, p.ID, "", TeamDashboardQuery{DataVersion: teamDocumentCurrentVersion, Cursor: *first.NextCursor})
	require.Error(t, err)
	_, err = view.Documents(ctx, p.UserID+1, p.ID, "", TeamDashboardQuery{DataVersion: first.DataVersion})
	require.ErrorIs(t, err, model.ErrTeamNotFound)
	require.NoError(t, facts.DB.Model(&model.TeamProjectRepositoryBinding{}).Where("id = ?", p.RepositoryBindingID).Update("state", "revoked").Error)
	_, err = view.DocumentBody(ctx, p.UserID, p.ID, doc.DocumentID, doc.VersionID, first.DataVersion)
	require.Error(t, err)
}

func TestTeamCapturedDocumentsPendingUnknownAndNullMetadata(t *testing.T) {
	facts, p := teamFactCaptureFixture(t)
	ctx := context.Background()
	view := TeamDashboardService{DB: facts.DB, Now: facts.Now}
	_, err := view.Documents(ctx, p.UserID, p.ID, "", TeamDashboardQuery{DataVersion: teamDocumentCurrentVersion})
	require.ErrorContains(t, err, "waiting for maintenance")
	require.Zero(t, teamFactCurrentRowCount(t, facts))
	body := model.TeamDocument("data")
	doc := model.TeamProjectDocumentVersion{ID: "null-doc-version", DocumentID: "null-doc", OwnerKey: p.OwnerKey, ProjectID: p.ID, Revision: 1, LogicalPath: "docs/null.md", Kind: "design", Content: &body, ContentEncoding: "utf8", Bytes: 4, ContentSHA256: TeamBytesDigest([]byte(body)), ReceivedAt: 100, AdoptedTaskIDsJSON: "[]"}
	require.NoError(t, facts.DB.Create(&doc).Error)
	bad := doc
	bad.ID, bad.DocumentID, bad.AdoptedTaskIDsJSON = "unknown-adoption-version", "unknown-adoption", "null"
	require.NoError(t, facts.DB.Create(&bad).Error)
	require.NoError(t, facts.DB.Model(&model.TeamProjectDocumentVersion{}).Where("id = ?", doc.ID).Update("bytes", nil).Error)
	_, err = facts.EnsureCurrent(ctx, p.UserID, p.ID)
	require.NoError(t, err)
	page, err := view.Documents(ctx, p.UserID, p.ID, "", TeamDashboardQuery{DataVersion: teamDocumentCurrentVersion})
	require.NoError(t, err)
	require.Len(t, page.Items, 1)
	require.Nil(t, page.Items[0].Bytes)
	require.Contains(t, page.CoverageGaps, "document_adoption_invalid:"+bad.ID)
	_, _, err = view.DocumentRecord(ctx, p.UserID, p.ID, doc.DocumentID, doc.ID, page.DataVersion)
	require.ErrorIs(t, err, model.ErrTeamNotFound)
	_, err = view.Documents(ctx, p.UserID, p.ID, "", TeamDashboardQuery{DataVersion: teamDocumentCapturePrefix + "missing-cut"})
	require.Error(t, err)
	require.EqualValues(t, 1, teamFactCurrentRowCount(t, facts))
}
