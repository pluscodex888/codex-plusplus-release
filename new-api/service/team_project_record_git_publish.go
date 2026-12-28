package service

import (
	"context"
	"errors"
	"fmt"
	"path"
	"reflect"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

type recordGitManifest struct {
	Schema      string                       `json:"schema"`
	Publication string                       `json:"publication"`
	Sequence    int64                        `json:"sequence"`
	Kind        string                       `json:"kind"`
	Before      recordGitCursor              `json:"before"`
	After       recordGitCursor              `json:"after"`
	ObjectRef   string                       `json:"object_ref"`
	StartFile   int                          `json:"start_file"`
	EndFile     int                          `json:"end_file"`
	TotalFiles  int                          `json:"total_files"`
	CipherFiles []TeamProjectBlobArchiveFile `json:"cipher_files"`
	Previous    *executionGitPointer         `json:"previous"`
	Execution   *executionGitPointer         `json:"execution,omitempty"`
}

type recordGitPlan struct {
	Schema         string                       `json:"schema"`
	Version        string                       `json:"version"`
	Root           string                       `json:"root"`
	RecoverySHA256 string                       `json:"recovery_sha256"`
	Manifest       recordGitManifest            `json:"manifest"`
	Files          []TeamProjectBlobArchiveFile `json:"files"`
}

func recordGitPlanRead(step model.TeamProjectRecordGitStep) (*recordGitPlan, error) {
	var plan recordGitPlan
	if len(step.PlanJSON) > 2<<20 || TeamBytesDigest([]byte(step.PlanJSON)) != step.PlanSHA256 || common.DecodeJsonStrict([]byte(step.PlanJSON), &plan) != nil || plan.Schema != recordGitSchema || plan.Manifest.Schema != recordGitSchema || plan.Manifest.Publication != step.HeadID || plan.Manifest.Sequence != step.Sequence || plan.Version != fmt.Sprintf("%s-record-%d", step.HeadID, step.Sequence) || !teamGitPath(plan.Root) || path.Base(plan.Root) != plan.Version || !teamBlobValidID(plan.Manifest.ObjectRef) || len(plan.RecoverySHA256) != 64 || !teamGitOID(plan.RecoverySHA256) {
		return nil, errors.New("team_record_git_plan_invalid")
	}
	m := plan.Manifest
	if m.Kind != "facts" && m.Kind != "documents" && m.Kind != "root" || m.StartFile < 0 || m.EndFile <= m.StartFile || m.EndFile > m.TotalFiles || m.EndFile-m.StartFile != len(m.CipherFiles) || len(m.CipherFiles) > 3 || len(plan.Files) != len(m.CipherFiles)+1 {
		return nil, errors.New("team_record_git_plan_range_invalid")
	}
	for i, f := range m.CipherFiles {
		name := "recovery.json"
		if m.StartFile+i == 1 {
			name = "manifest.bin"
		} else if m.StartFile+i > 1 {
			name = teamBlobChunkName(int64(m.StartFile + i - 2))
		}
		expected := TeamProjectBlobArchiveFile{Path: path.Join(plan.Root, f.Path), SHA256: f.SHA256, Bytes: f.Bytes}
		if f.Path != name || !teamGitPath(f.Path) || path.Base(f.Path) != f.Path || f.Bytes <= 0 || f.Bytes > teamGitFileLimit || len(f.SHA256) != 64 || !teamGitOID(f.SHA256) || plan.Files[i] != expected {
			return nil, errors.New("team_record_git_plan_files_invalid")
		}
	}
	raw, err := common.Marshal(m)
	if err != nil {
		return nil, err
	}
	if plan.Files[len(plan.Files)-1] != (TeamProjectBlobArchiveFile{Path: path.Join(plan.Root, "manifest.json"), SHA256: TeamBytesDigest(raw), Bytes: int64(len(raw))}) {
		return nil, errors.New("team_record_git_plan_manifest_invalid")
	}
	return &plan, nil
}

func recordGitReadStep(step model.TeamProjectRecordGitStep, branch string) (*recordGitPlan, *executionGitPointer, error) {
	plan, err := recordGitPlanRead(step)
	if err != nil {
		return nil, nil, err
	}
	if step.State != "verified" {
		return nil, nil, errors.New("team_record_git_receipt_pending")
	}
	pointer, err := executionGitReadStep(model.TeamProjectExecutionGitStep{PointerJSON: step.PointerJSON, PointerSHA256: step.PointerSHA256, ReceiptJSON: step.ReceiptJSON, ReceiptSHA256: step.ReceiptSHA256}, branch)
	if err != nil {
		return nil, nil, err
	}
	if pointer.Version != plan.Version || !reflect.DeepEqual(pointer.Files, plan.Files) {
		return nil, nil, errors.New("team_record_git_receipt_input_mismatch")
	}
	return plan, pointer, nil
}

func (s TeamProjectArchiveService) recordGitPublish(ctx context.Context, h *model.TeamProjectRecordGit, b model.TeamProjectRepositoryBinding, c recordGitCursor) (*model.TeamProjectRecordGitStep, error) {
	if len(h.ObjectJSON) > 2<<20 || TeamBytesDigest([]byte(h.ObjectJSON)) != h.ObjectSHA256 {
		return nil, errors.New("team_record_git_object_integrity")
	}
	var obj recordGitObject
	if common.DecodeJsonStrict([]byte(h.ObjectJSON), &obj) != nil || obj.Before != c || obj.Kind != c.Stage || h.NextFile >= len(obj.Archive.Files) {
		return nil, errors.New("team_record_git_object_position")
	}
	recovery, err := recordGitArchiveRecovery(obj.Archive)
	if err != nil {
		return nil, err
	}
	previous, err := executionGitDecodePointer(h.TailJSON, h.TailSHA256, b.Branch)
	if err != nil {
		return nil, err
	}
	end := h.NextFile
	var size int64
	for end < len(obj.Archive.Files) && end-h.NextFile < 3 {
		file := obj.Archive.Files[end]
		if end > h.NextFile && size+file.Bytes > 8<<20 {
			break
		}
		size += file.Bytes
		end++
	}
	version := fmt.Sprintf("%s-record-%d", h.ID, h.StepCount+1)
	root := path.Join(b.EvidencePrefix, "records", h.ID, version)
	m := recordGitManifest{Schema: recordGitSchema, Publication: h.ID, Sequence: h.StepCount + 1, Kind: obj.Kind, Before: obj.Before, After: obj.After, ObjectRef: obj.Archive.ObjectRef, StartFile: h.NextFile, EndFile: end, TotalFiles: len(obj.Archive.Files), CipherFiles: obj.Archive.Files[h.NextFile:end], Previous: previous, Execution: obj.Execution}
	plan := recordGitPlan{Schema: recordGitSchema, Version: version, Root: root, RecoverySHA256: recovery, Manifest: m, Files: []TeamProjectBlobArchiveFile{}}
	for _, f := range m.CipherFiles {
		plan.Files = append(plan.Files, TeamProjectBlobArchiveFile{Path: path.Join(root, f.Path), SHA256: f.SHA256, Bytes: f.Bytes})
	}
	manifest, err := common.Marshal(m)
	if err != nil {
		return nil, err
	}
	plan.Files = append(plan.Files, TeamProjectBlobArchiveFile{Path: path.Join(root, "manifest.json"), SHA256: TeamBytesDigest(manifest), Bytes: int64(len(manifest))})
	raw, err := common.Marshal(plan)
	if err != nil {
		return nil, err
	}
	step := model.TeamProjectRecordGitStep{HeadID: h.ID, Sequence: h.StepCount + 1, State: "prepared", PlanJSON: model.TeamDocument(raw), PlanSHA256: TeamBytesDigest(raw), CreatedAt: s.now()}
	if _, err = recordGitPlanRead(step); err != nil {
		return nil, err
	}
	var saved model.TeamProjectRecordGitStep
	err = s.DB.WithContext(ctx).First(&saved, "head_id = ? AND sequence = ?", h.ID, step.Sequence).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		// This transaction commits BEFORE the first network send. A failed/
		// unknown Create is not permission to generate another publication ID.
		if err = s.DB.WithContext(ctx).Create(&step).Error; err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	} else {
		if saved.State != "prepared" || saved.PlanSHA256 != step.PlanSHA256 || saved.PlanJSON != step.PlanJSON {
			return nil, errors.New("team_record_git_prepared_plan_conflict")
		}
		step = saved
	}
	store, err := s.objectStore(s.DB)
	if err != nil {
		return nil, err
	}
	session, err := store.PrepareArchiveVersion(ctx, h.OwnerKey, h.ProjectID, obj.Archive.ObjectRef, recovery)
	if err != nil {
		return nil, err
	}
	files := []TeamProjectGitFile{}
	for i, f := range m.CipherFiles {
		body, e := session.ReadFile(ctx, f.Path)
		if e != nil {
			return nil, e
		}
		if int64(len(body)) != f.Bytes || TeamBytesDigest(body) != f.SHA256 {
			return nil, errors.New("team_record_git_cipher_changed")
		}
		files = append(files, TeamProjectGitFile{Path: plan.Files[i].Path, SHA256: f.SHA256, Content: body})
	}
	files = append(files, TeamProjectGitFile{Path: path.Join(root, "manifest.json"), SHA256: TeamBytesDigest(manifest), Content: manifest})
	input := TeamProjectGitArchiveInput{DataVersion: version, Files: files}
	if _, err = teamGitValidateInput(input); err != nil {
		return nil, err
	}
	_, entry, err := s.recordGitScope(ctx, s.DB, *h)
	if err != nil {
		return nil, err
	}
	publish := s.Archive
	if publish == nil {
		publish = ArchiveTeamProjectSnapshotGit
	}
	receipt, err := publish(ctx, teamProjectImportRepository(entry, nil), input)
	if err != nil {
		return nil, err
	}
	if !validTeamProjectArchiveReceipt(receipt, b.Branch) || len(receipt.Files) != len(files) {
		return nil, errors.New("team_record_git_receipt_invalid")
	}
	for _, f := range files {
		if receipt.Files[f.Path] != f.SHA256 {
			return nil, errors.New("team_record_git_remote_bytes_unverified")
		}
	}
	pointer := executionGitPointer{Version: version, Commit: receipt.Commit, ObjectFormat: receipt.ObjectFormat, RemoteRef: receipt.RemoteRef, Files: plan.Files}
	ptr, err := common.Marshal(pointer)
	if err != nil {
		return nil, err
	}
	proof, err := common.Marshal(receipt)
	if err != nil {
		return nil, err
	}
	step.State = "verified"
	step.PointerJSON = model.TeamDocument(ptr)
	step.PointerSHA256 = TeamBytesDigest(ptr)
	step.ReceiptJSON = model.TeamDocument(proof)
	step.ReceiptSHA256 = TeamBytesDigest(proof)
	h.StepCount++
	h.TailJSON = step.PointerJSON
	h.TailSHA256 = step.PointerSHA256
	h.NextFile = end
	if end == len(obj.Archive.Files) {
		h.ObjectJSON = "null"
		h.ObjectSHA256 = TeamBytesDigest([]byte("null"))
		h.NextFile = 0
		if err = recordGitSetCursor(h, obj.After); err != nil {
			return nil, err
		}
		if obj.Kind == "root" {
			if obj.Execution == nil || obj.After.Stage != "done" {
				return nil, errors.New("team_record_git_root_execution_missing")
			}
			h.State = "verified"
			h.GitCommit = receipt.Commit
			h.VerifiedAt = receipt.VerifiedAt
		}
	}
	return &step, nil
}

