package service

import (
	"context"
	"errors"
	"strconv"

	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type TeamProjectWorkspaceInput struct {
	ClientInstanceID string `json:"client_instance_id"`
	WorkspaceID      string `json:"workspace_id"`
	ProjectKey       string `json:"project_key"`
	ConfirmBinding   bool   `json:"confirm_binding"`
}

type TeamProjectWorkspaceResult struct {
	ProjectID  string `json:"project_id"`
	TeamID     string `json:"team_id"`
	ProjectKey string `json:"project_key"`
}

// BindWorkspace connects an explicitly selected dashboard project to the
// existing physical-source contract. It never adopts a second project or
// changes Submit's authentication, context CAS, history or execution rules.
func (s TeamContextService) BindWorkspace(ctx context.Context, owner TeamOwner, projectID string, input TeamProjectWorkspaceInput) (*TeamProjectWorkspaceResult, error) {
	if owner.UserID <= 0 || owner.AnswerUserID == "" {
		return nil, teamProtocolError("team_auth_required", 401, "authenticated owner is required")
	}
	if !validTeamIdentifier(projectID) || !validTeamIdentifier(input.ClientInstanceID) || !validTeamIdentifier(input.WorkspaceID) || !validTeamIdentifier(input.ProjectKey) || !input.ConfirmBinding {
		return nil, teamProtocolError("team_workspace_binding_invalid", 400, "select a project and explicitly confirm the physical workspace binding")
	}
	ownerKey := teamScopeKey(owner.UserID, owner.AnswerUserID)
	var result TeamProjectWorkspaceResult
	var attemptedSource string
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var project model.TeamProject
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ? AND user_id = ?", projectID, ownerKey, owner.UserID).First(&project).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return teamProtocolError("team_project_not_found", 404, "team project was not found")
		}
		if err != nil {
			return err
		}
		var team model.Team
		if err := tx.Where("id = ? AND user_id = ?", project.TeamID, owner.UserID).First(&team).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return teamProtocolError("team_not_found", 404, "team was not found")
			}
			return err
		}
		physicalSource := teamScopeKey(ownerKey, project.TeamID, input.ClientInstanceID, input.WorkspaceID, input.ProjectKey)
		registration := project.RegistrationKey
		if registration == "" && project.DisplayName != "" {
			// Compatibility for dashboard projects created before this column.
			registration = teamScopeKey("dashboard-registration/v1", ownerKey, project.DisplayName)
			if project.SourceKey != registration {
				registration = ""
			}
		}
		if registration == "" {
			return teamProtocolError("team_workspace_binding_invalid", 409, "only an explicitly registered dashboard project can be connected")
		}
		result = TeamProjectWorkspaceResult{ProjectID: project.ID, TeamID: strconv.FormatInt(project.TeamID, 10), ProjectKey: input.ProjectKey}
		if project.SourceKey == physicalSource && project.ProjectKey == input.ProjectKey {
			return nil // Lost reply and later session retries preserve identity.
		}
		if project.SourceKey != registration {
			return teamProtocolError("team_workspace_mismatch", 409, "project is already bound to another physical workspace")
		}
		if project.ActiveRunID != "" {
			return teamProtocolError("team_workspace_mismatch", 409, "an active project cannot change its workspace identity")
		}
		var occupied int64
		if err := tx.Model(&model.TeamProject{}).Where("source_key = ? AND id <> ?", physicalSource, project.ID).Count(&occupied).Error; err != nil {
			return err
		}
		if occupied != 0 {
			return teamProtocolError("team_workspace_already_adopted", 409, "this physical workspace already belongs to another project")
		}
		attemptedSource = physicalSource
		update := tx.Model(&model.TeamProject{}).Where("id = ? AND owner_key = ? AND source_key = ?", project.ID, ownerKey, registration).Updates(map[string]any{
			"registration_key": registration, "source_key": physicalSource, "project_key": input.ProjectKey, "version": gorm.Expr("version + 1"),
		})
		if update.Error != nil {
			return update.Error
		}
		if update.RowsAffected != 1 {
			return teamProtocolError("team_workspace_mismatch", 409, "workspace binding changed; read the selected project before retrying")
		}
		return nil
	})
	if err != nil {
		// Another project/adoption can win the unique source between the read
		// and write. Reconcile after rollback (including PostgreSQL's aborted
		// transaction) instead of exposing a dialect-specific storage failure.
		if attemptedSource != "" {
			var occupied int64
			if lookup := s.DB.WithContext(ctx).Model(&model.TeamProject{}).Where("source_key = ? AND id <> ?", attemptedSource, projectID).Count(&occupied).Error; lookup == nil && occupied > 0 {
				return nil, teamProtocolError("team_workspace_already_adopted", 409, "this physical workspace already belongs to another project")
			}
		}
		return nil, err
	}
	return &result, nil
}
