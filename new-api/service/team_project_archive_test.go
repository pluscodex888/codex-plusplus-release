package service

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func teamArchiveRegistry(t *testing.T) TeamProjectRepositoryRegistry {
	t.Helper()
	return TeamProjectRepositoryRegistry{Entries: []TeamProjectRepositoryEntry{{ID: "repo-registered", Provider: "private-provider", Remote: "https://example.test/owner/private.git", Branch: "main", EvidencePrefix: "docs/team-records", CacheRoot: t.TempDir(), GitExecutable: filepath.Join(t.TempDir(), "git.exe"), AllowedUserIDs: []int{1}, PrivateVerifiedAt: 10, PrivacyProofRef: "provider-receipt-a"}}}
}

func TestTeamProjectRepositoryRequiresExplicitAllowedGrantAndCAS(t *testing.T) {
	fixture, p := teamDashboardFixture(t)
	require.NoError(t, fixture.DB.Model(&model.TeamProject{}).Where("id = ?", p.ID).Update("repository_binding_id", "").Error)
	s := TeamProjectRepositoryService{DB: fixture.DB, Now: fixture.Now, Registry: teamArchiveRegistry(t)}
	ctx := context.Background()
	input := TeamProjectRepositoryInput{RepositoryID: "repo-registered", AIEnabled: true}
	_, err := s.Bind(ctx, 1, p.ID, input)
	require.Error(t, err)
	input.ConfirmRepositoryAuthorization = true
	_, err = s.Bind(ctx, 2, p.ID, input)
	require.Error(t, err)
	bound, err := s.Bind(ctx, 1, p.ID, input)
	require.NoError(t, err)
	require.Equal(t, "authorized", bound.State)
	require.Zero(t, bound.VerifiedAt)
	require.Empty(t, bound.VerifiedCommit)
	require.Contains(t, string(bound.AuthorizationJSON), `"confirmed":true`)
	replay, err := s.Bind(ctx, 1, p.ID, input)
	require.NoError(t, err)
	require.Equal(t, bound.ID, replay.ID)
	input.AIEnabled = false
	_, err = s.Bind(ctx, 1, p.ID, input)
	require.Error(t, err)
	input.ExpectedRevision = 1
	next, err := s.Bind(ctx, 1, p.ID, input)
	require.NoError(t, err)
	require.NotEqual(t, bound.ID, next.ID)
	var run model.TeamRun
	require.NoError(t, fixture.DB.First(&run, "id = ?", "run-a").Error)
	require.Equal(t, "running", run.State)
	require.Equal(t, int64(1), run.Version)
	bad := s.Registry.Entries[0]
	bad.Remote = "https://sample:invalid@example.test/repo.git"
	require.False(t, validTeamRepositoryEntry(bad))
	bad = s.Registry.Entries[0]
	bad.PrivacyProofRef = ""
	require.False(t, validTeamRepositoryEntry(bad))
}

