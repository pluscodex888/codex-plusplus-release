package service

import (
	"bytes"
	"context"
	"errors"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

func (s TeamProjectArchiveService) recordGitPrepare(ctx context.Context, h *model.TeamProjectRecordGit, cut model.TeamProjectFactCapture, p model.TeamProject, b model.TeamProjectRepositoryBinding, c recordGitCursor) error {
	if h.ObjectSHA256 != TeamBytesDigest([]byte("null")) || h.NextFile != 0 {
		return errors.New("team_record_git_object_checkpoint_invalid")
	}
	obj := recordGitObject{Kind: c.Stage, Before: c, After: c}
	switch c.Stage {
	case "facts":
		specs := model.TeamProjectFactSourceSpecs()
		if c.Source == len(specs) {
			return recordGitSetCursor(h, recordGitCursor{Stage: "documents"})
		}
		var source model.TeamProjectFactCaptureSource
		if err := s.DB.WithContext(ctx).First(&source, "capture_id = ? AND source_kind = ?", cut.ID, specs[c.Source].Kind).Error; err != nil {
			return err
		}
		if source.State != "complete" || source.ProcessedRows != source.ExpectedRows || c.Page >= source.PageCount {
			return errors.New("team_record_git_source_checkpoint_invalid")
		}
		prepared, err := s.prepareFactOriginalSegment(ctx, p.UserID, p.ID, cut.ID, specs[c.Source].Kind, c.Page, c.Ordinal)
		if err != nil {
			return err
		}
		obj.Archive = prepared.Archive
		obj.After.Ordinal = prepared.Next
		if prepared.PageComplete {
			obj.After.Page++
			obj.After.Ordinal = 0
			if obj.After.Page == source.PageCount {
				obj.After.Source++
				obj.After.Page = 0
			}
		} else if prepared.Next <= c.Ordinal {
			return errors.New("team_record_git_segment_no_progress")
		}
	case "documents":
		var source model.TeamProjectFactCaptureSource
		if err := s.DB.WithContext(ctx).First(&source, "capture_id = ? AND source_kind = ?", cut.ID, "document_versions").Error; err != nil {
			return err
		}
		if source.State != "complete" || source.ProcessedRows != source.ExpectedRows || c.Page > source.PageCount {
			return errors.New("team_record_git_document_checkpoint_invalid")
		}
		if c.Page == source.PageCount {
			return recordGitSetCursor(h, recordGitCursor{Stage: "audit"})
		}
		page, err := (TeamProjectFactPageService{DB: s.DB, Now: s.Now}).ReadPage(ctx, p.UserID, p.ID, cut.ID, "document_versions", c.Page)
		if err != nil {
			return err
		}
		if c.Ordinal > len(page.Entries) {
			return errors.New("team_record_git_document_checkpoint_invalid")
		}
		if c.Ordinal == len(page.Entries) {
			c.Page++
			c.Ordinal = 0
			return recordGitSetCursor(h, c)
		}
		prepared, err := s.prepareFactDocumentOriginal(ctx, p.UserID, p.ID, cut.ID, c.Page, c.Ordinal)
		if err != nil {
			return err
		}
		if prepared.State != "sealed" {
			return nil
		}
		obj.Archive = prepared.Archive
		obj.After.Ordinal++
	case "root":
		if h.AuditSequence != h.StepCount || h.AuditTailSHA256 != h.TailSHA256 {
			return errors.New("team_record_git_audit_incomplete")
		}
		if err := VerifyTeamProjectFactReady(ctx, s.DB, cut); err != nil {
			return err
		}
		var execution model.TeamProjectExecutionGit
		if err := recordGitQuery(s.DB.WithContext(ctx), p, b, cut.ID).First(&execution).Error; err != nil {
			return err
		}
		if execution.State != "verified" {
			return errors.New("team_record_git_execution_pending")
		}
		var index model.TeamProjectExecutionIndex
		if err := s.DB.WithContext(ctx).First(&index, "capture_id = ?", cut.ID).Error; err != nil {
			return err
		}
		if err := s.executionGitHeadCheck(ctx, execution, index, b); err != nil {
			return err
		}
		if err := s.executionGitVerifyCompletion(ctx, execution, b); err != nil {
			return err
		}
		var root model.TeamProjectExecutionGitStep
		if err := s.DB.WithContext(ctx).First(&root, "head_id = ? AND sequence = ?", execution.ID, execution.StepCount).Error; err != nil {
			return err
		}
		pointer, err := executionGitReadStep(root, b.Branch)
		if err != nil {
			return err
		}
		obj.Execution = pointer
		// Original hashes and counts live INSIDE the encrypted root, not the
		// outer transport manifest. Captured scope is explicit: imported/discovered
		// documents outside this immutable observation are not claimed complete.
		sources, err := teamFactPageSources(ctx, s.DB, cut)
		if err != nil {
			return err
		}
		payload := struct {
			Schema                string                               `json:"schema"`
			Scope                 string                               `json:"scope"`
			CaptureID             string                               `json:"capture_id"`
			SourceDigest          string                               `json:"source_digest"`
			PageRoot              string                               `json:"page_root"`
			ColumnsDigest         string                               `json:"columns_digest"`
			PageCount             int64                                `json:"page_count"`
			Sources               []model.TeamProjectFactCaptureSource `json:"sources"`
			Parts                 int64                                `json:"parts"`
			Execution             *executionGitPointer                 `json:"execution"`
			ExecutionCoverageGaps int64                                `json:"execution_coverage_gaps"`
		}{recordGitSchema, "captured_project_records", cut.ID, cut.SourceDigest, cut.ResultPageRoot, cut.SourceColumnsDigest, cut.ResultPageCount, sources, h.StepCount, pointer, index.CoverageGapCount}
		body, err := common.Marshal(payload)
		if err != nil {
			return err
		}
		if len(body) > 2<<20 {
			return errors.New("team_record_git_root_capacity")
		}
		store, err := s.objectStore(s.DB)
		if err != nil {
			return err
		}
		sha := TeamBytesDigest(body)
		receipt, err := store.Receive(ctx, TeamProjectBlobSource{OwnerKey: h.OwnerKey, ProjectID: h.ProjectID, BindingID: h.BindingID, BindingRevision: h.BindingRevision, Kind: "project_record_root", ID: h.ID, Version: sha, Bytes: int64(len(body)), ExpectedSHA256: sha, Protected: true}, bytes.NewReader(body), 1)
		if err != nil {
			return err
		}
		if receipt == nil || receipt.State != "sealed" || receipt.Encoding != "encrypted-chunks-v1" || receipt.PlainSHA256 != sha {
			return errors.New("team_record_git_root_not_sealed")
		}
		archive, err := store.PrepareArchive(ctx, h.OwnerKey, h.ProjectID, receipt.ObjectRef)
		if err != nil {
			return err
		}
		obj.Archive = archive.Descriptor
		obj.After = recordGitCursor{Stage: "done"}
	default:
		return errors.New("team_record_git_preparation_stage_invalid")
	}
	if _, err := recordGitArchiveRecovery(obj.Archive); err != nil {
		return err
	}
	raw, err := common.Marshal(obj)
	if err != nil {
		return err
	}
	if len(raw) > 2<<20 {
		return errors.New("team_record_git_object_capacity")
	}
	h.ObjectJSON = model.TeamDocument(raw)
	h.ObjectSHA256 = TeamBytesDigest(raw)
	h.NextFile = 0
	return nil
}

func recordGitArchiveRecovery(archive TeamProjectBlobArchive) (string, error) {
	if !teamBlobValidID(archive.ObjectRef) || archive.Encoding != "encrypted-chunks-v1" || len(archive.Files) < 2 {
		return "", errors.New("team_record_git_archive_invalid")
	}
	seen := map[string]bool{}
	recovery := ""
	manifest := false
	for i, f := range archive.Files {
		if seen[f.Path] || f.Bytes <= 0 || f.Bytes > teamGitFileLimit || len(f.SHA256) != 64 || !teamGitOID(f.SHA256) {
			return "", errors.New("team_record_git_archive_invalid")
		}
		seen[f.Path] = true
		switch i {
		case 0:
			if f.Path != "recovery.json" {
				return "", errors.New("team_record_git_archive_invalid")
			}
			recovery = f.SHA256
		case 1:
			if f.Path != "manifest.bin" {
				return "", errors.New("team_record_git_archive_invalid")
			}
			manifest = true
		default:
			if f.Path != teamBlobChunkName(int64(i-2)) {
				return "", errors.New("team_record_git_archive_invalid")
			}
		}
	}
	if recovery == "" || !manifest {
		return "", errors.New("team_record_git_archive_invalid")
	}
	return recovery, nil
}
