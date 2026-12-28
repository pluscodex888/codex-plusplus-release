package service

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestTeamProjectGitInventoryPagePureDatabaseTransaction(t *testing.T) {
	// No BlobStore constructor, filesystem fixture, Git binary, keyring, or
	// object tables are required to verify an already-received inventory page.
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	connection, err := db.DB()
	require.NoError(t, err)
	connection.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = connection.Close() })
	require.NoError(t, db.AutoMigrate(&model.TeamProjectGitInventory{}, &model.TeamProjectGitInventoryPage{}))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ref, commit := strings.Repeat("1", 48), strings.Repeat("2", 40)
	inv := model.TeamProjectGitInventory{ID: ref, ScopeKey: "fixture", OwnerKey: "owner", ProjectID: "project", Commit: commit, Policy: TeamProjectGitInventoryPolicy, RecordCount: 1, PageCount: 1, Complete: true}
	page := TeamProjectGitInventoryPageData{Schema: "team-project-git-inventory-page/v1", Policy: TeamProjectGitInventoryPolicy, InventoryRef: ref, Commit: commit, Count: 1, Entries: []TeamProjectGitDocumentEntry{{Path: "AGENTS.md", BlobOID: strings.Repeat("3", 40), Bytes: -1}}, DiscoveryComplete: true}
	encode := func(p TeamProjectGitInventoryPageData) []byte {
		p.PageDigest = ""
		data, e := common.Marshal(p)
		require.NoError(t, e)
		p.PageDigest = teamGitSHA(data)
		data, e = common.Marshal(p)
		require.NoError(t, e)
		return data
	}
	original := encode(page)
	stored := model.TeamProjectGitInventoryPage{ID: ref + "-00000000", InventoryID: ref, PageJSON: model.TeamDocument(original), SHA256: teamGitSHA(original)}
	rollback := errors.New("intentional DB-only fixture rollback")
	err = db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if e := tx.Create(&inv).Error; e != nil {
			return e
		}
		if e := tx.Create(&stored).Error; e != nil {
			return e
		}
		read, e := readTeamProjectGitInventoryPage(ctx, tx, "owner", "project", ref, "")
		require.NoError(t, e)
		assert.Equal(t, page.Entries, read.Entries)
		assert.Equal(t, commit, read.Commit)
		// The compatibility method has no hidden configuration/FS dependency.
		unconfigured := &TeamProjectBlobStore{db: tx}
		delegated, e := unconfigured.ReadGitInventoryPage(ctx, "owner", "project", ref, "0")
		require.NoError(t, e)
		assert.Equal(t, read, delegated)
		_, e = readTeamProjectGitInventoryPage(ctx, tx, "another-owner", "project", ref, "")
		require.ErrorIs(t, e, gorm.ErrRecordNotFound)
		_, e = readTeamProjectGitInventoryPage(ctx, tx, "owner", "another-project", ref, "")
		require.ErrorIs(t, e, gorm.ErrRecordNotFound)
		for _, cursor := range []string{"00", "-1", "not-an-ordinal"} {
			_, e = readTeamProjectGitInventoryPage(ctx, tx, "owner", "project", ref, cursor)
			require.ErrorContains(t, e, "cursor_invalid")
		}
		_, e = readTeamProjectGitInventoryPage(ctx, tx, "owner", "project", ref, "1")
		require.ErrorIs(t, e, io.EOF)
		require.NoError(t, tx.Model(&inv).Update("complete", false).Error)
		_, e = readTeamProjectGitInventoryPage(ctx, tx, "owner", "project", ref, "1")
		require.ErrorContains(t, e, "page_pending")
		require.NoError(t, tx.Model(&inv).Update("complete", true).Error)

		writePage := func(data []byte, sha string) {
			require.NoError(t, tx.Model(&stored).Updates(map[string]any{"page_json": model.TeamDocument(data), "sha256": sha}).Error)
		}
		writePage(original, strings.Repeat("0", 64))
		_, e = readTeamProjectGitInventoryPage(ctx, tx, "owner", "project", ref, "")
		require.ErrorContains(t, e, "page_corrupt")
		wrongIdentity := page
		wrongIdentity.Commit = strings.Repeat("4", 40)
		data := encode(wrongIdentity)
		writePage(data, teamGitSHA(data))
		_, e = readTeamProjectGitInventoryPage(ctx, tx, "owner", "project", ref, "")
		require.ErrorContains(t, e, "page_identity_invalid")
		wrongDigest := page
		wrongDigest.PageDigest = strings.Repeat("0", 64)
		data, e = common.Marshal(wrongDigest)
		require.NoError(t, e)
		writePage(data, teamGitSHA(data))
		_, e = readTeamProjectGitInventoryPage(ctx, tx, "owner", "project", ref, "")
		require.ErrorContains(t, e, "page_digest_invalid")
		writePage(original, teamGitSHA(original))
		require.NoError(t, tx.Model(&inv).Update("policy", "obsolete-policy").Error)
		_, e = readTeamProjectGitInventoryPage(ctx, tx, "owner", "project", ref, "")
		require.ErrorContains(t, e, "policy_mismatch")
		return rollback
	})
	require.ErrorIs(t, err, rollback)
	var count int64
	require.NoError(t, db.Model(&model.TeamProjectGitInventory{}).Count(&count).Error)
	assert.Zero(t, count, "reader must not escape/commit the caller's transaction")
	_, err = readTeamProjectGitInventoryPage(ctx, nil, "owner", "project", ref, "")
	require.ErrorContains(t, err, "database_required")
}
