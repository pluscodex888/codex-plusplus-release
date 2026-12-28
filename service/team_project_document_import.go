package service

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const teamProjectGitInventorySchema = "team.project.document-inventory.v1"
const teamProjectGitInventoryPageSchema = "team.project.document-inventory-page.v1"
const teamProjectGitDocumentScope = "repository-documents-recursive/v3"

// The cursor is a persisted, owned inventory page ID. Remote names, paths and
// transport cursors never come from the browser. Each next page uses its stored
// exact commit, including when the repository branch changes meanwhile.
type TeamProjectDocumentImportInput struct {
	ExpectedBindingRevision int64  `json:"expected_binding_revision"`
	Cursor                  string `json:"cursor,omitempty"`
	Limit                   int    `json:"limit,omitempty"`
}

type TeamProjectDocumentImportResult struct {
	ProjectID          string                         `json:"project_id"`
	BindingRevision    int64                          `json:"binding_revision"`
	SourceGitCommit    string                         `json:"source_git_commit"`
	ObservedGitCommit  string                         `json:"observed_git_commit"`
	TreeDigest         string                         `json:"tree_digest"`
	InventoryVersionID *string                        `json:"inventory_version_id"`
	PageVersionID      *string                        `json:"page_version_id"`
	NextCursor         *string                        `json:"next_cursor"`
	Entries            []teamProjectGitInventoryEntry `json:"entries"`
	CoverageGaps       []string                       `json:"coverage_gaps"`
	DiscoveryComplete  bool                           `json:"discovery_complete"`
	CoverageComplete   bool                           `json:"coverage_complete"`
	Reused             bool                           `json:"reused"`
}

type teamProjectGitInventoryEntry struct {
	Path              string `json:"path"`
	BlobOID           string `json:"blob_oid"`
	Bytes             int64  `json:"bytes"`
	SHA256            string `json:"sha256,omitempty"`
	VersionID         string `json:"version_id,omitempty"`
	SourceGitCommit   string `json:"source_git_commit,omitempty"`
	UnavailableReason string `json:"unavailable_reason,omitempty"`
}

type teamProjectGitInventory struct {
	Schema              string                         `json:"schema_version"`
	Scope               string                         `json:"scope"`
	BindingID           string                         `json:"binding_id"`
	BindingRevision     int64                          `json:"binding_revision"`
	RepositoryID        string                         `json:"repository_id"`
	SourceGitCommit     string                         `json:"source_git_commit"`
	TreeDigest          string                         `json:"tree_digest"`
	ExcludedPrefix      string                         `json:"excluded_prefix"`
	ExcludedPrefixes    []string                       `json:"excluded_prefixes"`
	PreviousPageID      string                         `json:"previous_page_id,omitempty"`
	PageIDs             []string                       `json:"page_ids,omitempty"`
	NextTransportCursor string                         `json:"next_transport_cursor,omitempty"`
	Entries             []teamProjectGitInventoryEntry `json:"entries"`
	CoverageGaps        []string                       `json:"coverage_gaps"`
	Complete            bool                           `json:"complete"`
}

type TeamProjectDocumentImportService struct {
	DB           *gorm.DB
	Registry     TeamProjectRepositoryRegistry
	Now          func() time.Time
	ReadPage     func(context.Context, TeamProjectGitRepository, string, string, int) (*TeamProjectGitDocumentPage, error)
	ReadLoopFeed func(context.Context, TeamProjectGitRepository, string) (*TeamLoopGitFeedFile, error)
	BlobStore    *TeamProjectBlobStore
	// Trusted transport injection, used by isolated local Git fixtures. HTTP
	// input can never supply a remote, executable, or local path here.
	GitRepository func(TeamProjectRepositoryEntry, []string) TeamProjectGitRepository
}

