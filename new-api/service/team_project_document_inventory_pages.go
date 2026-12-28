package service

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const teamProjectInventoryRootV2Schema = "team.project.document-inventory-root.v2"
const teamProjectInventoryReceiptsV2Schema = "team.project.document-receipts.v2"

// This bounded checkpoint is transport state only. It is deliberately outside
// Capture's source digest: writing a chunk does not create a document version.
type teamProjectDocumentCollection struct {
	Schema            string                            `json:"schema"`
	Cursor            string                            `json:"cursor"`
	BindingID         string                            `json:"binding_id"`
	BindingRevision   int64                             `json:"binding_revision"`
	RepositoryScope   string                            `json:"repository_scope"`
	InventoryRef      string                            `json:"inventory_ref"`
	Commit            string                            `json:"commit"`
	ObjectFormat      string                            `json:"object_format"`
	TreeDigest        string                            `json:"tree_digest"`
	Phase             string                            `json:"phase"`
	PageCursor        string                            `json:"page_cursor"`
	SourcePageDigest  string                            `json:"source_page_digest,omitempty"`
	EntryOffset       int                               `json:"entry_offset"`
	RecordCount       int64                             `json:"record_count"`
	ProcessedCount    int64                             `json:"processed_count"`
	ReceivedCount     int64                             `json:"received_count"`
	PendingCount      int64                             `json:"pending_count"`
	ExcludedCount     int64                             `json:"excluded_count"`
	ReceiptHeadID     string                            `json:"receipt_head_id"`
	ReceiptHeadSHA256 string                            `json:"receipt_head_sha256"`
	ReceiptPageCount  int64                             `json:"receipt_page_count"`
	Receipts          []teamProjectDocumentReceiptEntry `json:"receipts,omitempty"`
	PendingCursor     string                            `json:"pending_cursor,omitempty"`
	NextRetryAt       int64                             `json:"next_retry_at,omitempty"`
	FailureCode       string                            `json:"failure_code,omitempty"`
}

type teamProjectDocumentReceiptEntry struct {
	Ordinal           int64  `json:"ordinal"`
	Path              string `json:"path"`
	BlobOID           string `json:"blob_oid,omitempty"`
	Bytes             int64  `json:"bytes"`
	VersionID         string `json:"version_id,omitempty"`
	SHA256            string `json:"sha256,omitempty"`
	PendingVersionID  string `json:"pending_version_id,omitempty"`
	UnavailableReason string `json:"unavailable_reason,omitempty"`
}

type teamProjectDocumentReceiptPage struct {
	Schema           string                            `json:"schema_version"`
	InventoryRef     string                            `json:"inventory_ref"`
	BindingID        string                            `json:"binding_id"`
	BindingRevision  int64                             `json:"binding_revision"`
	Ordinal          int64                             `json:"ordinal"`
	PreviousID       string                            `json:"previous_id,omitempty"`
	PreviousSHA256   string                            `json:"previous_sha256,omitempty"`
	SourcePageCursor string                            `json:"source_page_cursor,omitempty"`
	SourcePageDigest string                            `json:"source_page_digest,omitempty"`
	Entries          []teamProjectDocumentReceiptEntry `json:"entries"`
}

// The root never contains all discovered paths or page IDs. The native
// inventory and the receipt chain are independently immutable, paged sources.
type teamProjectDocumentInventoryRoot struct {
	Schema            string `json:"schema_version"`
	Scope             string `json:"scope"`
	BindingID         string `json:"binding_id"`
	BindingRevision   int64  `json:"binding_revision"`
	RepositoryID      string `json:"repository_id"`
	RepositoryScope   string `json:"repository_scope"`
	SourceGitCommit   string `json:"source_git_commit"`
	TreeDigest        string `json:"tree_digest"`
	InventoryRef      string `json:"inventory_ref"`
	RecordCount       int64  `json:"record_count"`
	ProcessedCount    int64  `json:"processed_count"`
	ReceivedCount     int64  `json:"received_count"`
	PendingCount      int64  `json:"pending_count"`
	ExcludedCount     int64  `json:"excluded_count"`
	ReceiptHeadID     string `json:"receipt_head_id,omitempty"`
	ReceiptHeadSHA256 string `json:"receipt_head_sha256,omitempty"`
	ReceiptPageCount  int64  `json:"receipt_page_count"`
	DiscoveryComplete bool   `json:"discovery_complete"`
	CoverageComplete  bool   `json:"coverage_complete"`
}

