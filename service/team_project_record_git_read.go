package service

import (
	"context"
	"errors"
	"path"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

// Resolve exactly one complete occurrence. Reused objects in different pages
// or document versions must not concatenate their independent occurrences.
func (s TeamProjectArchiveService) ResolveProjectRecordGitObject(ctx context.Context, userID int, projectID, publicationID, objectRef string) (*TeamProjectArchivedObjectLocation, error) {
	if !teamBlobValidID(objectRef) {
		return nil, model.ErrTeamNotFound
	}
	h, b, err := s.recordLookupHead(ctx, userID, projectID, publicationID)
	if err != nil {
		return nil, err
	}
	var object model.TeamProjectRecordObject
	if err = s.DB.WithContext(ctx).Where("head_id = ? AND object_ref = ? AND state = ?", h.ID, objectRef, "complete").Order("first_sequence").First(&object).Error; err != nil {
		return nil, err
	}
	if object.FirstSequence < 1 || object.LastSequence < object.FirstSequence || object.LastSequence > h.StepCount || object.TotalFiles < 2 || object.TotalFiles > recordLookupFileLimit || object.NextFile != object.TotalFiles || object.LastSequence-object.FirstSequence >= int64(object.TotalFiles) {
		return nil, errors.New("team_record_lookup_locator_invalid")
	}
	out := &TeamProjectArchivedObjectLocation{BindingID: b.ID, BindingRevision: b.Revision, RepositoryID: b.RepositoryID}
	archive := TeamProjectBlobArchive{ObjectRef: objectRef, Encoding: "encrypted-chunks-v1"}
	var first *recordGitPlan
	nextFile := 0
	for seq := object.FirstSequence; seq <= object.LastSequence; seq++ {
		step, plan, e := s.recordLookupStep(ctx, *h, b, seq)
		if e != nil {
			return nil, e
		}
		m := plan.Manifest
		if first == nil {
			if step.PlanSHA256 != object.FirstPlanSHA256 {
				return nil, errors.New("team_record_lookup_locator_invalid")
			}
			first = plan
		}
		if m.StartFile != nextFile || m.TotalFiles != object.TotalFiles || m.ObjectRef != objectRef || m.Kind != first.Manifest.Kind || m.Before != first.Manifest.Before || m.After != first.Manifest.After || plan.RecoverySHA256 != first.RecoverySHA256 {
			return nil, errors.New("team_record_lookup_parts_incomplete")
		}
		var receipt TeamProjectGitReceipt
		if common.DecodeJsonStrict([]byte(step.ReceiptJSON), &receipt) != nil {
			return nil, errors.New("team_record_git_receipt_invalid")
		}
		for _, f := range m.CipherFiles {
			archive.Files = append(archive.Files, f)
			out.Files = append(out.Files, TeamProjectArchivedObjectFileLocation{FileName: f.Path, RelativePath: path.Join(plan.Root, f.Path), SHA256: f.SHA256, Bytes: f.Bytes, Commit: receipt.Commit, ObjectFormat: receipt.ObjectFormat, RemoteRef: receipt.RemoteRef, RemoteCommit: receipt.RemoteCommit})
		}
		nextFile = m.EndFile
	}
	if first == nil || nextFile != object.TotalFiles {
		return nil, errors.New("team_record_lookup_parts_incomplete")
	}
	recovery, e := recordGitArchiveRecovery(archive)
	if e != nil {
		return nil, e
	}
	if recovery != first.RecoverySHA256 {
		return nil, errors.New("team_record_lookup_recovery_invalid")
	}
	return out, nil
}

func (s TeamProjectObjectRecoveryService) RestoreRecordArchive(ctx context.Context, userID int, projectID, publicationID, objectRef string, maxChunks int) (*TeamProjectBlobReceipt, error) {
	return s.restoreArchiveSource(ctx, userID, projectID, publicationID, "record-git:"+publicationID, objectRef, maxChunks, s.Archive.ResolveProjectRecordGitObject)
}