// ImportNextPage is the bounded unit used by existing maintenance. Resume the
// persisted page; a completed inventory starts a fresh read only to compare the
// stable document tree. No additional scheduler or business task is created.
func (s TeamProjectDocumentImportService) ImportNextPage(ctx context.Context, userID int, projectID string) (*TeamProjectDocumentImportResult, error) {
	var p model.TeamProject
	if err := s.DB.WithContext(ctx).Where("id = ? AND user_id = ?", projectID, userID).First(&p).Error; err != nil {
		return nil, model.ErrTeamNotFound
	}
	var b model.TeamProjectRepositoryBinding
	if err := s.DB.WithContext(ctx).Where("id = ? AND owner_key = ? AND project_id = ?", p.RepositoryBindingID, p.OwnerKey, p.ID).First(&b).Error; err != nil {
		return nil, err
	}
	if s.ReadPage == nil && (p.DocumentImportPageID == "" || p.DocumentCollectionJSON != "") {
		return s.ImportPage(ctx, userID, projectID, TeamProjectDocumentImportInput{ExpectedBindingRevision: b.Revision, Limit: 20})
	}
	cursor := p.DocumentImportPageID
	if cursor != "" {
		_, inv, err := teamProjectLoadInventory(s.DB.WithContext(ctx), p, cursor, "git_document_inventory_page")
		if err != nil {
			return nil, err
		}
		if !teamProjectInventoryMatches(inv, b) || !teamProjectInventoryExclusionsMatch(inv, s.Registry, b.NormalizedRemote) {
			cursor = ""
		}
	}
	return s.ImportPage(ctx, userID, projectID, TeamProjectDocumentImportInput{ExpectedBindingRevision: b.Revision, Cursor: cursor, Limit: 20})
}

func (s TeamProjectDocumentImportService) now() int64 {
	if s.Now != nil {
		return s.Now().Unix()
	}
	return time.Now().Unix()
}

func teamProjectImportBinding(db *gorm.DB, userID int, projectID string, revision int64) (model.TeamProject, model.TeamProjectRepositoryBinding, error) {
	var p model.TeamProject
	var b model.TeamProjectRepositoryBinding
	if userID <= 0 || db.Where("id = ? AND user_id = ?", projectID, userID).First(&p).Error != nil || p.OwnerKey != teamScopeKey(userID, p.AnswerUserID) {
		return p, b, model.ErrTeamNotFound
	}
	if err := db.Where("id = ? AND owner_key = ? AND project_id = ?", p.RepositoryBindingID, p.OwnerKey, p.ID).First(&b).Error; err != nil {
		return p, b, teamProtocolError("team_repository_authorization_required", 403, "repository authorization is required")
	}
	if !b.Private || b.AuthorizationRef == "" || (b.State != "authorized" && b.State != "verified") {
		return p, b, teamProtocolError("team_repository_authorization_required", 403, "repository authorization is required")
	}
	if revision <= 0 || b.Revision != revision {
		return p, b, teamProtocolError("team_repository_revision_conflict", 409, "repository binding changed")
	}
	return p, b, nil
}

func teamProjectLoadInventory(db *gorm.DB, p model.TeamProject, id, sourceKind string) (model.TeamProjectDocumentVersion, teamProjectGitInventory, error) {
	var row model.TeamProjectDocumentVersion
	var inv teamProjectGitInventory
	if err := db.Where("id = ? AND owner_key = ? AND project_id = ? AND source_kind = ?", id, p.OwnerKey, p.ID, sourceKind).First(&row).Error; err != nil {
		return row, inv, model.ErrTeamNotFound
	}
	body, err := TeamProjectDocumentBytes(row)
	if err != nil || common.Unmarshal(body, &inv) != nil {
		return row, inv, teamProtocolError("team_document_inventory_invalid", 409, "saved inventory needs reconciliation")
	}
	return row, inv, nil
}

func teamProjectInventoryMatches(inv teamProjectGitInventory, b model.TeamProjectRepositoryBinding) bool {
	return inv.BindingID == b.ID && inv.BindingRevision == b.Revision && inv.RepositoryID == b.RepositoryID && inv.ExcludedPrefix == b.EvidencePrefix && inv.Scope == teamProjectGitDocumentScope
}

func teamProjectImportExclusions(registry TeamProjectRepositoryRegistry, remote string) []string {
	seen := map[string]bool{}
	for _, entry := range registry.Entries {
		if entry.Remote == remote && validTeamDocumentPath(entry.EvidencePrefix) {
			seen[entry.EvidencePrefix] = true
		}
	}
	items := make([]string, 0, len(seen))
	for prefix := range seen {
		items = append(items, prefix)
	}
	sort.Strings(items)
	return items
}

func teamProjectInventoryExclusionsMatch(inv teamProjectGitInventory, registry TeamProjectRepositoryRegistry, remote string) bool {
	expected := teamProjectImportExclusions(registry, remote)
	return strings.Join(expected, "\x00") == strings.Join(inv.ExcludedPrefixes, "\x00")
}

