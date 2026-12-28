package service

import (
	"context"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTeamProjectDocumentScopeUpgradePreservesOldInventoryAndContinues(t *testing.T) {
	for _, unfinished := range []bool{false, true} {
		t.Run(map[bool]string{false: "completed_inventory", true: "unfinished_page"}[unfinished], func(t *testing.T) {
			s, _, p := teamProjectImportFixture(t)
			var b model.TeamProjectRepositoryBinding
			require.NoError(t, s.DB.First(&b, "id = ?", p.RepositoryBindingID).Error)
			commit, tree := strings.Repeat("a", 40), strings.Repeat("b", 64)
			inv := teamProjectGitInventory{Schema: teamProjectGitInventorySchema, Scope: "repository-documents-recursive/v2", BindingID: b.ID, BindingRevision: b.Revision, RepositoryID: b.RepositoryID, SourceGitCommit: commit, TreeDigest: tree, ExcludedPrefix: b.EvidencePrefix, ExcludedPrefixes: teamProjectImportExclusions(s.Registry, b.NormalizedRemote), Entries: []teamProjectGitInventoryEntry{}, CoverageGaps: []string{}, Complete: true}
			kind, sourceKind, checkpoint := "project_document_inventory", "git_document_inventory", "document_inventory_version_id"
			if unfinished {
				inv.Schema, inv.Complete, inv.NextTransportCursor = teamProjectGitInventoryPageSchema, false, "old-v2-cursor"
				kind, sourceKind, checkpoint = "project_document_inventory_page", "git_document_inventory_page", "document_import_page_id"
			}
			body, err := common.Marshal(inv)
			require.NoError(t, err)
			old, err := s.storeGitDocument(s.DB, p, b, ".team-document-inventory/old-v2.json", kind, sourceKind, "old-v2-source", tree, commit, body, false)
			require.NoError(t, err)
			require.NoError(t, s.DB.Model(&model.TeamProject{}).Where("id = ?", p.ID).Update(checkpoint, old.ID).Error)
			s.ReadPage = func(_ context.Context, _ TeamProjectGitRepository, requestedCommit, cursor string, _ int) (*TeamProjectGitDocumentPage, error) {
				assert.Empty(t, requestedCommit)
				assert.Empty(t, cursor, "old cursor cannot acquire a different discovery policy")
				return &TeamProjectGitDocumentPage{Commit: commit, ObjectFormat: "sha1", TreeDigest: tree, Entries: []TeamProjectGitDocumentEntry{teamProjectTestGitEntry("docs/requirements.xlsx", []byte("exact office document bytes")), {Path: "docs/.env", Bytes: -1, UnavailableReason: "git_document_credentials_protected"}}}, nil
			}
			result, err := s.ImportNextPage(context.Background(), 1, p.ID)
			require.NoError(t, err)
			require.NotNil(t, result.InventoryVersionID)
			assert.NotEqual(t, old.ID, *result.InventoryVersionID)
			assert.True(t, result.DiscoveryComplete)
			assert.False(t, result.CoverageComplete)
			assert.Equal(t, "git_document_credentials_protected", result.Entries[1].UnavailableReason)
			assert.Equal(t, int64(-1), result.Entries[1].Bytes)
			var retained model.TeamProjectDocumentVersion
			require.NoError(t, s.DB.First(&retained, "id = ?", old.ID).Error)
			retainedBody, err := TeamProjectDocumentBytes(retained)
			require.NoError(t, err)
			assert.Equal(t, body, retainedBody)
			var active model.TeamProject
			require.NoError(t, s.DB.First(&active, "id = ?", p.ID).Error)
			assert.Empty(t, active.DocumentImportPageID)
			assert.Equal(t, *result.InventoryVersionID, active.DocumentInventoryVersionID)
		})
	}
}