func (s TeamProjectArchiveService) recordGitTailCheck(ctx context.Context, h model.TeamProjectRecordGit, b model.TeamProjectRepositoryBinding) error {
	if h.StepCount == 0 {
		if h.TailJSON != "null" || h.TailSHA256 != TeamBytesDigest([]byte("null")) {
			return errors.New("team_record_git_tail_invalid")
		}
		return nil
	}
	var step model.TeamProjectRecordGitStep
	if err := s.DB.WithContext(ctx).First(&step, "head_id = ? AND sequence = ?", h.ID, h.StepCount).Error; err != nil {
		return err
	}
	_, _, err := recordGitReadStep(step, b.Branch)
	if err != nil {
		return err
	}
	if step.PointerJSON != h.TailJSON || step.PointerSHA256 != h.TailSHA256 {
		return errors.New("team_record_git_tail_invalid")
	}
	return nil
}

func (s TeamProjectArchiveService) recordGitAudit(ctx context.Context, h *model.TeamProjectRecordGit, b model.TeamProjectRepositoryBinding) error {
	var steps []model.TeamProjectRecordGitStep
	if err := s.DB.WithContext(ctx).Where("head_id = ? AND sequence > ?", h.ID, h.AuditSequence).Order("sequence").Limit(32).Find(&steps).Error; err != nil {
		return err
	}
	for _, step := range steps {
		if step.Sequence != h.AuditSequence+1 || step.Sequence > h.StepCount {
			return errors.New("team_record_git_chain_incomplete")
		}
		plan, _, err := recordGitReadStep(step, b.Branch)
		if err != nil {
			return err
		}
		if err = s.recordGitCoverage(ctx, *h, step, *plan, b.Branch); err != nil {
			return err
		}
		previous, err := common.Marshal(plan.Manifest.Previous)
		if err != nil {
			return err
		}
		if TeamBytesDigest(previous) != h.AuditTailSHA256 || plan.Manifest.Kind == "root" {
			return errors.New("team_record_git_chain_mismatch")
		}
		h.AuditSequence = step.Sequence
		h.AuditTailSHA256 = step.PointerSHA256
	}
	if h.AuditSequence == h.StepCount {
		if h.AuditTailSHA256 != h.TailSHA256 {
			return errors.New("team_record_git_chain_mismatch")
		}
		var count int64
		if err := s.DB.WithContext(ctx).Model(&model.TeamProjectRecordGitStep{}).Where("head_id = ?", h.ID).Count(&count).Error; err != nil {
			return err
		}
		if count != h.StepCount {
			return errors.New("team_record_git_chain_incomplete")
		}
		var last model.TeamProjectRecordGitStep
		if err := s.DB.WithContext(ctx).First(&last, "head_id = ? AND sequence = ?", h.ID, h.StepCount).Error; err != nil {
			return err
		}
		plan, _, err := recordGitReadStep(last, b.Branch)
		if err != nil {
			return err
		}
		end, err := s.recordGitNormalizeCursor(ctx, *h, plan.Manifest.After)
		if err != nil {
			return err
		}
		if plan.Manifest.EndFile != plan.Manifest.TotalFiles || end.Stage != "audit" {
			return errors.New("team_record_git_coverage_incomplete")
		}
		return recordGitSetCursor(h, recordGitCursor{Stage: "root"})
	}
	if len(steps) == 0 {
		return errors.New("team_record_git_chain_incomplete")
	}
	return nil
}

