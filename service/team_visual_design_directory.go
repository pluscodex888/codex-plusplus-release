package service

import (
	"context"
	"errors"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

const teamVisualCandidatePageSize = 20

func teamVisualDirectoryInvalid() error {
	return teamProtocolError("team_visual_design_directory_invalid", 400, "visual design directory accepts only an optional candidate cursor")
}

// List discovers existing proposals in the requested run's owned project and
// physical workspace epoch. Neither current execution nor active grants are
// required. Image provenance and full manifests remain separate exact reads.
func (s TeamVisualDesignCandidateService) List(ctx context.Context, owner TeamOwner, runID, afterCandidateID string) (*dto.TeamVisualDesignCandidateDirectory, error) {
	if owner.UserID <= 0 || owner.AnswerUserID == "" {
		return nil, teamProtocolError("team_auth_required", 401, "authenticated owner is required")
	}
	if !teamDocumentRegistryControlID(runID) {
		return nil, teamVisualCandidateNotFound()
	}
	if afterCandidateID != "" && !teamDocumentRegistryControlID(afterCandidateID) {
		return nil, teamVisualDirectoryInvalid()
	}
	var result *dto.TeamVisualDesignCandidateDirectory
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		reader := TeamVisualDesignCandidateService{DB: tx}
		display, err := reader.readOwnedRun(tx, owner, runID)
		if err != nil {
			return err
		}
		if err = validateTeamVisualDirectoryBinding(tx, *display); err != nil {
			return err
		}
		query := func() *gorm.DB {
			// LEFT JOIN keeps missing/conflicting authority visible as an error,
			// rather than silently omitting an otherwise scoped candidate. A real
			// different workspace is filtered before the bounded page is read.
			return tx.Model(&model.TeamVisualDesignCandidate{}).Table("team_visual_design_candidates AS candidate").
				Select("candidate.*").
				Joins("LEFT JOIN team_runs AS source_run ON source_run.id = candidate.run_id").
				Joins("LEFT JOIN team_workspace_bindings AS source_binding ON source_binding.id = candidate.binding_id").
				Where("candidate.owner_key = ? AND candidate.project_id = ? AND candidate.team_id = ?", display.OwnerKey, display.ProjectID, display.TeamID).
				Where("(source_run.workspace_id = ? AND source_run.workspace_epoch = ?) OR (source_binding.workspace_id = ? AND source_binding.workspace_epoch = ?) OR source_run.id IS NULL OR source_binding.id IS NULL OR source_run.binding_id <> candidate.binding_id OR source_run.workspace_id <> source_binding.workspace_id OR source_run.workspace_epoch <> source_binding.workspace_epoch", display.WorkspaceID, display.WorkspaceEpoch, display.WorkspaceID, display.WorkspaceEpoch)
		}
		var cursor model.TeamVisualDesignCandidate
		if afterCandidateID != "" {
			if err = query().Where("candidate.id = ?", afterCandidateID).Take(&cursor).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return teamVisualCandidateNotFound()
				}
				return err
			}
			if _, err = teamVisualDirectoryEntry(tx, *display, cursor); err != nil {
				return err
			}
		}
		page := query().Order("candidate.created_at DESC, candidate.id DESC").Limit(teamVisualCandidatePageSize + 1)
		if afterCandidateID != "" {
			page = page.Where("candidate.created_at < ? OR (candidate.created_at = ? AND candidate.id < ?)", cursor.CreatedAt, cursor.CreatedAt, cursor.ID)
		}
		var rows []model.TeamVisualDesignCandidate
		if err = page.Find(&rows).Error; err != nil {
			return err
		}
		view := &dto.TeamVisualDesignCandidateDirectory{Candidates: make([]dto.TeamVisualDesignCandidateEntry, 0, teamVisualCandidatePageSize)}
		for i, row := range rows {
			entry, err := teamVisualDirectoryEntry(tx, *display, row)
			if err != nil {
				return err // No partial page, silent omission, or scan to fill holes.
			}
			if i < teamVisualCandidatePageSize {
				view.Candidates = append(view.Candidates, *entry)
			} else {
				view.NextCandidateID = rows[teamVisualCandidatePageSize-1].ID
			}
		}
		result = view
		return nil
	})
	return result, err
}

