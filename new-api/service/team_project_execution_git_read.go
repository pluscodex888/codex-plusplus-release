package service

import (
	"context"
	"errors"
	"path"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

// ResolveExecutionGitObject uses the indexed, immutable Git receipt. It does
// not need the original local object row, plaintext, or a full-project scan.
func (s TeamProjectArchiveService) ResolveExecutionGitObject(ctx context.Context, userID int, projectID, publicationID, objectRef string) (*TeamProjectArchivedObjectLocation, error) {
	if s.DB == nil || !executionGitValidPublicationID(publicationID) || !teamBlobValidID(objectRef) {
		return nil, model.ErrTeamNotFound
	}
	var project model.TeamProject
	if err := s.DB.WithContext(ctx).First(&project, "id = ? AND user_id = ?", projectID, userID).Error; err != nil || project.OwnerKey != teamScopeKey(userID, project.AnswerUserID) {
		return nil, model.ErrTeamNotFound
	}
	var head model.TeamProjectExecutionGit
	if err := s.DB.WithContext(ctx).First(&head, "id = ? AND owner_key = ? AND project_id = ?", publicationID, project.OwnerKey, project.ID).Error; err != nil {
		return nil, model.ErrTeamNotFound
	}
	binding, entry, err := s.executionGitScope(ctx, s.DB, head)
	if err != nil {
		return nil, err
	}
	if head.State != "verified" || head.NextPage != head.PageCount+1 || head.NextObject != 0 || head.VerifiedAt <= 0 || head.StepCount < 1 {
		return nil, errors.New("team_execution_git_not_verified")
	}
	var root model.TeamProjectExecutionGitStep
	if err = s.DB.WithContext(ctx).First(&root, "head_id = ? AND sequence = ?", head.ID, head.StepCount).Error; err != nil {
		return nil, err
	}
	rootPointer, err := executionGitReadStep(root, binding.Branch)
	if err != nil {
		return nil, err
	}
	if root.Kind != "root" || rootPointer.Commit != head.GitCommit {
		return nil, errors.New("team_execution_git_completion_invalid")
	}
	var step model.TeamProjectExecutionGitStep
	if err = s.DB.WithContext(ctx).Where("scope_id = ? AND object_ref = ? AND kind = ?", head.ID, objectRef, "object").Order("sequence").First(&step).Error; err != nil {
		return nil, model.ErrTeamNotFound
	}
	if step.HeadID != head.ID || step.Sequence < 1 || step.Sequence >= head.StepCount || step.PageNo < 1 || step.PageNo > head.PageCount {
		return nil, errors.New("team_execution_git_object_receipt_mismatch")
	}
	pointer, err := executionGitReadStep(step, binding.Branch)
	if err != nil {
		return nil, err
	}
	version := executionGitVersion(head, step.PageNo, step.Ordinal, "object")
	if pointer.Version != version {
		return nil, errors.New("team_execution_git_object_receipt_mismatch")
	}
	var receipt TeamProjectGitReceipt
	if common.DecodeJsonStrict([]byte(step.ReceiptJSON), &receipt) != nil {
		return nil, errors.New("team_execution_git_receipt_integrity")
	}
	base := path.Join(entry.EvidencePrefix, "execution", head.ID, version)
	archive := TeamProjectBlobArchive{ObjectRef: objectRef, Encoding: "encrypted-chunks-v1"}
	result := &TeamProjectArchivedObjectLocation{BindingID: binding.ID, BindingRevision: binding.Revision, RepositoryID: binding.RepositoryID}
	manifest := false
	for _, file := range pointer.Files {
		if path.Dir(file.Path) != base {
			return nil, errors.New("team_execution_git_object_path_invalid")
		}
		name := path.Base(file.Path)
		if name == "manifest.json" {
			manifest = true
			continue
		}
		archive.Files = append(archive.Files, TeamProjectBlobArchiveFile{Path: name, SHA256: file.SHA256, Bytes: file.Bytes})
		result.Files = append(result.Files, TeamProjectArchivedObjectFileLocation{FileName: name, RelativePath: file.Path, SHA256: file.SHA256, Bytes: file.Bytes, Commit: receipt.Commit, ObjectFormat: receipt.ObjectFormat, RemoteRef: receipt.RemoteRef, RemoteCommit: receipt.RemoteCommit})
	}
	if !manifest {
		return nil, errors.New("team_execution_git_object_manifest_missing")
	}
	if _, err = executionArchiveRecoverySHA(archive); err != nil {
		return nil, err
	}
	return result, nil
}
