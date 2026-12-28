package service

import (
	"context"
	"errors"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

type teamProjectArchiveInventoryObject struct {
	InventoryRef string `json:"inventory_ref"`
	PageID       string `json:"page_id"`
	Ordinal      int64  `json:"ordinal"`
	SHA256       string `json:"sha256"`
	ObjectRef    string `json:"object_ref"`
}

// Native pages and receipt pages are read one at a time. The final root never
// expands their entry list, even when the inventory exceeds the old 4096 cap.
func (s TeamProjectArchiveService) freezeNativeInventoryObjects(ctx context.Context, tx *gorm.DB, p model.TeamProject, b model.TeamProjectRepositoryBinding, root teamProjectDocumentInventoryRoot, valid map[string]bool, seal func(string, string, string, []byte) (string, error), manifest *teamProjectArchiveManifest) (bool, error) {
	if root.Scope != TeamProjectGitInventoryPolicy || root.BindingID != b.ID || root.BindingRevision != b.Revision || root.RepositoryID != b.RepositoryID || !root.DiscoveryComplete || root.RecordCount < 0 || root.ProcessedCount < 0 || root.RecordCount < root.ProcessedCount {
		return false, nil
	}
	var inventory model.TeamProjectGitInventory
	if err := tx.WithContext(ctx).Where("id = ? AND owner_key = ? AND project_id = ?", root.InventoryRef, p.OwnerKey, p.ID).First(&inventory).Error; err != nil {
		return false, err
	}
	if !inventory.Complete || inventory.Policy != root.Scope || inventory.Commit != root.SourceGitCommit || inventory.TreeDigest != root.TreeDigest || inventory.RecordCount != root.RecordCount {
		return false, nil
	}
	var count int64
	previousDigest := ""
	for ordinal := int64(0); ordinal < inventory.PageCount; ordinal++ {
		page, err := readTeamProjectGitInventoryPage(ctx, tx, p.OwnerKey, p.ID, root.InventoryRef, strconv.FormatInt(ordinal, 10))
		if err != nil {
			return false, err
		}
		if page.Ordinal != ordinal || page.Start != count || (ordinal > 0 && page.ParentDigest != previousDigest) || page.DiscoveryComplete != (ordinal == inventory.PageCount-1) {
			return false, errors.New("team_archive_inventory_page_chain")
		}
		count += page.Count
		previousDigest = page.TreeDigest
		var original model.TeamProjectGitInventoryPage
		if err = tx.Where("inventory_id = ? AND ordinal = ?", root.InventoryRef, ordinal).First(&original).Error; err != nil {
			return false, err
		}
		if TeamBytesDigest([]byte(original.PageJSON)) != original.SHA256 {
			return false, errors.New("team_archive_inventory_page_integrity")
		}
		ref, err := seal("project_inventory_page", original.ID, original.SHA256, []byte(original.PageJSON))
		if err != nil {
			return false, err
		}
		manifest.InventoryObjects = append(manifest.InventoryObjects, teamProjectArchiveInventoryObject{InventoryRef: root.InventoryRef, PageID: original.ID, Ordinal: ordinal, SHA256: original.SHA256, ObjectRef: ref})
	}
	if count != root.RecordCount || (inventory.PageCount > 0 && previousDigest != root.TreeDigest) {
		return false, errors.New("team_archive_inventory_count")
	}
	if !root.CoverageComplete || root.ProcessedCount != root.RecordCount || root.ReceivedCount != root.RecordCount || root.PendingCount != 0 || root.ExcludedCount != 0 {
		return false, nil
	}
	if root.RecordCount == 0 {
		return root.ReceiptPageCount == 0 && root.ReceiptHeadID == "", nil
	}
	if root.ReceiptPageCount < 1 || root.ReceiptHeadID == "" || len(root.ReceiptHeadSHA256) != 64 {
		return false, nil
	}
	validateDoc := func(entry teamProjectDocumentReceiptEntry) error {
		if entry.VersionID == "" || !valid[entry.VersionID] || entry.UnavailableReason != "" || len(entry.SHA256) != 64 || entry.Bytes < 0 {
			return errors.New("team_archive_inventory_body_receipt")
		}
		var d model.TeamProjectDocumentVersion
		if err := tx.Where("id = ? AND owner_key = ? AND project_id = ? AND binding_id = ? AND binding_revision = ?", entry.VersionID, p.OwnerKey, p.ID, b.ID, b.Revision).First(&d).Error; err != nil {
			return err
		}
		if d.SourceKind != "git_document_blob" || d.LogicalPath != entry.Path || d.SourceVersion != entry.BlobOID || d.ContentSHA256 != entry.SHA256 || d.Bytes != entry.Bytes || d.ReceivedAt <= 0 {
			return errors.New("team_archive_inventory_body_identity")
		}
		return nil
	}
	// Only unresolved correction identities are retained, never whole entries.
	// Each must match exactly one pending entry in the original page chain.
	corrections := map[string]teamProjectDocumentReceiptEntry{}
	id, sha := root.ReceiptHeadID, root.ReceiptHeadSHA256
	expectedSourceOrdinal := root.RecordCount - 1
	for ordinal := root.ReceiptPageCount - 1; ordinal >= 0; ordinal-- {
		if id == "" || !valid[id] {
			return false, errors.New("team_archive_inventory_receipt_missing")
		}
		var row model.TeamProjectDocumentVersion
		if err := tx.Where("id = ? AND owner_key = ? AND project_id = ? AND source_kind = ?", id, p.OwnerKey, p.ID, "git_document_receipts").First(&row).Error; err != nil {
			return false, err
		}
		body, err := TeamProjectDocumentBytes(row)
		if err != nil {
			return false, err
		}
		if row.ContentSHA256 != sha || row.BindingID != b.ID || row.BindingRevision != b.Revision || row.SourceGitCommit != root.SourceGitCommit || row.SourceVersion != root.TreeDigest {
			return false, errors.New("team_archive_inventory_receipt_identity")
		}
		var page teamProjectDocumentReceiptPage
		if common.Unmarshal(body, &page) != nil || page.Schema != teamProjectInventoryReceiptsV2Schema || page.InventoryRef != root.InventoryRef || page.BindingID != b.ID || page.BindingRevision != b.Revision || page.Ordinal != ordinal || len(page.Entries) == 0 || len(page.Entries) > 256 {
			return false, errors.New("team_archive_inventory_receipt_invalid")
		}
		var source *TeamProjectGitInventoryPageData
		if page.SourcePageDigest != "" {
			source, err = readTeamProjectGitInventoryPage(ctx, tx, p.OwnerKey, p.ID, root.InventoryRef, page.SourcePageCursor)
			if err != nil {
				return false, err
			}
			if source.PageDigest != page.SourcePageDigest || len(source.Entries) != len(page.Entries) {
				return false, errors.New("team_archive_inventory_receipt_source")
			}
		}
		for i := len(page.Entries) - 1; i >= 0; i-- {
			entry := page.Entries[i]
			if entry.Ordinal == -1 {
				if source != nil || entry.PendingVersionID == "" || corrections[entry.PendingVersionID].VersionID != "" {
					return false, errors.New("team_archive_inventory_resolution_duplicate")
				}
				if err = validateDoc(entry); err != nil {
					return false, err
				}
				var resolution model.TeamProjectDocumentVersion
				if err = tx.Where("owner_key = ? AND project_id = ? AND source_kind = ? AND source_id = ? AND source_version = ?", p.OwnerKey, p.ID, "git_document_pending_resolution", entry.PendingVersionID, entry.VersionID).First(&resolution).Error; err != nil {
					return false, err
				}
				if !valid[resolution.ID] {
					return false, errors.New("team_archive_inventory_resolution_missing")
				}
				resolutionBody, e := TeamProjectDocumentBytes(resolution)
				if e != nil {
					return false, e
				}
				var proof struct {
					InventoryRef      string `json:"inventory_ref"`
					PendingVersionID  string `json:"pending_version_id"`
					ReceivedVersionID string `json:"received_version_id"`
					ReceiptPageID     string `json:"receipt_page_id"`
					ReceiptPageSHA256 string `json:"receipt_page_sha256"`
				}
				if common.Unmarshal(resolutionBody, &proof) != nil || proof.InventoryRef != root.InventoryRef || proof.PendingVersionID != entry.PendingVersionID || proof.ReceivedVersionID != entry.VersionID || proof.ReceiptPageID != row.ID || proof.ReceiptPageSHA256 != row.ContentSHA256 {
					return false, errors.New("team_archive_inventory_resolution_identity")
				}
				corrections[entry.PendingVersionID] = entry
				continue
			}
			if source == nil || entry.Ordinal != expectedSourceOrdinal || entry.Ordinal != source.Start+int64(i) || entry.Path != source.Entries[i].Path || entry.BlobOID != source.Entries[i].BlobOID {
				return false, errors.New("team_archive_inventory_receipt_order")
			}
			expectedSourceOrdinal--
			if entry.PendingVersionID != "" {
				resolved, ok := corrections[entry.PendingVersionID]
				if !ok || resolved.Path != entry.Path || resolved.BlobOID != entry.BlobOID {
					return false, errors.New("team_archive_inventory_pending_unresolved")
				}
				delete(corrections, entry.PendingVersionID)
			} else if err = validateDoc(entry); err != nil {
				return false, err
			}
		}
		id, sha = page.PreviousID, page.PreviousSHA256
	}
	return id == "" && sha == "" && expectedSourceOrdinal == -1 && len(corrections) == 0, nil
}