// ImportPage is an explicit authenticated write, separate from every dashboard
// GET and the business scheduler. It cannot start a task or mutate task clocks.
func (s TeamProjectDocumentImportService) importLegacyPage(ctx context.Context, userID int, projectID string, input TeamProjectDocumentImportInput) (*TeamProjectDocumentImportResult, error) {
	if s.DB == nil {
		return nil, model.ErrTeamNotFound
	}
	limit := input.Limit
	if limit == 0 {
		limit = 20
	}
	if limit < 1 || limit > 100 || len(input.Cursor) > 64 {
		return nil, teamProtocolError("team_document_import_invalid", 400, "invalid import limit or cursor")
	}
	p, b, err := teamProjectImportBinding(s.DB.WithContext(ctx), userID, projectID, input.ExpectedBindingRevision)
	if err != nil {
		return nil, err
	}
	entry, allowed := s.Registry.ForUser(userID, b.RepositoryID)
	if !allowed || entry.Remote != b.NormalizedRemote || entry.Branch != b.Branch || entry.EvidencePrefix != b.EvidencePrefix {
		return nil, teamProtocolError("team_repository_registry_changed", 403, "repository authorization configuration changed")
	}
	exclusions := teamProjectImportExclusions(s.Registry, entry.Remote)
	var previous teamProjectGitInventory
	commit, transportCursor := "", ""
	if input.Cursor != "" {
		_, previous, err = teamProjectLoadInventory(s.DB.WithContext(ctx), p, input.Cursor, "git_document_inventory_page")
		if err != nil {
			return nil, err
		}
		if previous.Schema != teamProjectGitInventoryPageSchema || !teamProjectInventoryMatches(previous, b) || !teamProjectInventoryExclusionsMatch(previous, s.Registry, entry.Remote) || previous.NextTransportCursor == "" {
			return nil, teamProtocolError("team_document_import_cursor_invalid", 409, "inventory cursor is not active for this binding")
		}
		commit, transportCursor = previous.SourceGitCommit, previous.NextTransportCursor
	}
	reader := s.ReadPage
	if reader == nil {
		reader = ReadTeamProjectGitDocumentPage
	}
	page, err := reader(ctx, TeamProjectGitRepository{RepositoryID: entry.ID, Remote: entry.Remote, Branch: entry.Branch, CacheRoot: entry.CacheRoot, GitExecutable: entry.GitExecutable, CredentialHelper: entry.CredentialHelper, ExcludePrefix: entry.EvidencePrefix, ExcludePrefixes: exclusions}, commit, transportCursor, limit)
	if err != nil {
		return nil, teamProtocolError("team_document_git_read_failed", 502, "controlled Git document read failed")
	}
	if page == nil || page.Commit == "" || !validTeamSourceGitOID(page.Commit) || len(page.TreeDigest) != 64 || len(page.Entries) > limit || (commit != "" && (page.Commit != commit || page.TreeDigest != previous.TreeDigest)) {
		return nil, teamProtocolError("team_document_git_identity_invalid", 409, "Git page identity differs from its frozen inventory")
	}
	var result *TeamProjectDocumentImportResult
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var locked model.TeamProject
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND user_id = ?", p.ID, userID).First(&locked).Error; err != nil {
			return err
		}
		_, current, err := teamProjectImportBinding(tx, userID, p.ID, input.ExpectedBindingRevision)
		if err != nil {
			return err
		}
		if current.ID != b.ID || current.RepositoryID != b.RepositoryID {
			return teamProtocolError("team_repository_revision_conflict", 409, "repository binding changed while reading Git")
		}
		// Git I/O occurs outside the DB transaction. Fence both checkpoint
		// identities so a slower read of an old HEAD cannot replace a newer
		// completed inventory or page committed while that read was in flight.
		if locked.DocumentInventoryVersionID != p.DocumentInventoryVersionID || locked.DocumentImportPageID != p.DocumentImportPageID {
			return teamProtocolError("team_document_import_cursor_conflict", 409, "inventory changed while reading Git; resume the current checkpoint")
		}
		// A replay may return its original immutable result, but it must never
		// rewind a newer durable checkpoint. A stale branch has to start again.
		if input.Cursor != "" && locked.DocumentImportPageID != "" && locked.DocumentImportPageID != input.Cursor {
			return teamProtocolError("team_document_import_cursor_conflict", 409, "a newer inventory page has already been persisted")
		}
		if input.Cursor == "" && locked.DocumentImportPageID != "" {
			_, active, e := teamProjectLoadInventory(tx, locked, locked.DocumentImportPageID, "git_document_inventory_page")
			if e != nil {
				return e
			}
			if teamProjectInventoryMatches(active, b) && teamProjectInventoryExclusionsMatch(active, s.Registry, entry.Remote) {
				return teamProtocolError("team_document_import_cursor_conflict", 409, "resume the persisted inventory cursor")
			}
		}
		if input.Cursor != "" && locked.DocumentImportPageID == "" {
			_, active, e := teamProjectLoadInventory(tx, locked, locked.DocumentInventoryVersionID, "git_document_inventory")
			if e != nil {
				return e
			}
			if !teamProjectInventoryMatches(active, b) || active.TreeDigest != page.TreeDigest {
				return teamProtocolError("team_document_import_cursor_conflict", 409, "inventory cursor has been superseded")
			}
		}
		// A new HEAD caused only by our archive must reuse the original inventory
		// and document versions. Neither timestamps nor source commits are updated.
		stableID := teamScopeKey("git-document-inventory", b.ID, b.Revision, teamProjectGitDocumentScope, exclusions, page.TreeDigest)
		var done model.TeamProjectDocumentVersion
		e := tx.Where("owner_key = ? AND project_id = ? AND source_kind = ? AND source_id = ?", p.OwnerKey, p.ID, "git_document_inventory", stableID).First(&done).Error
		if e == nil {
			_, inventory, e := teamProjectLoadInventory(tx, p, done.ID, "git_document_inventory")
			if e != nil {
				return e
			}
			if inventory.Schema != teamProjectGitInventorySchema || !inventory.Complete || !teamProjectInventoryMatches(inventory, b) || inventory.TreeDigest != page.TreeDigest {
				return teamProtocolError("team_document_inventory_invalid", 409, "saved inventory identity mismatch")
			}
			result = teamProjectImportResponse(p.ID, b.Revision, done.ID, "", inventory, page.Commit, true)
			return teamProjectSetImportCheckpoint(tx, locked, done.ID, "")
		}
		if !errors.Is(e, gorm.ErrRecordNotFound) {
			return e
		}
		pageSourceID := teamScopeKey("git-document-inventory-page", stableID, page.Commit, transportCursor)
		var existing model.TeamProjectDocumentVersion
		e = tx.Where("owner_key = ? AND project_id = ? AND source_kind = ? AND source_id = ?", p.OwnerKey, p.ID, "git_document_inventory_page", pageSourceID).First(&existing).Error
		if e == nil {
			_, inventory, e := teamProjectLoadInventory(tx, p, existing.ID, "git_document_inventory_page")
			if e != nil {
				return e
			}
			result = teamProjectImportResponse(p.ID, b.Revision, "", existing.ID, inventory, page.Commit, true)
			return teamProjectSetImportCheckpoint(tx, locked, locked.DocumentInventoryVersionID, existing.ID)
		}
		if !errors.Is(e, gorm.ErrRecordNotFound) {
			return e
		}
		inventory := teamProjectGitInventory{Schema: teamProjectGitInventoryPageSchema, Scope: teamProjectGitDocumentScope, BindingID: b.ID, BindingRevision: b.Revision, RepositoryID: b.RepositoryID, SourceGitCommit: page.Commit, TreeDigest: page.TreeDigest, ExcludedPrefix: b.EvidencePrefix, ExcludedPrefixes: exclusions, PreviousPageID: input.Cursor, NextTransportCursor: page.NextCursor, Entries: []teamProjectGitInventoryEntry{}, CoverageGaps: []string{}}
		seen := map[string]bool{}
		for _, item := range page.Entries {
			if seen[item.Path] {
				return teamProtocolError("team_document_inventory_invalid", 409, "duplicate Git document path")
			}
			seen[item.Path] = true
			fact := teamProjectGitInventoryEntry{Path: item.Path, BlobOID: item.BlobOID, Bytes: item.Bytes, UnavailableReason: item.UnavailableReason}
			if fact.UnavailableReason == "" && !validTeamDocumentPath(item.Path) {
				fact.UnavailableReason = "unsupported_project_document_path"
			}
			if fact.UnavailableReason == "" && (item.Bytes < 0 || item.Bytes > TeamProjectStoredDocumentLimit) {
				fact.UnavailableReason = "git_document_exceeds_storage_limit"
			}
			if fact.UnavailableReason == "" {
				if int64(len(item.Content)) != item.Bytes || teamGitBlobOID(item.Content, page.ObjectFormat) != item.BlobOID {
					return teamProtocolError("team_document_git_integrity_invalid", 409, "Git document bytes differ from its blob")
				}
				fact.SHA256 = TeamBytesDigest(item.Content)
				doc, err := s.storeGitDocument(tx, p, b, item.Path, "project_document", "git_document_blob", item.BlobOID, item.BlobOID, page.Commit, item.Content, true)
				if err != nil {
					return err
				}
				fact.VersionID, fact.SourceGitCommit = doc.ID, doc.SourceGitCommit
			} else {
				inventory.CoverageGaps = append(inventory.CoverageGaps, fact.UnavailableReason+":"+item.Path)
			}
			inventory.Entries = append(inventory.Entries, fact)
		}
		body, err := common.Marshal(inventory)
		if err != nil {
			return err
		}
		pageRow, err := s.storeGitDocument(tx, p, b, ".team-document-inventory/"+pageSourceID+".json", "project_document_inventory_page", "git_document_inventory_page", pageSourceID, page.TreeDigest, page.Commit, body, false)
		if err != nil {
			return err
		}
		if page.NextCursor != "" {
			result = teamProjectImportResponse(p.ID, b.Revision, "", pageRow.ID, inventory, page.Commit, false)
			return teamProjectSetImportCheckpoint(tx, locked, locked.DocumentInventoryVersionID, pageRow.ID)
		}
		complete, err := collectTeamProjectInventoryPages(tx, p, b, pageRow.ID)
		if err != nil {
			return err
		}
		complete.Schema, complete.Complete, complete.PreviousPageID, complete.NextTransportCursor = teamProjectGitInventorySchema, true, "", ""
		body, err = common.Marshal(complete)
		if err != nil {
			return err
		}
		full, err := s.storeGitDocument(tx, p, b, ".team-document-inventory/"+stableID+".json", "project_document_inventory", "git_document_inventory", stableID, page.TreeDigest, page.Commit, body, false)
		if err != nil {
			return err
		}
		result = teamProjectImportResponse(p.ID, b.Revision, full.ID, pageRow.ID, complete, page.Commit, false)
		return teamProjectSetImportCheckpoint(tx, locked, full.ID, "")
	})
	return result, err
}