func (s TeamProjectArchiveService) recordGitCompleted(ctx context.Context, h model.TeamProjectRecordGit, b model.TeamProjectRepositoryBinding, c recordGitCursor) error {
	if c.Stage != "done" || h.ObjectJSON != "null" || h.NextFile != 0 || h.VerifiedAt <= 0 || h.AuditSequence != h.StepCount-1 {
		return errors.New("team_record_git_completion_invalid")
	}
	var step model.TeamProjectRecordGitStep
	if err := s.DB.WithContext(ctx).First(&step, "head_id = ? AND sequence = ?", h.ID, h.StepCount).Error; err != nil {
		return err
	}
	plan, pointer, err := recordGitReadStep(step, b.Branch)
	if err != nil {
		return err
	}
	if plan.Manifest.Kind != "root" || plan.Manifest.Execution == nil || pointer.Commit != h.GitCommit || plan.Manifest.StartFile != 0 || plan.Manifest.EndFile != plan.Manifest.TotalFiles {
		return errors.New("team_record_git_completion_invalid")
	}
	previous, err := common.Marshal(plan.Manifest.Previous)
	if err != nil {
		return err
	}
	if TeamBytesDigest(previous) != h.AuditTailSHA256 {
		return errors.New("team_record_git_completion_invalid")
	}
	var count int64
	if err = s.DB.WithContext(ctx).Model(&model.TeamProjectRecordGitStep{}).Where("head_id = ?", h.ID).Count(&count).Error; err != nil {
		return err
	}
	if count != h.StepCount {
		return errors.New("team_record_git_chain_incomplete")
	}
	return nil
}
