package service

import (
	"context"
	"errors"
	"fmt"

	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

type teamDashboardGitEvidence struct {
	Commit, RemoteRef, Path, SHA256, ReceiptRef string
	VerifiedAt                                  int64
}

// Resolve one persisted page, without downloading or preparing anything. A
// complete publication does not by itself prove an individual object's receipt.
func (s TeamDashboardService) capturedEvidenceGit(ctx context.Context, p model.TeamProject, cut model.TeamProjectFactCapture, index model.TeamProjectExecutionIndex, page TeamCapturedExecutionPage, pageNo int64) (map[string]teamDashboardGitEvidence, []string, error) {
	out := map[string]teamDashboardGitEvidence{}
	binding, err := teamFactCurrentBinding(ctx, s.DB, p, nil)
	if err != nil {
		return nil, nil, err
	}
	var head model.TeamProjectExecutionGit
	err = recordGitQuery(s.DB.WithContext(ctx), p, binding, cut.ID).First(&head).Error
	if errors.Is(err, gorm.ErrRecordNotFound) || err == nil && head.State != "verified" {
		return out, []string{"execution_git_publication_pending"}, nil
	}
	if err != nil {
		return nil, nil, err
	}
	var registry TeamProjectRepositoryRegistry
	if s.RepositoryRegistry != nil {
		registry = *s.RepositoryRegistry
	} else {
		registry, err = LoadTeamProjectRepositoryRegistry()
		if err != nil {
			return out, []string{"execution_git_registry_unavailable"}, nil
		}
	}
	archive := TeamProjectArchiveService{DB: s.DB, Registry: registry}
	if _, _, err = archive.executionGitScope(ctx, s.DB, head); err != nil {
		return nil, nil, err
	}
	if err = archive.executionGitHeadCheck(ctx, head, index, binding); err != nil {
		return nil, nil, err
	}
	var prepared model.TeamProjectExecutionArchivePage
	err = s.DB.WithContext(ctx).First(&prepared, "source_key = ?", teamScopeKey(teamExecutionArchiveSchema, p.OwnerKey, p.ID, cut.ID, pageNo, binding.ID, binding.Revision)).Error
	if err != nil {
		return nil, nil, err
	}
	if prepared.OwnerKey != p.OwnerKey || prepared.ProjectID != p.ID || prepared.BindingID != binding.ID || prepared.BindingRevision != binding.Revision || prepared.PageNo != pageNo || prepared.State != "prepared" || prepared.NextOrdinal != prepared.DescriptorCount {
		return nil, nil, errors.New("team_dashboard_git_preparation_invalid")
	}
	source, err := loadExecutionIndexPage(ctx, s.DB, cut.ID, pageNo)
	if err != nil {
		return nil, nil, err
	}
	items, err := executionArchiveItems(prepared, page, source.PayloadSHA256, source.PageRoot)
	if err != nil {
		return nil, nil, err
	}
	for ordinal, item := range items {
		// The transport ordinal counts present objects, whereas descriptor ordinal
		// also counts missing originals. They must not be interchanged.
		var step model.TeamProjectExecutionGitStep
		err = s.DB.WithContext(ctx).First(&step, "scope_id = ? AND page_no = ? AND ordinal = ? AND kind = ?", head.ID, pageNo, ordinal, "object").Error
		if err != nil {
			return nil, nil, err
		}
		if step.HeadID != head.ID || step.ObjectRef != item.Archive.ObjectRef {
			return nil, nil, errors.New("team_dashboard_git_evidence_binding_invalid")
		}
		location, e := archive.ResolveExecutionGitObject(ctx, p.UserID, p.ID, head.ID, item.Archive.ObjectRef)
		if e != nil {
			return nil, nil, e
		}
		if len(location.Files) != len(item.Archive.Files) {
			return nil, nil, errors.New("team_dashboard_git_cipher_receipt_invalid")
		}
		found := false
		for _, expected := range item.Archive.Files {
			matched := false
			for _, actual := range location.Files {
				if expected.Path != actual.FileName {
					continue
				}
				if expected.SHA256 != actual.SHA256 || expected.Bytes != actual.Bytes {
					return nil, nil, errors.New("team_dashboard_git_cipher_receipt_invalid")
				}
				matched = true
				if expected.Path == "manifest.bin" {
					found = true
					out[item.EvidenceID] = teamDashboardGitEvidence{Commit: actual.Commit, RemoteRef: actual.RemoteRef, Path: actual.RelativePath, SHA256: actual.SHA256, VerifiedAt: head.VerifiedAt, ReceiptRef: fmt.Sprintf("execution-git:%s:%d", head.ID, step.Sequence)}
				}
			}
			if !matched {
				return nil, nil, errors.New("team_dashboard_git_cipher_receipt_invalid")
			}
		}
		if !found {
			return nil, nil, errors.New("team_dashboard_git_cipher_manifest_missing")
		}
	}
	return out, []string{}, nil
}
