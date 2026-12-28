package service

import (
	"context"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestTeamProjectDocumentActualBytesCASReplayAndIsolation(t *testing.T) {
	fixture, p := teamDashboardFixture(t)
	s := TeamProjectDocumentService{DB: fixture.DB, Now: fixture.Now}
	body := "项目设计\r\n保留原始字节\n"
	input := TeamProjectDocumentInput{LogicalPath: "docs/design.md", Kind: "design", Content: &body, ContentSHA256: TeamBytesDigest([]byte(body)), SourceGitCommit: strings.Repeat("a", 40)}
	ctx := context.Background()
	_, err := s.ReceiveInline(ctx, 2, p.ID, input)
	require.Error(t, err)
	first, err := s.ReceiveInline(ctx, 1, p.ID, input)
	require.NoError(t, err)
	require.Equal(t, body, string(*first.Content))
	require.Empty(t, first.ArchiveGitCommit)
	require.Equal(t, model.TeamDocument("[]"), first.AdoptedTaskIDsJSON)
	require.Equal(t, p.RepositoryBindingID, first.BindingID)
	again, err := s.ReceiveInline(ctx, 1, p.ID, input)
	require.NoError(t, err)
	require.Equal(t, first.ID, again.ID)
	changed := "updated design"
	next := input
	next.DocumentID = first.DocumentID
	next.ExpectedRevision = 1
	next.LogicalPath = "docs/renamed.md"
	next.Content = &changed
	next.ContentSHA256 = TeamBytesDigest([]byte(changed))
	second, err := s.ReceiveInline(ctx, 1, p.ID, next)
	require.NoError(t, err)
	require.Equal(t, first.ID, second.PreviousVersionID)
	require.Equal(t, first.DocumentID, second.DocumentID)
	again, err = s.ReceiveInline(ctx, 1, p.ID, input)
	require.NoError(t, err)
	require.Equal(t, first.ID, again.ID, "retry must return original receipt after later revision")
	next.ExpectedRevision = 0
	_, err = s.ReceiveInline(ctx, 1, p.ID, next)
	require.Error(t, err)
	var count int64
	require.NoError(t, s.DB.Model(&model.TeamProjectDocumentVersion{}).Count(&count).Error)
	require.Equal(t, int64(2), count)
	var old model.TeamProjectDocumentVersion
	require.NoError(t, s.DB.First(&old, "id = ?", first.ID).Error)
	require.Equal(t, body, string(*old.Content))
}

func TestTeamProjectDocumentRejectsMissingForgedOversizeAndUnsafePath(t *testing.T) {
	fixture, p := teamDashboardFixture(t)
	s := TeamProjectDocumentService{DB: fixture.DB, Now: fixture.Now}
	ctx := context.Background()
	empty := ""
	input := TeamProjectDocumentInput{LogicalPath: "docs/empty.md", Kind: "design", Content: &empty, ContentSHA256: TeamBytesDigest(nil)}
	doc, err := s.ReceiveInline(ctx, 1, p.ID, input)
	require.NoError(t, err)
	require.NotNil(t, doc.Content)
	require.Zero(t, doc.Bytes)
	for _, name := range []string{"../out.md", "C:/out.md", "a\\b.md", ".git/config", "docs/.env", "a/../b", "a//b"} {
		t.Run(name, func(t *testing.T) {
			bad := input
			bad.LogicalPath = name
			_, err := s.ReceiveInline(ctx, 1, p.ID, bad)
			require.Error(t, err)
		})
	}
	bad := input
	bad.Content = nil
	_, err = s.ReceiveInline(ctx, 1, p.ID, bad)
	require.Error(t, err)
	bad = input
	bad.ContentSHA256 = strings.Repeat("0", 64)
	_, err = s.ReceiveInline(ctx, 1, p.ID, bad)
	require.Error(t, err)
	large := strings.Repeat("x", TeamProjectInlineDocumentLimit+1)
	bad = input
	bad.Content = &large
	bad.ContentSHA256 = TeamBytesDigest([]byte(large))
	_, err = s.ReceiveInline(ctx, 1, p.ID, bad)
	require.Error(t, err)
	bad = input
	bad.DocumentID = "another-project-document"
	_, err = s.ReceiveInline(ctx, 1, p.ID, bad)
	require.Error(t, err)
}

func TestTeamProjectDocumentBinaryBytesSurviveStorageAndArchive(t *testing.T) {
	fixture, p := teamDashboardFixture(t)
	ctx := context.Background()
	original := []byte{0, 255, 254, 1, 'P', 'D', 'F', '\r', '\n'}
	encoded := base64.StdEncoding.EncodeToString(original)
	input := TeamProjectDocumentInput{LogicalPath: "docs/design.pdf", Kind: "design", ContentBase64: &encoded, ContentType: "application/pdf", ContentSHA256: TeamBytesDigest(original)}
	s := TeamProjectDocumentService{DB: fixture.DB, Now: fixture.Now}
	doc, err := s.ReceiveInline(ctx, 1, p.ID, input)
	require.NoError(t, err)
	require.Equal(t, "base64", doc.ContentEncoding)
	require.Equal(t, int64(len(original)), doc.Bytes)
	decoded, err := TeamProjectDocumentBytes(*doc)
	require.NoError(t, err)
	require.Equal(t, original, decoded)
	archive := TeamProjectArchiveService{DB: fixture.DB, Now: fixture.Now}
	snapshot, err := archive.Freeze(ctx, 1, p.ID, "maintainer")
	require.NoError(t, err)
	files, err := archive.files(ctx, *snapshot)
	require.NoError(t, err)
	found := false
	for _, file := range files {
		if strings.Contains(file.Path, doc.ID) {
			found = true
			require.Equal(t, original, file.Content)
		}
	}
	require.True(t, found)
	text := "also text"
	input.Content = &text
	_, err = s.ReceiveInline(ctx, 1, p.ID, input)
	require.Error(t, err)
}

func TestTeamProjectFreezeKeepsDocumentVersionsAndDoesNotResetBusinessClock(t *testing.T) {
	fixture, p := teamDashboardFixture(t)
	ctx := context.Background()
	body := "project original document\r\n"
	doc, err := (TeamProjectDocumentService{DB: fixture.DB, Now: fixture.Now}).ReceiveInline(ctx, 1, p.ID, TeamProjectDocumentInput{LogicalPath: "AGENTS.md", Kind: "project_rules", Content: &body, ContentSHA256: TeamBytesDigest([]byte(body))})
	require.NoError(t, err)
	s := TeamProjectArchiveService{DB: fixture.DB, Now: fixture.Now}
	first, err := s.Freeze(ctx, 1, p.ID, "maintenance-a")
	require.NoError(t, err)
	s.Now = func() time.Time { return time.Unix(30000, 0) }
	second, err := s.Freeze(ctx, 1, p.ID, "maintenance-b")
	require.NoError(t, err)
	require.Equal(t, first.ID, second.ID)
	require.Equal(t, first.PayloadJSON, second.PayloadJSON)
	files, err := s.files(ctx, *first)
	require.NoError(t, err)
	require.Len(t, files, 4, "v2 preserves the document and snapshot plus the durable partition receipt index")
	require.True(t, strings.HasSuffix(files[len(files)-1].Path, "/partition-receipts.json"))
	found := false
	for _, f := range files {
		if strings.Contains(f.Path, doc.ID) {
			require.Equal(t, body, string(f.Content))
			found = true
		}
	}
	require.True(t, found)
	require.Contains(t, string(first.CoverageGapsJSON), "complete_document_inventory_not_received")
	var task model.TeamTask
	require.NoError(t, fixture.DB.First(&task, "id = ?", "task-a").Error)
	require.Equal(t, int64(100), task.FirstStartedAt)
	require.Equal(t, "running", task.State)
	require.NoError(t, fixture.DB.Model(&model.TeamProjectDocumentVersion{}).Where("id = ?", doc.ID).Update("content", "corrupt").Error)
	_, err = s.files(ctx, *first)
	require.ErrorContains(t, err, "document_integrity")
}
