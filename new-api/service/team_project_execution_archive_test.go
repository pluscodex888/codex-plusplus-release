package service

import (
	"bytes"
	"context"
	"errors"
	"io"
	"path/filepath"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func executionArchiveFixture(t *testing.T) (TeamProjectArchiveService, model.TeamProject, *model.TeamProjectFactCapture, *TeamProjectBlobStore) {
	t.Helper()
	s, capture, p := executionIndexFixture(t)
	s.Registry = teamArchiveRegistry(t)
	require.NoError(t, s.DB.Model(&model.TeamProject{}).Where("id = ?", p.ID).Update("repository_binding_id", "").Error)
	_, err := (TeamProjectRepositoryService{DB: s.DB, Registry: s.Registry, Now: s.Now}).Bind(context.Background(), p.UserID, p.ID, TeamProjectRepositoryInput{RepositoryID: "repo-registered", ConfirmRepositoryAuthorization: true, AIEnabled: true})
	require.NoError(t, err)
	require.NoError(t, s.DB.First(&p, "id = ?", p.ID).Error)
	require.NoError(t, s.DB.AutoMigrate(&model.TeamProjectExecutionArchivePage{}, &model.TeamProjectExecutionArchiveFailure{}, &model.TeamProjectBlobObject{}, &model.TeamProjectBlobChunk{}, &model.TeamProjectGitInventory{}, &model.TeamProjectGitInventoryPage{}, &model.TeamProjectGitTreeSpool{}))
	require.NoError(t, s.DB.Model(&model.TeamTask{}).Where("id = ?", "task-a").Update("result_json", model.TeamDocument(` {"password":"fixture-secret-original"} `)).Error)
	cut, err := capture.Capture(context.Background(), p.UserID, p.ID, "execution-archive")
	require.NoError(t, err)
	_, err = s.AdvanceExecutionIndex(context.Background(), p.UserID, p.ID, cut.ID, "prepare-index-page")
	require.NoError(t, err)
	key := bytes.Repeat([]byte{55}, 32)
	keyID := TeamBytesDigest(key)
	codec := &TeamProjectObjectKeyringCodec{active: keyID, keys: map[string][]byte{keyID: key}}
	store, err := NewTeamProjectBlobStore(s.DB, TeamProjectBlobConfig{Root: filepath.Join(t.TempDir(), "objects"), MaxObjectBytes: 16 << 20, ProjectQuotaBytes: 32 << 20, TotalQuotaBytes: 64 << 20, ReserveBytes: 8 << 20}, codec)
	require.NoError(t, err)
	s.BlobStore = store
	return s, p, cut, store
}

func TestTeamExecutionArchivePageEncryptsExactOriginalAndMetadata(t *testing.T) {
	s, p, cut, store := executionArchiveFixture(t)
	ctx := context.Background()
	require.NoError(t, s.DB.Model(&model.TeamTask{}).Where("id = ?", "task-a").Update("result_json", model.TeamDocument(`{"result":"later"}`)).Error)
	first, err := s.PrepareExecutionArchivePage(ctx, p.UserID, p.ID, cut.ID, 1, "original")
	require.NoError(t, err)
	require.EqualValues(t, 1, first.NextOrdinal)
	require.Equal(t, "pending", first.State)
	row, err := s.PrepareExecutionArchivePage(ctx, p.UserID, p.ID, cut.ID, 1, "metadata")
	require.NoError(t, err)
	require.Equal(t, "prepared", row.State)
	var index model.TeamProjectExecutionIndex
	require.NoError(t, s.DB.First(&index, "capture_id = ?", cut.ID).Error)
	require.Equal(t, "indexing", index.State, "one prepared page is not whole-project completion")
	stream, err := store.OpenStream(ctx, p.OwnerKey, p.ID, row.MetadataObjectRef, 0, -1)
	require.NoError(t, err)
	body, err := io.ReadAll(stream)
	require.NoError(t, err)
	require.NoError(t, stream.Close())
	var metadata teamExecutionArchiveMetadata
	require.NoError(t, common.DecodeJsonStrict(body, &metadata))
	require.Len(t, metadata.Items, 1)
	d := metadata.Source.Descriptors[0]
	require.True(t, d.ProtectionRequired)
	stream, err = store.OpenStream(ctx, p.OwnerKey, p.ID, metadata.Items[0].Archive.ObjectRef, 0, -1)
	require.NoError(t, err)
	original, err := io.ReadAll(stream)
	require.NoError(t, err)
	require.NoError(t, stream.Close())
	require.Equal(t, ` {"password":"fixture-secret-original"} `, string(original))
	var outer TeamProjectBlobArchive
	require.NoError(t, common.Unmarshal([]byte(row.MetadataArchiveJSON), &outer))
	for _, archive := range []TeamProjectBlobArchive{outer, metadata.Items[0].Archive} {
		recovery, e := executionArchiveRecoverySHA(archive)
		require.NoError(t, e)
		session, e := store.PrepareArchiveVersion(ctx, p.OwnerKey, p.ID, archive.ObjectRef, recovery)
		require.NoError(t, e)
		for _, file := range archive.Files {
			ciphertext, e := session.ReadFile(ctx, file.Path)
			require.NoError(t, e)
			require.Equal(t, file.SHA256, TeamBytesDigest(ciphertext))
			require.NotContains(t, string(ciphertext), "fixture-secret-original")
			require.NotContains(t, string(ciphertext), d.OriginalSHA256, "plain fingerprints stay inside authenticated encryption")
		}
	}
	again, err := s.PrepareExecutionArchivePage(ctx, p.UserID, p.ID, cut.ID, 1, "already-prepared")
	require.NoError(t, err)
	require.Equal(t, row, again)
	var count int64
	require.NoError(t, s.DB.Model(&model.TeamProjectBlobObject{}).Count(&count).Error)
	require.EqualValues(t, 2, count)
	_, err = s.PrepareExecutionArchivePage(ctx, 2, p.ID, cut.ID, 1, "foreign")
	require.ErrorIs(t, err, model.ErrTeamNotFound)
}

func TestTeamExecutionArchivePageObjectSurvivesReceiptRollback(t *testing.T) {
	for _, phase := range []string{"original", "metadata"} {
		t.Run(phase, func(t *testing.T) {
			s, p, cut, _ := executionArchiveFixture(t)
			ctx := context.Background()
			if phase == "metadata" {
				_, err := s.PrepareExecutionArchivePage(ctx, p.UserID, p.ID, cut.ID, 1, "first-body")
				require.NoError(t, err)
			}
			s.executionArchiveTransaction = func(db *gorm.DB, work func(*gorm.DB) error) error {
				return db.Transaction(func(tx *gorm.DB) error {
					if e := work(tx); e != nil {
						return e
					}
					return errors.New("injected page receipt rollback")
				})
			}
			_, err := s.PrepareExecutionArchivePage(ctx, p.UserID, p.ID, cut.ID, 1, "failure")
			require.ErrorContains(t, err, "injected page receipt rollback")
			var failed model.TeamProjectExecutionArchivePage
			require.NoError(t, s.DB.First(&failed, "capture_id = ?", cut.ID).Error)
			var originals []model.TeamProjectBlobObject
			require.NoError(t, s.DB.Order("id").Find(&originals).Error)
			require.NotEmpty(t, originals)
			for _, o := range originals {
				require.Equal(t, "sealed", o.State)
				require.NotEmpty(t, o.Envelope)
			}
			var failure model.TeamProjectExecutionArchiveFailure
			require.NoError(t, s.DB.First(&failure, "page_id = ?", failed.ID).Error)
			require.Equal(t, "receipt_"+phase, failure.Phase)
			s.Now = func() time.Time { return time.Unix(failed.NextRetryAt+1, 0) }
			s.executionArchiveTransaction = nil
			restarted := s
			row, err := restarted.PrepareExecutionArchivePage(ctx, p.UserID, p.ID, cut.ID, 1, "resume")
			require.NoError(t, err)
			require.Equal(t, failed.ID, row.ID)
			require.EqualValues(t, 1, row.FailureCount)
			var after []model.TeamProjectBlobObject
			require.NoError(t, s.DB.Order("id").Find(&after).Error)
			require.Len(t, after, len(originals))
			for i := range originals {
				require.Equal(t, originals[i].ID, after[i].ID)
				require.Equal(t, originals[i].Envelope, after[i].Envelope)
				require.Equal(t, originals[i].ManifestSHA256, after[i].ManifestSHA256)
			}
			if phase == "original" {
				require.EqualValues(t, 1, row.NextOrdinal)
			} else {
				require.Equal(t, "prepared", row.State)
			}
		})
	}
}

func TestTeamExecutionArchivePageUnknownCommitAndMissingKey(t *testing.T) {
	t.Run("commit-response-lost", func(t *testing.T) {
		s, p, cut, _ := executionArchiveFixture(t)
		s.executionArchiveTransaction = func(db *gorm.DB, work func(*gorm.DB) error) error {
			if err := db.Transaction(work); err != nil {
				return err
			}
			return errors.New("injected lost commit response")
		}
		row, err := s.PrepareExecutionArchivePage(context.Background(), p.UserID, p.ID, cut.ID, 1, "unknown")
		require.NoError(t, err)
		require.EqualValues(t, 1, row.NextOrdinal)
		require.Zero(t, row.FailureCount)
		row, err = s.PrepareExecutionArchivePage(context.Background(), p.UserID, p.ID, cut.ID, 1, "unknown-final")
		require.NoError(t, err)
		require.Equal(t, "prepared", row.State)
		var failures int64
		require.NoError(t, s.DB.Model(&model.TeamProjectExecutionArchiveFailure{}).Count(&failures).Error)
		require.Zero(t, failures)
	})
	t.Run("missing-key", func(t *testing.T) {
		s, p, cut, store := executionArchiveFixture(t)
		codec := store.codec
		store.codec = nil
		_, err := s.PrepareExecutionArchivePage(context.Background(), p.UserID, p.ID, cut.ID, 1, "no-key")
		require.ErrorContains(t, err, "keyring_unconfigured")
		var count int64
		require.NoError(t, s.DB.Model(&model.TeamProjectBlobObject{}).Count(&count).Error)
		require.Zero(t, count, "no plaintext fallback object")
		var row model.TeamProjectExecutionArchivePage
		require.NoError(t, s.DB.First(&row, "capture_id = ?", cut.ID).Error)
		require.Zero(t, row.NextOrdinal)
		store.codec = codec
		s.Now = func() time.Time { return time.Unix(row.NextRetryAt+1, 0) }
		resumed, err := s.PrepareExecutionArchivePage(context.Background(), p.UserID, p.ID, cut.ID, 1, "key-restored")
		require.NoError(t, err)
		require.Equal(t, row.ID, resumed.ID)
		require.EqualValues(t, 1, resumed.NextOrdinal)
	})
}

func TestTeamExecutionArchivePageRevokedBindingAndTamperedReceipt(t *testing.T) {
	s, p, cut, _ := executionArchiveFixture(t)
	ctx := context.Background()
	s.executionArchiveTransaction = func(db *gorm.DB, work func(*gorm.DB) error) error {
		if e := db.Model(&model.TeamProjectRepositoryBinding{}).Where("id = ?", p.RepositoryBindingID).Update("state", "revoked").Error; e != nil {
			return e
		}
		return db.Transaction(work)
	}
	_, err := s.PrepareExecutionArchivePage(ctx, p.UserID, p.ID, cut.ID, 1, "revoke-before-receipt")
	require.Error(t, err)
	var row model.TeamProjectExecutionArchivePage
	require.NoError(t, s.DB.First(&row, "capture_id = ?", cut.ID).Error)
	require.Zero(t, row.NextOrdinal)
	var objects int64
	require.NoError(t, s.DB.Model(&model.TeamProjectBlobObject{}).Count(&objects).Error)
	require.EqualValues(t, 1, objects, "already sealed object is preserved, not claimed authorized or deleted")
	_, err = s.PrepareExecutionArchivePage(ctx, p.UserID, p.ID, cut.ID, 1, "still-revoked")
	require.Error(t, err)
	require.NoError(t, s.DB.Model(&model.TeamProjectRepositoryBinding{}).Where("id = ?", p.RepositoryBindingID).Update("state", "authorized").Error)
	s.executionArchiveTransaction = nil
	s.Now = func() time.Time { return time.Unix(row.NextRetryAt+1, 0) }
	_, err = s.PrepareExecutionArchivePage(ctx, p.UserID, p.ID, cut.ID, 1, "authorized-again")
	require.NoError(t, err)
	prepared, err := s.PrepareExecutionArchivePage(ctx, p.UserID, p.ID, cut.ID, 1, "seal-metadata")
	require.NoError(t, err)
	require.NoError(t, s.DB.Model(&model.TeamProjectExecutionArchivePage{}).Where("id = ?", prepared.ID).Update("items_json", model.TeamDocument("[]")).Error)
	_, err = s.PrepareExecutionArchivePage(ctx, p.UserID, p.ID, cut.ID, 1, "reject-tampered")
	require.ErrorContains(t, err, "page_identity")
}