func teamProjectSetImportCheckpoint(tx *gorm.DB, p model.TeamProject, inventoryID, pageID string) error {
	if p.DocumentInventoryVersionID == inventoryID && p.DocumentImportPageID == pageID {
		return nil
	}
	return tx.Model(&model.TeamProject{}).Where("id = ? AND owner_key = ?", p.ID, p.OwnerKey).Updates(map[string]any{"document_inventory_version_id": inventoryID, "document_import_page_id": pageID}).Error
}

func teamProjectImportResponse(projectID string, revision int64, inventoryID, pageID string, inv teamProjectGitInventory, observed string, reused bool) *TeamProjectDocumentImportResult {
	r := &TeamProjectDocumentImportResult{ProjectID: projectID, BindingRevision: revision, SourceGitCommit: inv.SourceGitCommit, ObservedGitCommit: observed, TreeDigest: inv.TreeDigest, InventoryVersionID: teamDashboardString(inventoryID), PageVersionID: teamDashboardString(pageID), Entries: inv.Entries, CoverageGaps: inv.CoverageGaps, DiscoveryComplete: inv.Complete, CoverageComplete: inv.Complete && len(inv.CoverageGaps) == 0, Reused: reused}
	if !inv.Complete && inv.NextTransportCursor != "" {
		r.NextCursor = teamDashboardString(pageID)
	}
	return r
}

