package service

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func teamProjectImportFixture(t *testing.T) (TeamProjectDocumentImportService, TeamDashboardService, model.TeamProject) {
	t.Helper()
	view, p := teamDashboardFixture(t)
	entry := TeamProjectRepositoryEntry{ID: "private-a", Provider: "test", Remote: "https://example.test/owned/private.git", Branch: "main", EvidencePrefix: "docs/team-project-records", CacheRoot: filepath.Join(t.TempDir(), "cache"), GitExecutable: filepath.Join(t.TempDir(), "git"), AllowedUserIDs: []int{1}, PrivateVerifiedAt: 1, PrivacyProofRef: "private-receipt"}
	require.NoError(t, view.DB.Model(&model.TeamProjectRepositoryBinding{}).Where("id = ?", p.RepositoryBindingID).Updates(map[string]any{"normalized_remote": entry.Remote, "branch": entry.Branch, "revision": 1, "evidence_prefix": entry.EvidencePrefix}).Error)
	return TeamProjectDocumentImportService{DB: view.DB, Now: view.Now, Registry: TeamProjectRepositoryRegistry{Entries: []TeamProjectRepositoryEntry{entry}}}, view, p
}

func teamProjectTestGitEntry(path string, body []byte) TeamProjectGitDocumentEntry {
	return TeamProjectGitDocumentEntry{Path: path, Bytes: int64(len(body)), BlobOID: teamGitBlobOID(body, "sha1"), Content: body}
}

func TestTeamProjectDocumentImportResumesExactCommitAndDeduplicatesArchiveHEAD(t *testing.T) {
	s, view, p := teamProjectImportFixture(t)
	otherProject := s.Registry.Entries[0]
	otherProject.ID = "private-other"
	otherProject.AllowedUserIDs = []int{2}
	otherProject.EvidencePrefix = "docs/other-project-archive"
	s.Registry.Entries = append(s.Registry.Entries, otherProject)
	ctx := context.Background()
	commitA, commitB, tree := strings.Repeat("a", 40), strings.Repeat("b", 40), strings.Repeat("c", 64)
	textBody := []byte("# 项目\r\n实际正文\n")
	binaryBody := []byte{0, 255, 1, 2, 128}
	calls := 0
	s.ReadPage = func(_ context.Context, repo TeamProjectGitRepository, commit, cursor string, limit int) (*TeamProjectGitDocumentPage, error) {
		calls++
		assert.Equal(t, "docs/team-project-records", repo.ExcludePrefix)
		assert.Equal(t, []string{"docs/other-project-archive", "docs/team-project-records"}, repo.ExcludePrefixes)
		switch calls {
		case 1:
			assert.Empty(t, commit)
			assert.Empty(t, cursor)
			return &TeamProjectGitDocumentPage{Commit: commitA, ObjectFormat: "sha1", TreeDigest: tree, Entries: []TeamProjectGitDocumentEntry{teamProjectTestGitEntry("README.md", textBody)}, NextCursor: "transport-page-2"}, nil
		case 2:
			assert.Equal(t, commitA, commit)
			assert.Equal(t, "transport-page-2", cursor)
			return &TeamProjectGitDocumentPage{Commit: commitA, ObjectFormat: "sha1", TreeDigest: tree, Entries: []TeamProjectGitDocumentEntry{teamProjectTestGitEntry("docs/image.png", binaryBody)}}, nil
		default:
			assert.Empty(t, commit)
			assert.Empty(t, cursor)
			return &TeamProjectGitDocumentPage{Commit: commitB, ObjectFormat: "sha1", TreeDigest: tree, Entries: []TeamProjectGitDocumentEntry{teamProjectTestGitEntry("README.md", textBody)}, NextCursor: "transport-page-2-new-head"}, nil
		}
	}
	first, err := s.ImportNextPage(ctx, 1, p.ID)
	require.NoError(t, err)
	require.NotNil(t, first.NextCursor)
	assert.False(t, first.DiscoveryComplete)
	var checkpoint model.TeamProject
	require.NoError(t, s.DB.First(&checkpoint, "id = ?", p.ID).Error)
	assert.Equal(t, *first.NextCursor, checkpoint.DocumentImportPageID)
	// A fresh service instance resumes from the durable row, not process memory.
	resumed := s
	second, err := resumed.ImportNextPage(ctx, 1, p.ID)
	require.NoError(t, err)
	assert.True(t, second.DiscoveryComplete)
	assert.True(t, second.CoverageComplete)
	require.NotNil(t, second.InventoryVersionID)
	assert.Len(t, second.Entries, 2)
	var binary model.TeamProjectDocumentVersion
	require.NoError(t, s.DB.First(&binary, "id = ?", second.Entries[1].VersionID).Error)
	assert.Equal(t, "base64", binary.ContentEncoding)
	decoded, err := TeamProjectDocumentBytes(binary)
	require.NoError(t, err)
	assert.Equal(t, binaryBody, decoded)
	var inventory model.TeamProjectDocumentVersion
	require.NoError(t, s.DB.First(&inventory, "id = ?", *second.InventoryVersionID).Error)
	var allDocs []model.TeamProjectDocumentVersion
	require.NoError(t, s.DB.Find(&allDocs).Error)
	invBody, err := TeamProjectDocumentBytes(inventory)
	require.NoError(t, err)
	assert.True(t, teamProjectInventoryCovered(model.TeamDocument(invBody), allDocs))
	before, err := view.Capture(ctx, 1, p.ID)
	require.NoError(t, err)
	var beforeCount int64
	require.NoError(t, s.DB.Model(&model.TeamProjectDocumentVersion{}).Count(&beforeCount).Error)
	third, err := resumed.ImportNextPage(ctx, 1, p.ID)
	require.NoError(t, err)
	assert.True(t, third.Reused)
	assert.Equal(t, second.InventoryVersionID, third.InventoryVersionID)
	assert.Equal(t, commitA, third.SourceGitCommit)
	assert.Equal(t, commitB, third.ObservedGitCommit)
	var afterCount int64
	require.NoError(t, s.DB.Model(&model.TeamProjectDocumentVersion{}).Count(&afterCount).Error)
	assert.Equal(t, beforeCount, afterCount)
	after, err := view.Capture(ctx, 1, p.ID)
	require.NoError(t, err)
	assert.Equal(t, before.DataVersion, after.DataVersion)
	var task model.TeamTask
	require.NoError(t, s.DB.First(&task, "id = ?", "task-a").Error)
	assert.Equal(t, int64(100), task.FirstStartedAt)
	assert.Zero(t, task.LastQualifyingResultAt)
}

