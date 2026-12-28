package service

import (
	"context"
	"errors"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

// ImportPage retains the old frozen cursor protocol. New collections use the
// durable native inventory and bounded object receiver; GET never calls it.
func (s TeamProjectDocumentImportService) ImportPage(ctx context.Context, userID int, projectID string, input TeamProjectDocumentImportInput) (*TeamProjectDocumentImportResult, error) {
	if s.ReadPage != nil {
		return s.importLegacyPage(ctx, userID, projectID, input)
	}
	if s.DB == nil {
		return nil, model.ErrTeamNotFound
	}
	p, b, err := teamProjectImportBinding(s.DB.WithContext(ctx), userID, projectID, input.ExpectedBindingRevision)
	if err != nil {
		return nil, err
	}
	if p.DocumentCollectionJSON == "" && p.DocumentImportPageID != "" {
		if input.Cursor == "" {
			input.Cursor = p.DocumentImportPageID
		}
		return s.importLegacyPage(ctx, userID, projectID, input)
	}
	if input.Limit < 0 || input.Limit > 100 || len(input.Cursor) > 64 {
		return nil, teamProtocolError("team_document_import_invalid", 400, "invalid import limit or cursor")
	}
	entry, allowed := s.Registry.ForUser(userID, b.RepositoryID)
	if !allowed || entry.Remote != b.NormalizedRemote || entry.Branch != b.Branch || entry.EvidencePrefix != b.EvidencePrefix {
		return nil, teamProtocolError("team_repository_registry_changed", 403, "repository authorization configuration changed")
	}
	store := s.BlobStore
	if store == nil {
		store, err = ConfiguredTeamProjectBlobStore(s.DB)
		if err != nil {
			return nil, err
		}
	}
	state, err := readTeamProjectDocumentCollection(p)
	if err != nil {
		return nil, err
	}
	if input.Cursor != "" && input.Cursor != state.Cursor {
		return nil, teamProtocolError("team_document_import_cursor_conflict", 409, "resume the current document collection cursor")
	}
	exclusions := teamProjectImportExclusions(s.Registry, entry.Remote)
	repo := teamProjectImportRepository(entry, exclusions)
	if s.GitRepository != nil {
		repo = s.GitRepository(entry, exclusions)
	}
	repositoryScope := teamScopeKey("project-document-repository/v1", entry.ID, entry.Remote, entry.Branch, exclusions, TeamProjectGitInventoryPolicy)
	if state.BindingID != b.ID || state.BindingRevision != b.Revision || state.RepositoryScope != repositoryScope || state.Phase == "complete" || state.Phase == "complete_with_gaps" || state.Phase == "" {
		ref, e := store.BeginGitInventory(ctx, repo, p.OwnerKey, p.ID, "")
		if e != nil {
			return nil, e
		}
		state = teamProjectDocumentCollection{Schema: "team.project.document-collection.v1", BindingID: b.ID, BindingRevision: b.Revision, RepositoryScope: repositoryScope, InventoryRef: ref.Ref, Commit: ref.Commit, ObjectFormat: ref.ObjectFormat, Phase: "discovery"}
		if err = s.persistCollection(ctx, p, b, &state, nil); err != nil {
			return nil, err
		}
		return teamProjectStreamImportResponse(p, b, state, p.DocumentInventoryVersionID, false), nil
	}
	if state.NextRetryAt > s.now() {
		return teamProjectStreamImportResponse(p, b, state, p.DocumentInventoryVersionID, false), nil
	}
	if state.Phase == "discovery" {
		return s.advanceDocumentDiscovery(ctx, store, repo, p, b, state)
	}
	if state.Phase == "pending" {
		return s.retryPendingDocument(ctx, store, repo, p, b, state)
	}
	if state.Phase != "bodies" {
		return nil, errors.New("team_document_collection_phase_invalid")
	}
	page, err := store.ReadGitInventoryPage(ctx, p.OwnerKey, p.ID, state.InventoryRef, state.PageCursor)
	if err != nil {
		return nil, err
	}
	if page == nil || page.InventoryRef != state.InventoryRef || page.Commit != state.Commit || page.Policy != TeamProjectGitInventoryPolicy || len(page.Entries) > 256 || int64(len(page.Entries)) != page.Count || state.EntryOffset > len(page.Entries) {
		return nil, errors.New("team_document_inventory_page_identity")
	}
	state.SourcePageDigest = page.PageDigest
	if state.EntryOffset == len(page.Entries) {
		return s.advanceDocumentBodyPage(ctx, p, b, &state, page)
	}
	item := page.Entries[state.EntryOffset]
	receipt := teamProjectDocumentReceiptEntry{Ordinal: page.Start + int64(state.EntryOffset), Path: item.Path, BlobOID: item.BlobOID, Bytes: item.Bytes}
	// Explicit credential/runtime/executable exclusions remain exclusions;
	// encryption does not grant permission to collect credential files.
	if item.UnavailableReason != "" || !validTeamDocumentPath(item.Path) {
		receipt.UnavailableReason = item.UnavailableReason
		if receipt.UnavailableReason == "" {
			receipt.UnavailableReason = "unsupported_project_document_path"
		}
		state.ExcludedCount++
		state.ProcessedCount++
		state.EntryOffset++
		state.Receipts = append(state.Receipts, receipt)
		err = s.persistCollection(ctx, p, b, &state, nil)
		return teamProjectStreamImportResponse(p, b, state, p.DocumentInventoryVersionID, false), err
	}
	prior, err := s.receivedGitDocument(ctx, p, b, item)
	if err != nil {
		return nil, err
	}
	var received *TeamProjectBlobReceipt
	var receiveErr error
	if prior == nil {
		source := TeamProjectBlobSource{OwnerKey: p.OwnerKey, ProjectID: p.ID, BindingID: b.ID, BindingRevision: b.Revision, Kind: "git_document_blob", ID: teamScopeKey("git-document-path", p.OwnerKey, p.ID, item.Path), Version: item.BlobOID, Commit: state.Commit, Path: item.Path, BlobOID: item.BlobOID, ObjectFormat: state.ObjectFormat, Bytes: item.Bytes, Protected: true}
		received, receiveErr = store.ReceiveGit(ctx, repo, source, 4)
	}
	if receiveErr == nil && prior == nil && (received == nil || received.State != "sealed") {
		state.FailureCode = ""
		state.NextRetryAt = 0
		err = s.persistCollection(ctx, p, b, &state, nil)
		return teamProjectStreamImportResponse(p, b, state, p.DocumentInventoryVersionID, false), err
	}
	err = s.persistCollection(ctx, p, b, &state, func(tx *gorm.DB, locked model.TeamProject) error {
		if receiveErr != nil {
			pending, e := s.storePendingGitDocument(tx, locked, b, state, item)
			if e != nil {
				return e
			}
			receipt.PendingVersionID = pending.ID
			receipt.UnavailableReason = teamProjectCollectionError(receiveErr)
			state.PendingCount++
		} else {
			doc := prior
			if doc == nil {
				var e error
				doc, e = s.storeGitObjectDocument(tx, locked, b, state, item, *received)
				if e != nil {
					return e
				}
			}
			receipt.VersionID, receipt.SHA256, receipt.Bytes = doc.ID, doc.ContentSHA256, doc.Bytes
			state.ReceivedCount++
		}
		state.ProcessedCount++
		state.EntryOffset++
		state.Receipts = append(state.Receipts, receipt)
		state.FailureCode = ""
		state.NextRetryAt = 0
		return nil
	})
	return teamProjectStreamImportResponse(p, b, state, p.DocumentInventoryVersionID, false), err
}

func (s TeamProjectDocumentImportService) advanceDocumentDiscovery(ctx context.Context, store *TeamProjectBlobStore, repo TeamProjectGitRepository, p model.TeamProject, b model.TeamProjectRepositoryBinding, state teamProjectDocumentCollection) (*TeamProjectDocumentImportResult, error) {
	ref, err := store.AdvanceGitInventory(ctx, repo, p.OwnerKey, p.ID, state.InventoryRef)
	if err != nil {
		return nil, err
	}
	if ref == nil || ref.Ref != state.InventoryRef || ref.Commit != state.Commit || ref.Policy != TeamProjectGitInventoryPolicy {
		return nil, errors.New("team_document_inventory_identity")
	}
	state.RecordCount = ref.RecordCount
	rootID := p.DocumentInventoryVersionID
	reused := false
	err = s.persistCollection(ctx, p, b, &state, func(tx *gorm.DB, locked model.TeamProject) error {
		if !ref.DiscoveryComplete {
			return nil
		}
		if len(ref.TreeDigest) != 64 {
			return errors.New("team_document_inventory_digest_missing")
		}
		state.TreeDigest = ref.TreeDigest
		// Reuse only a completed v4 receipt root. Old v3 gap inventories are
		// never accepted merely because their tree digest still matches.
		var candidates []model.TeamProjectDocumentVersion
		completeSourceID := teamProjectCompletedInventorySourceID(b, state.RepositoryScope, ref.TreeDigest)
		if e := tx.Where("owner_key = ? AND project_id = ? AND binding_id = ? AND binding_revision = ? AND source_kind = ? AND source_version = ? AND (source_id = ? OR id = ?)", p.OwnerKey, p.ID, b.ID, b.Revision, "git_document_inventory_root", ref.TreeDigest, completeSourceID, locked.DocumentInventoryVersionID).Limit(2).Find(&candidates).Error; e != nil {
			return e
		}
		for _, candidate := range candidates {
			body, e := TeamProjectDocumentBytes(candidate)
			if e != nil {
				return e
			}
			var root teamProjectDocumentInventoryRoot
			if common.Unmarshal(body, &root) != nil {
				return errors.New("team_document_inventory_root_invalid")
			}
			if root.Schema == teamProjectInventoryRootV2Schema && root.Scope == TeamProjectGitInventoryPolicy && root.RepositoryScope == state.RepositoryScope && root.BindingID == b.ID && root.BindingRevision == b.Revision && root.TreeDigest == state.TreeDigest && root.ProcessedCount == root.RecordCount {
				state.Phase = "complete"
				if root.PendingCount > 0 {
					state.Phase = "pending"
				} else if root.ExcludedCount > 0 {
					state.Phase = "complete_with_gaps"
				}
				state.InventoryRef = root.InventoryRef
				state.Commit = root.SourceGitCommit
				state.ProcessedCount = root.ProcessedCount
				state.ReceivedCount = root.ReceivedCount
				state.PendingCount = root.PendingCount
				state.ExcludedCount = root.ExcludedCount
				state.ReceiptHeadID = root.ReceiptHeadID
				state.ReceiptHeadSHA256 = root.ReceiptHeadSHA256
				state.ReceiptPageCount = root.ReceiptPageCount
				rootID = candidate.ID
				reused = true
				return teamProjectSetImportCheckpoint(tx, locked, rootID, "")
			}
		}
		state.Phase = "bodies"
		state.PageCursor = "0"
		if ref.RecordCount == 0 {
			state.Phase = "complete"
		}
		row, e := s.sealDocumentInventoryRoot(tx, locked, b, state)
		if e != nil {
			return e
		}
		rootID = row.ID
		return teamProjectSetImportCheckpoint(tx, locked, rootID, "")
	})
	return teamProjectStreamImportResponse(p, b, state, rootID, reused), err
}

func (s TeamProjectDocumentImportService) advanceDocumentBodyPage(ctx context.Context, p model.TeamProject, b model.TeamProjectRepositoryBinding, state *teamProjectDocumentCollection, page *TeamProjectGitInventoryPageData) (*TeamProjectDocumentImportResult, error) {
	rootID := p.DocumentInventoryVersionID
	err := s.persistCollection(ctx, p, b, state, func(tx *gorm.DB, locked model.TeamProject) error {
		if e := s.flushDocumentReceipts(tx, locked, b, state); e != nil {
			return e
		}
		state.EntryOffset = 0
		state.PageCursor = page.NextCursor
		if !page.DiscoveryComplete {
			if state.PageCursor == "" {
				return errors.New("team_document_inventory_cursor_missing")
			}
			return nil
		}
		if state.ProcessedCount != state.RecordCount {
			return errors.New("team_document_inventory_receipt_count")
		}
		state.Phase = "complete"
		if state.PendingCount > 0 {
			state.Phase = "pending"
			state.NextRetryAt = s.now() + 60
		} else if state.ExcludedCount > 0 {
			state.Phase = "complete_with_gaps"
		}
		row, e := s.sealDocumentInventoryRoot(tx, locked, b, *state)
		if e != nil {
			return e
		}
		rootID = row.ID
		return teamProjectSetImportCheckpoint(tx, locked, rootID, "")
	})
	return teamProjectStreamImportResponse(p, b, *state, rootID, false), err
}

func (s TeamProjectDocumentImportService) receivedGitDocument(ctx context.Context, p model.TeamProject, b model.TeamProjectRepositoryBinding, item TeamProjectGitDocumentEntry) (*model.TeamProjectDocumentVersion, error) {
	id := teamScopeKey("team-project-document/v1", p.OwnerKey, p.ID, item.Path)
	var doc model.TeamProjectDocumentVersion
	err := s.DB.WithContext(ctx).Where("owner_key = ? AND project_id = ? AND document_id = ? AND binding_id = ? AND binding_revision = ? AND source_kind = ? AND source_version = ? AND received_at > 0", p.OwnerKey, p.ID, id, b.ID, b.Revision, "git_document_blob", item.BlobOID).Order("revision DESC").First(&doc).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if doc.ContentEncoding == "object-v1" {
		var object model.TeamProjectBlobObject
		if err = s.DB.WithContext(ctx).Where("id = ? AND owner_key = ? AND project_id = ? AND binding_id = ? AND binding_revision = ? AND state = ?", doc.ObjectRef, p.OwnerKey, p.ID, b.ID, b.Revision, "sealed").First(&object).Error; err != nil {
			return nil, err
		}
		if object.PlainSHA256 != doc.ContentSHA256 || object.ExpectedBytes != doc.Bytes {
			return nil, errors.New("team_document_object_identity")
		}
	} else if _, err = TeamProjectDocumentBytes(doc); err != nil {
		return nil, err
	}
	return &doc, nil
}

func (s TeamProjectDocumentImportService) storeGitObjectDocument(tx *gorm.DB, p model.TeamProject, b model.TeamProjectRepositoryBinding, state teamProjectDocumentCollection, item TeamProjectGitDocumentEntry, receipt TeamProjectBlobReceipt) (*model.TeamProjectDocumentVersion, error) {
	if receipt.State != "sealed" || receipt.SealedAt <= 0 || receipt.ObjectRef == "" || len(receipt.PlainSHA256) != 64 || receipt.Bytes < 0 {
		return nil, errors.New("team_document_object_not_sealed")
	}
	id := teamScopeKey("team-project-document/v1", p.OwnerKey, p.ID, item.Path)
	var previous model.TeamProjectDocumentVersion
	err := tx.Where("owner_key = ? AND project_id = ? AND document_id = ?", p.OwnerKey, p.ID, id).Order("revision DESC").First(&previous).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	if previous.SourceKind == "git_document_blob" && previous.SourceVersion == item.BlobOID && previous.ObjectRef == receipt.ObjectRef && previous.ReceivedAt > 0 {
		return &previous, nil
	}
	row := model.TeamProjectDocumentVersion{ID: common.GetUUID(), BindingID: b.ID, BindingRevision: b.Revision, PreviousVersionID: previous.ID, OwnerKey: p.OwnerKey, ProjectID: p.ID, DocumentID: id, Revision: previous.Revision + 1, LogicalPath: item.Path, Kind: "project_document", ContentSHA256: receipt.PlainSHA256, Bytes: receipt.Bytes, ContentType: "application/octet-stream", ContentEncoding: "object-v1", ObjectRef: receipt.ObjectRef, Availability: "received", ReceivedAt: receipt.SealedAt, SourceKind: "git_document_blob", SourceID: item.BlobOID, SourceVersion: item.BlobOID, SourceGitCommit: state.Commit, AdoptedTaskIDsJSON: "[]", CreatedAt: s.now()}
	return &row, tx.Create(&row).Error
}

func (s TeamProjectDocumentImportService) storePendingGitDocument(tx *gorm.DB, p model.TeamProject, b model.TeamProjectRepositoryBinding, state teamProjectDocumentCollection, item TeamProjectGitDocumentEntry) (*model.TeamProjectDocumentVersion, error) {
	id := teamScopeKey("team-project-document/v1", p.OwnerKey, p.ID, item.Path)
	var row model.TeamProjectDocumentVersion
	err := tx.Where("owner_key = ? AND project_id = ? AND document_id = ? AND source_kind = ? AND source_id = ? AND source_version = ?", p.OwnerKey, p.ID, id, "git_document_pending", state.InventoryRef, item.BlobOID).First(&row).Error
	if err == nil {
		return &row, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	var previous model.TeamProjectDocumentVersion
	err = tx.Where("owner_key = ? AND project_id = ? AND document_id = ?", p.OwnerKey, p.ID, id).Order("revision DESC").First(&previous).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	row = model.TeamProjectDocumentVersion{ID: common.GetUUID(), BindingID: b.ID, BindingRevision: b.Revision, PreviousVersionID: previous.ID, OwnerKey: p.OwnerKey, ProjectID: p.ID, DocumentID: id, Revision: previous.Revision + 1, LogicalPath: item.Path, Kind: "project_document", Bytes: item.Bytes, Availability: "pending", SourceKind: "git_document_pending", SourceID: state.InventoryRef, SourceVersion: item.BlobOID, SourceGitCommit: state.Commit, AdoptedTaskIDsJSON: "[]", CreatedAt: s.now()}
	return &row, tx.Create(&row).Error
}

func (s TeamProjectDocumentImportService) retryPendingDocument(ctx context.Context, store *TeamProjectBlobStore, repo TeamProjectGitRepository, p model.TeamProject, b model.TeamProjectRepositoryBinding, state teamProjectDocumentCollection) (*TeamProjectDocumentImportResult, error) {
	var pending model.TeamProjectDocumentVersion
	query := s.DB.WithContext(ctx).Where("owner_key = ? AND project_id = ? AND source_kind = ? AND source_id = ? AND binding_id = ? AND binding_revision = ? AND id > ?", p.OwnerKey, p.ID, "git_document_pending", state.InventoryRef, b.ID, b.Revision, state.PendingCursor)
	query = query.Where("NOT EXISTS (SELECT 1 FROM team_project_document_versions resolution WHERE resolution.owner_key = team_project_document_versions.owner_key AND resolution.project_id = team_project_document_versions.project_id AND resolution.source_kind = ? AND resolution.source_id = team_project_document_versions.id)", "git_document_pending_resolution")
	// The source list is already sealed; UUID pagination is safe here because
	// no more pending rows are inserted into this inventory after its first pass.
	err := query.Order("id").First(&pending).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		state.PendingCursor = ""
		state.NextRetryAt = s.now() + 60
		if state.PendingCount == 0 {
			state.Phase = "complete"
			if state.ExcludedCount > 0 {
				state.Phase = "complete_with_gaps"
			}
		}
		err = s.persistCollection(ctx, p, b, &state, nil)
		return teamProjectStreamImportResponse(p, b, state, p.DocumentInventoryVersionID, false), err
	}
	if err != nil {
		return nil, err
	}
	item := TeamProjectGitDocumentEntry{Path: pending.LogicalPath, BlobOID: pending.SourceVersion, Bytes: pending.Bytes}
	prior, err := s.receivedGitDocument(ctx, p, b, item)
	if err != nil {
		return nil, err
	}
	source := TeamProjectBlobSource{OwnerKey: p.OwnerKey, ProjectID: p.ID, BindingID: b.ID, BindingRevision: b.Revision, Kind: "git_document_blob", ID: teamScopeKey("git-document-path", p.OwnerKey, p.ID, item.Path), Version: item.BlobOID, Commit: state.Commit, Path: item.Path, BlobOID: item.BlobOID, ObjectFormat: state.ObjectFormat, Bytes: item.Bytes, Protected: true}
	var receipt *TeamProjectBlobReceipt
	var receiveErr error
	if prior == nil {
		receipt, receiveErr = store.ReceiveGit(ctx, repo, source, 4)
	}
	rootID := p.DocumentInventoryVersionID
	err = s.persistCollection(ctx, p, b, &state, func(tx *gorm.DB, locked model.TeamProject) error {
		if receiveErr != nil {
			state.FailureCode = teamProjectCollectionError(receiveErr)
			state.PendingCursor = pending.ID
			return nil
		}
		if prior == nil && (receipt == nil || receipt.State != "sealed") {
			state.FailureCode = ""
			return nil
		}
		doc := prior
		var e error
		if doc == nil {
			doc, e = s.storeGitObjectDocument(tx, locked, b, state, item, *receipt)
			if e != nil {
				return e
			}
		}
		var resolved model.TeamProjectDocumentVersion
		e = tx.Where("owner_key = ? AND project_id = ? AND source_kind = ? AND source_id = ?", locked.OwnerKey, locked.ID, "git_document_pending_resolution", pending.ID).First(&resolved).Error
		if e == nil {
			state.PendingCursor = pending.ID
			return nil
		}
		if !errors.Is(e, gorm.ErrRecordNotFound) {
			return e
		}
		state.Receipts = append(state.Receipts, teamProjectDocumentReceiptEntry{Ordinal: -1, Path: item.Path, BlobOID: item.BlobOID, Bytes: doc.Bytes, VersionID: doc.ID, SHA256: doc.ContentSHA256, PendingVersionID: pending.ID})
		if state.PendingCount < 1 {
			return errors.New("team_document_pending_count_invalid")
		}
		state.PendingCount--
		state.ReceivedCount++
		state.PendingCursor = pending.ID
		state.FailureCode = ""
		if e = s.flushDocumentReceipts(tx, locked, b, &state); e != nil {
			return e
		}
		proof, e := common.Marshal(map[string]any{"schema_version": "team.project.document-resolution.v1", "inventory_ref": state.InventoryRef, "pending_version_id": pending.ID, "received_version_id": doc.ID, "receipt_page_id": state.ReceiptHeadID, "receipt_page_sha256": state.ReceiptHeadSHA256})
		if e != nil {
			return e
		}
		if _, e = s.storeGitDocument(tx, locked, b, ".team-document-inventory/resolutions/"+pending.ID+".json", "project_document_receipt", "git_document_pending_resolution", pending.ID, doc.ID, state.Commit, proof, false); e != nil {
			return e
		}
		if state.PendingCount == 0 {
			state.Phase = "complete"
			if state.ExcludedCount > 0 {
				state.Phase = "complete_with_gaps"
			}
		}
		row, e := s.sealDocumentInventoryRoot(tx, locked, b, state)
		if e != nil {
			return e
		}
		rootID = row.ID
		return teamProjectSetImportCheckpoint(tx, locked, rootID, "")
	})
	return teamProjectStreamImportResponse(p, b, state, rootID, false), err
}