func readTeamProjectDocumentCollection(p model.TeamProject) (teamProjectDocumentCollection, error) {
	var state teamProjectDocumentCollection
	if p.DocumentCollectionJSON == "" {
		return state, nil
	}
	if common.Unmarshal([]byte(p.DocumentCollectionJSON), &state) != nil || state.Schema != "team.project.document-collection.v1" || len(state.Receipts) > 256 || state.EntryOffset < 0 || state.ProcessedCount < 0 || state.ReceivedCount < 0 || state.PendingCount < 0 || state.ExcludedCount < 0 {
		return state, errors.New("team_document_collection_invalid")
	}
	return state, nil
}

func (s TeamProjectDocumentImportService) persistCollection(ctx context.Context, before model.TeamProject, binding model.TeamProjectRepositoryBinding, state *teamProjectDocumentCollection, apply func(*gorm.DB, model.TeamProject) error) error {
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var p model.TeamProject
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ?", before.ID, before.OwnerKey).First(&p).Error; err != nil {
			return err
		}
		if p.DocumentCollectionRevision != before.DocumentCollectionRevision || p.RepositoryBindingID != binding.ID || p.DocumentInventoryVersionID != before.DocumentInventoryVersionID || p.DocumentImportPageID != before.DocumentImportPageID {
			return teamProtocolError("team_document_import_cursor_conflict", 409, "document collection changed while receiving its immutable source")
		}
		_, b, err := teamProjectImportBinding(tx, p.UserID, p.ID, binding.Revision)
		if err != nil {
			return err
		}
		if b.ID != binding.ID {
			return errors.New("team_document_collection_binding_changed")
		}
		if apply != nil {
			if err = apply(tx, p); err != nil {
				return err
			}
		}
		state.Cursor = common.GetUUID()
		body, err := common.Marshal(state)
		if err != nil {
			return err
		}
		if len(body) > TeamProjectInlineDocumentLimit {
			return errors.New("team_document_collection_checkpoint_limit")
		}
		changed := tx.Model(&model.TeamProject{}).Where("id = ? AND owner_key = ? AND document_collection_revision = ?", p.ID, p.OwnerKey, p.DocumentCollectionRevision).Updates(map[string]any{"document_collection_json": model.TeamDocument(body), "document_collection_revision": p.DocumentCollectionRevision + 1})
		if changed.Error != nil {
			return changed.Error
		}
		if changed.RowsAffected != 1 {
			return errors.New("team_document_collection_cas_conflict")
		}
		return nil
	})
}

func (s TeamProjectDocumentImportService) flushDocumentReceipts(tx *gorm.DB, p model.TeamProject, b model.TeamProjectRepositoryBinding, state *teamProjectDocumentCollection) error {
	if len(state.Receipts) == 0 {
		return nil
	}
	page := teamProjectDocumentReceiptPage{Schema: teamProjectInventoryReceiptsV2Schema, InventoryRef: state.InventoryRef, BindingID: b.ID, BindingRevision: b.Revision, Ordinal: state.ReceiptPageCount, PreviousID: state.ReceiptHeadID, PreviousSHA256: state.ReceiptHeadSHA256, Entries: state.Receipts}
	if state.Phase == "bodies" {
		page.SourcePageCursor = state.PageCursor
		page.SourcePageDigest = state.SourcePageDigest
	}
	body, err := common.Marshal(page)
	if err != nil {
		return err
	}
	sourceID := teamScopeKey("git-document-receipts/v2", b.ID, b.Revision, state.InventoryRef, state.ReceiptPageCount, TeamBytesDigest(body))
	row, err := s.storeGitDocument(tx, p, b, ".team-document-inventory/receipts/"+sourceID+".json", "project_document_receipts", "git_document_receipts", sourceID, state.TreeDigest, state.Commit, body, false)
	if err != nil {
		return err
	}
	state.ReceiptHeadID, state.ReceiptHeadSHA256 = row.ID, row.ContentSHA256
	state.ReceiptPageCount++
	state.Receipts = nil
	return nil
}