func validateTeamVisualDirectoryBinding(db *gorm.DB, run model.TeamRun) error {
	var binding model.TeamWorkspaceBinding
	if err := db.Where("id = ?", run.BindingID).First(&binding).Error; err != nil {
		return teamVisualSourceReadError(err)
	}
	if binding.OwnerKey != run.OwnerKey || binding.UserID != run.UserID || binding.AnswerUserID != run.AnswerUserID || binding.TeamID != run.TeamID || binding.ProjectID != run.ProjectID || binding.SessionID != run.SessionID || binding.ClientInstanceID != run.ClientInstanceID || binding.WorkspaceID != run.WorkspaceID || binding.WorkspaceEpoch != run.WorkspaceEpoch {
		return teamVisualSourceUnavailable()
	}
	return nil
}

func teamVisualDirectoryEntry(db *gorm.DB, display model.TeamRun, row model.TeamVisualDesignCandidate) (*dto.TeamVisualDesignCandidateEntry, error) {
	var source model.TeamRun
	if err := db.Where("id = ?", row.RunID).First(&source).Error; err != nil {
		return nil, teamVisualSourceReadError(err)
	}
	if source.OwnerKey != display.OwnerKey || source.UserID != display.UserID || source.AnswerUserID != display.AnswerUserID || source.TeamID != display.TeamID || source.ProjectID != display.ProjectID || source.WorkspaceID != display.WorkspaceID || source.WorkspaceEpoch != display.WorkspaceEpoch {
		return nil, teamVisualSourceUnavailable()
	}
	if err := validateTeamVisualDirectoryBinding(db, source); err != nil {
		return nil, err
	}
	view, err := teamVisualCandidateView(row, source)
	if err != nil {
		return nil, err
	}
	var receipt model.TeamContextReceipt
	if err = db.Where("id = ?", row.InputSnapshotID).First(&receipt).Error; err != nil {
		return nil, teamVisualSourceReadError(err)
	}
	var envelope dto.TeamContextEnvelope
	if receipt.OwnerKey != source.OwnerKey || receipt.UserID != source.UserID || receipt.AnswerUserID != source.AnswerUserID || receipt.TeamID != source.TeamID || receipt.ProjectID != source.ProjectID || receipt.BindingID != source.BindingID || receipt.SessionID != source.SessionID || receipt.WorkspaceEpoch != source.WorkspaceEpoch || receipt.Digest != row.ContextDigest || verifyTeamContextMirror(receipt) != nil || common.DecodeJsonStrict([]byte(receipt.EnvelopeJSON), &envelope) != nil || envelope.ProjectID != source.ProjectID || envelope.TeamID != strconv.FormatInt(source.TeamID, 10) || envelope.SessionID != source.SessionID || envelope.ClientInstanceID != source.ClientInstanceID || envelope.WorkspaceID != source.WorkspaceID || envelope.WorkspaceEpoch != source.WorkspaceEpoch {
		return nil, teamVisualSourceUnavailable()
	}
	anchor, err := teamGoalAnchorDigest(envelope)
	if err != nil || anchor != row.GoalAnchorDigest || !teamDocumentRegistryControlID(row.ID) || row.CreatedAt <= 0 || row.CreatedAt > teamVisualSafeInteger {
		return nil, teamVisualSourceUnavailable()
	}
	return &dto.TeamVisualDesignCandidateEntry{CandidateID: view.CandidateID, BaselineID: view.BaselineID, Revision: view.Revision, CreatedAt: view.CreatedAt, RawSHA256: view.RawSHA256, Digest: view.Digest, Source: dto.TeamVisualDesignCandidateSource{RunID: source.ID, ProjectID: source.ProjectID, SessionID: source.SessionID, TeamID: strconv.FormatInt(source.TeamID, 10), ConfigSnapshotDigest: source.ConfigSnapshotDigest, ClientInstanceID: source.ClientInstanceID, WorkspaceID: source.WorkspaceID, WorkspaceEpoch: source.WorkspaceEpoch, InputSnapshotID: row.InputSnapshotID, GoalAnchorDigest: row.GoalAnchorDigest}}, nil
}