func (s TeamProjectDocumentImportService) storeGitDocument(tx *gorm.DB, p model.TeamProject, b model.TeamProjectRepositoryBinding, logicalPath, kind, sourceKind, sourceID, sourceVersion, commit string, body []byte, reuseBytes bool) (*model.TeamProjectDocumentVersion, error) {
	if len(body) > TeamProjectStoredDocumentLimit {
		return nil, teamProtocolError("team_document_inventory_limit", 413, "inventory exceeds controlled storage limit")
	}
	digest := TeamBytesDigest(body)
	documentID := teamScopeKey("team-project-document/v1", p.OwnerKey, p.ID, logicalPath)
	if !reuseBytes {
		documentID = teamScopeKey("team-project-server-document/v1", p.OwnerKey, p.ID, sourceKind, sourceID)
	}
	if reuseBytes {
		var matches []model.TeamProjectDocumentVersion
		if err := tx.Where("owner_key = ? AND project_id = ? AND document_id = ? AND content_sha256 = ?", p.OwnerKey, p.ID, documentID, digest).Order("revision DESC").Limit(100).Find(&matches).Error; err != nil {
			return nil, err
		}
		for _, match := range matches {
			original, err := TeamProjectDocumentBytes(match)
			if err == nil && string(original) == string(body) && match.SourceKind == "git_document_blob" && match.ReceivedAt > 0 && match.BindingID == b.ID && match.BindingRevision == b.Revision {
				return &match, nil
			}
		}
	}
	var previous model.TeamProjectDocumentVersion
	err := tx.Where("owner_key = ? AND project_id = ? AND document_id = ?", p.OwnerKey, p.ID, documentID).Order("revision DESC").First(&previous).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	encoding, stored, contentType := "utf8", string(body), "text/plain; charset=utf-8"
	if !utf8.Valid(body) || len(body) > TeamProjectInlineDocumentLimit || strings.IndexByte(string(body), 0) >= 0 {
		encoding, stored, contentType = "base64", base64.StdEncoding.EncodeToString(body), "application/octet-stream"
	}
	content := model.TeamDocument(stored)
	row := model.TeamProjectDocumentVersion{ID: common.GetUUID(), BindingID: b.ID, BindingRevision: b.Revision, PreviousVersionID: previous.ID, OwnerKey: p.OwnerKey, ProjectID: p.ID, DocumentID: documentID, Revision: previous.Revision + 1, LogicalPath: logicalPath, Kind: kind, ContentSHA256: digest, Bytes: int64(len(body)), ContentType: contentType, ContentEncoding: encoding, Content: &content, Availability: "received", ReceivedAt: s.now(), SourceKind: sourceKind, SourceID: sourceID, SourceVersion: sourceVersion, SourceGitCommit: commit, AdoptedTaskIDsJSON: "[]", CreatedAt: s.now()}
	return &row, tx.Create(&row).Error
}