func TestTeamProjectArchiveFailureRetryUsesFrozenVersionAndRequiresBytes(t *testing.T) {
	fixture, p := teamDashboardFixture(t)
	ctx := context.Background()
	registry := teamArchiveRegistry(t)
	require.NoError(t, fixture.DB.Model(&model.TeamProject{}).Where("id = ?", p.ID).Update("repository_binding_id", "").Error)
	_, err := (TeamProjectRepositoryService{DB: fixture.DB, Registry: registry, Now: fixture.Now}).Bind(ctx, 1, p.ID, TeamProjectRepositoryInput{RepositoryID: "repo-registered", ConfirmRepositoryAuthorization: true, AIEnabled: true})
	require.NoError(t, err)
	body := "archived source bytes\r\n"
	doc, err := (TeamProjectDocumentService{DB: fixture.DB, Now: fixture.Now}).ReceiveInline(ctx, 1, p.ID, TeamProjectDocumentInput{LogicalPath: "docs/source.md", Kind: "design", Content: &body, ContentSHA256: TeamBytesDigest([]byte(body))})
	require.NoError(t, err)
	s := TeamProjectArchiveService{DB: fixture.DB, Registry: registry, Now: fixture.Now}
	snapshot, err := s.Freeze(ctx, 1, p.ID, "maintainer")
	require.NoError(t, err)
	calls := 0
	s.Archive = func(context.Context, TeamProjectGitRepository, TeamProjectGitArchiveInput) (*TeamProjectGitReceipt, error) {
		calls++
		return nil, errors.New("unknown push secret upstream stderr")
	}
	require.Error(t, s.Publish(ctx, snapshot.ID, "worker"))
	require.Equal(t, 1, calls)
	var pending model.TeamProjectProgressSnapshot
	require.NoError(t, fixture.DB.First(&pending, "id = ?", snapshot.ID).Error)
	require.Equal(t, "retry_pending", pending.ArchiveState)
	require.Empty(t, pending.GitCommit)
	require.NotContains(t, pending.ArchiveErrorCode, "secret")
	require.Error(t, s.Publish(ctx, snapshot.ID, "worker"))
	require.Equal(t, 1, calls, "backoff prevents repeated same attempt")
	s.Now = func() time.Time { return time.Unix(pending.NextRetryAt+1, 0) }
	s.Archive = func(_ context.Context, _ TeamProjectGitRepository, input TeamProjectGitArchiveInput) (*TeamProjectGitReceipt, error) {
		calls++
		require.Equal(t, snapshot.DataVersion, input.DataVersion)
		return &TeamProjectGitReceipt{Commit: strings.Repeat("a", 40), ObjectFormat: "sha1", RemoteRef: "refs/heads/main", RemoteCommit: strings.Repeat("a", 40), VerifiedAt: s.now(), Files: map[string]string{}}, nil
	}
	require.ErrorContains(t, s.Publish(ctx, snapshot.ID, "worker"), "bytes_unverified")
	require.NoError(t, fixture.DB.First(&pending, "id = ?", snapshot.ID).Error)
	s.Now = func() time.Time { return time.Unix(pending.NextRetryAt+1, 0) }
	s.Archive = func(_ context.Context, _ TeamProjectGitRepository, input TeamProjectGitArchiveInput) (*TeamProjectGitReceipt, error) {
		calls++
		files := map[string]string{}
		for _, f := range input.Files {
			files[f.Path] = TeamBytesDigest(f.Content)
		}
		return &TeamProjectGitReceipt{Commit: strings.Repeat("a", 40), ObjectFormat: "sha1", RemoteRef: "refs/heads/main", RemoteCommit: strings.Repeat("a", 40), VerifiedAt: s.now(), Files: files, Reused: true}, nil
	}
	require.NoError(t, s.Publish(ctx, snapshot.ID, "worker"))
	require.NoError(t, s.Publish(ctx, snapshot.ID, "worker"))
	require.Equal(t, 3, calls)
	var archived model.TeamProjectDocumentVersion
	require.NoError(t, fixture.DB.First(&archived, "id = ?", doc.ID).Error)
	require.Equal(t, strings.Repeat("a", 40), archived.ArchiveGitCommit)
	again, err := s.Freeze(ctx, 1, p.ID, "next-maintainer")
	require.NoError(t, err)
	require.Equal(t, snapshot.ID, again.ID, "Git receipt updates do not manufacture a new data version")
	var task model.TeamTask
	require.NoError(t, fixture.DB.First(&task, "id = ?", "task-a").Error)
	require.Equal(t, int64(100), task.FirstStartedAt)
	require.Equal(t, "running", task.State)
}

func TestTeamProjectArchiveDoesNotPublishCredentialBytes(t *testing.T) {
	fixture, p := teamDashboardFixture(t)
	ctx := context.Background()
	body := "-----BEGIN PRIVATE KEY-----\nnever publish\n-----END PRIVATE KEY-----"
	doc, err := (TeamProjectDocumentService{DB: fixture.DB, Now: fixture.Now}).ReceiveInline(ctx, 1, p.ID, TeamProjectDocumentInput{LogicalPath: "docs/private-record.md", Kind: "design", Content: &body, ContentSHA256: TeamBytesDigest([]byte(body))})
	require.NoError(t, err)
	s := TeamProjectArchiveService{DB: fixture.DB, Now: fixture.Now}
	snapshot, err := s.Freeze(ctx, 1, p.ID, "maintainer")
	require.NoError(t, err)
	require.Contains(t, string(snapshot.CoverageGapsJSON), "document_requires_protected_archive:"+doc.ID)
	files, err := s.files(ctx, *snapshot)
	require.NoError(t, err)
	for _, f := range files {
		require.NotContains(t, string(f.Content), "BEGIN PRIVATE KEY")
	}
	var retained model.TeamProjectDocumentVersion
	require.NoError(t, fixture.DB.First(&retained, "id = ?", doc.ID).Error)
	require.Equal(t, body, string(*retained.Content))
}

func TestTeamProjectArchiveMaintenanceResumesFinalOrInterruptedCursor(t *testing.T) {
	fixture, _ := teamDashboardFixture(t)
	priorDB := model.DB
	model.DB = fixture.DB
	t.Cleanup(func() { model.DB = priorDB })
	latest := &model.SystemTask{Status: model.SystemTaskStatusSucceeded, UpdatedAt: 1, State: `{"after_project_id":"end-of-project-list"}`, Result: `{"after_project_id":""}`}
	payload, due := (teamProjectArchiveMaintenanceHandler{}).ScheduledPayload(time.Unix(1000, 0), latest)
	require.True(t, due)
	require.Empty(t, payload.(teamProjectArchiveMaintenanceState).AfterProjectID)
	latest.Status = model.SystemTaskStatusRunning
	payload, due = (teamProjectArchiveMaintenanceHandler{}).ScheduledPayload(time.Unix(1000, 0), latest)
	require.True(t, due)
	require.Equal(t, "end-of-project-list", payload.(teamProjectArchiveMaintenanceState).AfterProjectID)
}