func (s TeamProjectDocumentImportService) sealDocumentInventoryRoot(tx *gorm.DB, p model.TeamProject, b model.TeamProjectRepositoryBinding, state teamProjectDocumentCollection) (*model.TeamProjectDocumentVersion, error) {
	if state.TreeDigest == "" || state.InventoryRef == "" {
		return nil, errors.New("team_document_discovery_incomplete")
	}
	root := teamProjectDocumentInventoryRoot{Schema: teamProjectInventoryRootV2Schema, Scope: TeamProjectGitInventoryPolicy, BindingID: b.ID, BindingRevision: b.Revision, RepositoryID: b.RepositoryID, RepositoryScope: state.RepositoryScope, SourceGitCommit: state.Commit, TreeDigest: state.TreeDigest, InventoryRef: state.InventoryRef, RecordCount: state.RecordCount, ProcessedCount: state.ProcessedCount, ReceivedCount: state.ReceivedCount, PendingCount: state.PendingCount, ExcludedCount: state.ExcludedCount, ReceiptHeadID: state.ReceiptHeadID, ReceiptHeadSHA256: state.ReceiptHeadSHA256, ReceiptPageCount: state.ReceiptPageCount, DiscoveryComplete: true, CoverageComplete: state.ProcessedCount == state.RecordCount && state.ReceivedCount == state.RecordCount && state.PendingCount == 0 && state.ExcludedCount == 0 && len(state.Receipts) == 0}
	// Commit/observed time are not identity: archive-only HEAD changes cannot
	// manufacture a business version for an unchanged, completely received tree.
	sourceID := teamScopeKey("git-document-inventory-root/v2", b.ID, b.Revision, TeamProjectGitInventoryPolicy, state.RepositoryScope, state.TreeDigest, state.ReceiptHeadSHA256, state.ProcessedCount, state.ReceivedCount, state.PendingCount, state.ExcludedCount)
	if state.ProcessedCount == state.RecordCount && state.PendingCount == 0 && len(state.Receipts) == 0 {
		sourceID = teamProjectCompletedInventorySourceID(b, state.RepositoryScope, state.TreeDigest)
	}
	var prior model.TeamProjectDocumentVersion
	err := tx.Where("owner_key = ? AND project_id = ? AND source_kind = ? AND source_id = ?", p.OwnerKey, p.ID, "git_document_inventory_root", sourceID).First(&prior).Error
	if err == nil {
		return &prior, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	body, err := common.Marshal(root)
	if err != nil {
		return nil, err
	}
	return s.storeGitDocument(tx, p, b, ".team-document-inventory/roots/"+sourceID+".json", "project_document_inventory", "git_document_inventory_root", sourceID, state.TreeDigest, state.Commit, body, false)
}

func teamProjectCompletedInventorySourceID(b model.TeamProjectRepositoryBinding, repositoryScope, treeDigest string) string {
	return teamScopeKey("git-document-inventory-root/v2", b.ID, b.Revision, TeamProjectGitInventoryPolicy, repositoryScope, treeDigest, "finished")
}

func teamProjectStreamImportResponse(p model.TeamProject, b model.TeamProjectRepositoryBinding, state teamProjectDocumentCollection, rootID string, reused bool) *TeamProjectDocumentImportResult {
	r := &TeamProjectDocumentImportResult{ProjectID: p.ID, BindingRevision: b.Revision, SourceGitCommit: state.Commit, ObservedGitCommit: state.Commit, TreeDigest: state.TreeDigest, InventoryVersionID: teamDashboardString(rootID), Entries: []teamProjectGitInventoryEntry{}, CoverageGaps: []string{}, DiscoveryComplete: state.TreeDigest != "", CoverageComplete: state.Phase == "complete", Reused: reused}
	if state.Phase != "complete" && state.Phase != "complete_with_gaps" {
		r.NextCursor = teamDashboardString(state.Cursor)
	}
	if state.Phase == "discovery" {
		r.CoverageGaps = append(r.CoverageGaps, "document_discovery_in_progress")
	}
	if state.PendingCount > 0 {
		r.CoverageGaps = append(r.CoverageGaps, fmt.Sprintf("document_bodies_pending:%d", state.PendingCount))
	}
	if state.ExcludedCount > 0 {
		r.CoverageGaps = append(r.CoverageGaps, fmt.Sprintf("document_inventory_excluded:%d", state.ExcludedCount))
	}
	if state.FailureCode != "" {
		r.CoverageGaps = append(r.CoverageGaps, state.FailureCode)
	}
	return r
}

func teamProjectImportRepository(entry TeamProjectRepositoryEntry, exclusions []string) TeamProjectGitRepository {
	return TeamProjectGitRepository{RepositoryID: entry.ID, Remote: entry.Remote, Branch: entry.Branch, CacheRoot: entry.CacheRoot, GitExecutable: entry.GitExecutable, CredentialHelper: entry.CredentialHelper, ExcludePrefix: entry.EvidencePrefix, ExcludePrefixes: exclusions}
}

func teamProjectCollectionError(err error) string {
	if err == nil {
		return ""
	}
	value := err.Error()
	if strings.HasPrefix(value, "team_") && len(value) <= 128 && !strings.ContainsAny(value, " \t\r\n/:\\") {
		return value
	}
	return "team_document_object_receive_deferred"
}