func collectTeamProjectInventoryPages(tx *gorm.DB, p model.TeamProject, b model.TeamProjectRepositoryBinding, lastID string) (teamProjectGitInventory, error) {
	var result teamProjectGitInventory
	var pages []teamProjectGitInventory
	var ids []string
	seenIDs, seenPaths := map[string]bool{}, map[string]bool{}
	for id := lastID; id != ""; {
		if seenIDs[id] || len(pages) >= 4096 {
			return result, teamProtocolError("team_document_inventory_limit", 413, "inventory page chain exceeds controlled limit")
		}
		seenIDs[id] = true
		_, inv, err := teamProjectLoadInventory(tx, p, id, "git_document_inventory_page")
		if err != nil {
			return result, err
		}
		if inv.Schema != teamProjectGitInventoryPageSchema || !teamProjectInventoryMatches(inv, b) || (len(pages) > 0 && (inv.SourceGitCommit != pages[0].SourceGitCommit || inv.TreeDigest != pages[0].TreeDigest)) {
			return result, teamProtocolError("team_document_inventory_invalid", 409, "inventory page identity mismatch")
		}
		pages = append(pages, inv)
		ids = append(ids, id)
		id = inv.PreviousPageID
	}
	if len(pages) == 0 {
		return result, fmt.Errorf("team_document_inventory_empty_chain")
	}
	result = pages[0]
	result.Entries = []teamProjectGitInventoryEntry{}
	result.CoverageGaps = []string{}
	result.PageIDs = []string{}
	for i := len(pages) - 1; i >= 0; i-- {
		for _, entry := range pages[i].Entries {
			if seenPaths[entry.Path] {
				return result, teamProtocolError("team_document_inventory_invalid", 409, "inventory pages overlap")
			}
			seenPaths[entry.Path] = true
			result.Entries = append(result.Entries, entry)
		}
		result.CoverageGaps = append(result.CoverageGaps, pages[i].CoverageGaps...)
		result.PageIDs = append(result.PageIDs, ids[i])
	}
	if len(result.Entries) > 4096 {
		return result, teamProtocolError("team_document_inventory_limit", 413, "inventory document count exceeds controlled limit")
	}
	return result, nil
}
