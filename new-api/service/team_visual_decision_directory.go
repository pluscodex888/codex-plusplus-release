package service

import (
	"context"
	"errors"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

const teamVisualDecisionDirectoryPageSize = 20

// ListDecisions is a project-owned recovery read. It deliberately does not
// require the historical run, device, gallery, or execution grant to be active.
func (s TeamVisualConfirmationService) ListDecisions(ctx context.Context, owner TeamOwner, projectID, afterDecisionID string) (*dto.TeamVisualDecisionDirectory, error) {
	if err := teamVisualDecisionDB(s.DB, owner); err != nil {
		return nil, err
	}
	if !teamDocumentRegistryControlID(projectID) || (afterDecisionID != "" && !teamDocumentRegistryControlID(afterDecisionID)) {
		return nil, teamProtocolError("team_visual_decision_directory_invalid", 400, "visual decision directory requires a project and optional decision cursor")
	}
	db := s.DB.WithContext(ctx)
	ownerKey := teamScopeKey(owner.UserID, owner.AnswerUserID)
	var project model.TeamProject
	// Even an empty first page must prove the project belongs to this owner.
	if err := db.Select("id").Where("id = ? AND owner_key = ? AND user_id = ? AND answer_user_id = ?", projectID, ownerKey, owner.UserID, owner.AnswerUserID).Take(&project).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, teamProtocolError("team_project_not_found", 404, "team project was not found")
		}
		return nil, err
	}
	query := func() *gorm.DB {
		// Never load request/event/source JSON, user text, keys, or state grants
		// into this bounded directory. All owner components remain SQL filters.
		return db.Model(&model.TeamVisualDecisionRecord{}).
			Select("id", "scope_id", "candidate_id", "version", "decision", "created_at_ms").
			Where("owner_key = ? AND user_id = ? AND answer_user_id = ? AND project_id = ?", ownerKey, owner.UserID, owner.AnswerUserID, projectID)
	}
	page := query()
	if afterDecisionID != "" {
		var cursor model.TeamVisualDecisionRecord
		if err := query().Where("id = ?", afterDecisionID).Take(&cursor).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, teamVisualDecisionNotFound()
			}
			return nil, err
		}
		if err := validateTeamVisualDecisionSummary(cursor); err != nil {
			return nil, err
		}
		page = page.Where("created_at_ms < ? OR (created_at_ms = ? AND id < ?)", cursor.CreatedAtMs, cursor.CreatedAtMs, cursor.ID)
	}
	var rows []model.TeamVisualDecisionRecord
	if err := page.Order("created_at_ms DESC").Order("id DESC").Limit(teamVisualDecisionDirectoryPageSize + 1).Find(&rows).Error; err != nil {
		return nil, err
	}
	out := &dto.TeamVisualDecisionDirectory{Schema: dto.TeamVisualDecisionDirectorySchema, ProjectID: projectID, Decisions: []dto.TeamVisualDecisionDirectoryEntry{}}
	for i, row := range rows {
		if err := validateTeamVisualDecisionSummary(row); err != nil {
			return nil, err
		}
		if i == teamVisualDecisionDirectoryPageSize {
			out.NextDecisionID = rows[i-1].ID
			break
		}
		out.Decisions = append(out.Decisions, dto.TeamVisualDecisionDirectoryEntry{DecisionID: row.ID, ScopeID: row.ScopeID, CandidateID: row.CandidateID, RecordedVersion: row.Version, Decision: row.Decision, CreatedAtMs: row.CreatedAtMs})
	}
	return out, nil
}

func validateTeamVisualDecisionSummary(row model.TeamVisualDecisionRecord) error {
	if !teamDocumentRegistryControlID(row.ID) || !teamDocumentRegistryControlID(row.ScopeID) || !teamDocumentRegistryControlID(row.CandidateID) || row.Version < 1 || row.Version > teamVisualSafeInteger || row.CreatedAtMs < 1 || row.CreatedAtMs > teamVisualSafeInteger || (row.Decision != "approve" && row.Decision != "reject" && row.Decision != "revoke") {
		return teamProtocolError("team_storage_unavailable", 503, "visual decision history is temporarily unavailable")
	}
	return nil
}