func TestTeamProjectDocumentImportRetainsGapAndRejectsForeignOrMovedBinding(t *testing.T) {
	s, _, p := teamProjectImportFixture(t)
	ctx := context.Background()
	calls := 0
	s.ReadPage = func(context.Context, TeamProjectGitRepository, string, string, int) (*TeamProjectGitDocumentPage, error) {
		calls++
		return &TeamProjectGitDocumentPage{Commit: strings.Repeat("a", 40), ObjectFormat: "sha1", TreeDigest: strings.Repeat("b", 64), Entries: []TeamProjectGitDocumentEntry{{Path: "docs/large.pdf", BlobOID: strings.Repeat("c", 40), Bytes: TeamProjectStoredDocumentLimit + 1, UnavailableReason: "git_document_exceeds_8mib"}}}, nil
	}
	_, err := s.ImportPage(ctx, 2, p.ID, TeamProjectDocumentImportInput{ExpectedBindingRevision: 1})
	require.ErrorIs(t, err, model.ErrTeamNotFound)
	assert.Zero(t, calls)
	_, err = s.ImportPage(ctx, 1, p.ID, TeamProjectDocumentImportInput{ExpectedBindingRevision: 2})
	require.Error(t, err)
	assert.Zero(t, calls)
	result, err := s.ImportNextPage(ctx, 1, p.ID)
	require.NoError(t, err)
	assert.True(t, result.DiscoveryComplete)
	assert.False(t, result.CoverageComplete)
	require.Len(t, result.Entries, 1)
	assert.Empty(t, result.Entries[0].VersionID)
	assert.NotEmpty(t, result.CoverageGaps)
	var inventory model.TeamProjectDocumentVersion
	require.NoError(t, s.DB.First(&inventory, "id = ?", *result.InventoryVersionID).Error)
	var docs []model.TeamProjectDocumentVersion
	require.NoError(t, s.DB.Find(&docs).Error)
	body, err := TeamProjectDocumentBytes(inventory)
	require.NoError(t, err)
	assert.False(t, teamProjectInventoryCovered(model.TeamDocument(body), docs))
}

func TestTeamProjectDocumentImportNetworkFailurePreservesResumeAndChangedTreeReusesBytes(t *testing.T) {
	s, _, p := teamProjectImportFixture(t)
	ctx := context.Background()
	commitA, commitB := strings.Repeat("a", 40), strings.Repeat("b", 40)
	treeA, treeB := strings.Repeat("c", 64), strings.Repeat("d", 64)
	one := teamProjectTestGitEntry("README.md", []byte("unchanged original"))
	s.ReadPage = func(context.Context, TeamProjectGitRepository, string, string, int) (*TeamProjectGitDocumentPage, error) {
		return &TeamProjectGitDocumentPage{Commit: commitA, ObjectFormat: "sha1", TreeDigest: treeA, Entries: []TeamProjectGitDocumentEntry{one}}, nil
	}
	first, err := s.ImportNextPage(ctx, 1, p.ID)
	require.NoError(t, err)
	oldVersion := first.Entries[0].VersionID
	s.ReadPage = func(context.Context, TeamProjectGitRepository, string, string, int) (*TeamProjectGitDocumentPage, error) {
		return &TeamProjectGitDocumentPage{Commit: commitB, ObjectFormat: "sha1", TreeDigest: treeB, Entries: []TeamProjectGitDocumentEntry{one}, NextCursor: "continue"}, nil
	}
	pending, err := s.ImportNextPage(ctx, 1, p.ID)
	require.NoError(t, err)
	require.NotNil(t, pending.NextCursor)
	assert.Equal(t, oldVersion, pending.Entries[0].VersionID)
	s.ReadPage = func(context.Context, TeamProjectGitRepository, string, string, int) (*TeamProjectGitDocumentPage, error) {
		return nil, errors.New("transport unavailable")
	}
	_, err = s.ImportNextPage(ctx, 1, p.ID)
	require.Error(t, err)
	var checkpoint model.TeamProject
	require.NoError(t, s.DB.First(&checkpoint, "id = ?", p.ID).Error)
	assert.Equal(t, *pending.NextCursor, checkpoint.DocumentImportPageID)
	s.ReadPage = func(_ context.Context, _ TeamProjectGitRepository, commit, cursor string, _ int) (*TeamProjectGitDocumentPage, error) {
		assert.Equal(t, commitB, commit)
		assert.Equal(t, "continue", cursor)
		return &TeamProjectGitDocumentPage{Commit: commitB, ObjectFormat: "sha1", TreeDigest: treeB, Entries: []TeamProjectGitDocumentEntry{teamProjectTestGitEntry("docs/new.md", []byte{})}}, nil
	}
	complete, err := s.ImportNextPage(ctx, 1, p.ID)
	require.NoError(t, err)
	assert.True(t, complete.CoverageComplete)
	assert.Equal(t, oldVersion, complete.Entries[0].VersionID)
	assert.Equal(t, commitA, complete.Entries[0].SourceGitCommit)
	var docs []model.TeamProjectDocumentVersion
	require.NoError(t, s.DB.Find(&docs).Error)
	var inv model.TeamProjectDocumentVersion
	require.NoError(t, s.DB.First(&inv, "id = ?", *complete.InventoryVersionID).Error)
	body, err := TeamProjectDocumentBytes(inv)
	require.NoError(t, err)
	assert.True(t, teamProjectInventoryCovered(model.TeamDocument(body), docs))
	// A user may upload the same inventory bytes but cannot supply its server
	// source-kind/verified-tree provenance. Such a row cannot prove discovery.
	for i := range docs {
		if docs[i].SourceKind == "git_document_inventory" {
			docs[i].SourceKind = "authenticated_document_upload"
		}
	}
	assert.False(t, teamProjectInventoryCovered(model.TeamDocument(body), docs))
}

func TestTeamProjectDocumentImportSlowOldHEADCannotRewindNewInventory(t *testing.T) {
	s, _, p := teamProjectImportFixture(t)
	ctx := context.Background()
	oldCommit, newCommit := strings.Repeat("a", 40), strings.Repeat("b", 40)
	oldTree, newTree := strings.Repeat("c", 64), strings.Repeat("d", 64)
	oldPage := &TeamProjectGitDocumentPage{Commit: oldCommit, ObjectFormat: "sha1", TreeDigest: oldTree, Entries: []TeamProjectGitDocumentEntry{teamProjectTestGitEntry("README.md", []byte("old original"))}}
	newPage := &TeamProjectGitDocumentPage{Commit: newCommit, ObjectFormat: "sha1", TreeDigest: newTree, Entries: []TeamProjectGitDocumentEntry{teamProjectTestGitEntry("README.md", []byte("new original"))}}
	s.ReadPage = func(context.Context, TeamProjectGitRepository, string, string, int) (*TeamProjectGitDocumentPage, error) {
		return oldPage, nil
	}
	first, err := s.ImportNextPage(ctx, 1, p.ID)
	require.NoError(t, err)
	faster := s
	faster.ReadPage = func(context.Context, TeamProjectGitRepository, string, string, int) (*TeamProjectGitDocumentPage, error) {
		return newPage, nil
	}
	var newer *TeamProjectDocumentImportResult
	s.ReadPage = func(context.Context, TeamProjectGitRepository, string, string, int) (*TeamProjectGitDocumentPage, error) {
		// Deterministic interleaving: A has read its original checkpoint, B
		// commits the new tree, then A returns the old remote bytes.
		var e error
		newer, e = faster.ImportNextPage(ctx, 1, p.ID)
		require.NoError(t, e)
		return oldPage, nil
	}
	_, err = s.ImportNextPage(ctx, 1, p.ID)
	require.Error(t, err)
	var project model.TeamProject
	require.NoError(t, s.DB.First(&project, "id = ?", p.ID).Error)
	require.NotNil(t, newer)
	assert.Equal(t, *newer.InventoryVersionID, project.DocumentInventoryVersionID)
	assert.NotEqual(t, *first.InventoryVersionID, project.DocumentInventoryVersionID)
	assert.Empty(t, project.DocumentImportPageID)
}
