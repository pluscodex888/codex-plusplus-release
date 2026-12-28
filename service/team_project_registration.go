package service

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type TeamProjectRegistrationInput struct {
	DisplayName                    string `json:"display_name"`
	TemplateKey                    string `json:"template_key"`
	RepositoryID                   string `json:"repository_id"`
	ConfirmRepositoryAuthorization bool   `json:"confirm_repository_authorization"`
}

type TeamProjectRegistrationResult struct {
	ProjectID string `json:"project_id"`
	TeamID    int64  `json:"team_id"`
	Created   bool   `json:"created"`
}

// Register is account-owned metadata onboarding. It never creates a Run,
// requests a model, changes execution gates, or imports another user's history.
func (s TeamProjectRepositoryService) Register(ctx context.Context, userID int, input TeamProjectRegistrationInput) (*TeamProjectRegistrationResult, error) {
	input.DisplayName = strings.TrimSpace(input.DisplayName)
	if input.DisplayName == "" || !utf8.ValidString(input.DisplayName) || len(input.DisplayName) > 256 || strings.ContainsAny(input.DisplayName, "\x00\r\n") || !validTeamIdentifier(input.TemplateKey) {
		return nil, teamProtocolError("team_project_registration_invalid", 400, "a project name and team template are required")
	}
	if _, ok := s.Registry.ForUser(userID, input.RepositoryID); !ok || !input.ConfirmRepositoryAuthorization {
		return nil, teamProtocolError("team_repository_authorization_required", 403, "select an available private repository and explicitly authorize it")
	}
	if s.DB == nil || userID <= 0 {
		return nil, model.ErrTeamNotFound
	}
	result := &TeamProjectRegistrationResult{}
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var user model.User
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id", "identity_provider", "external_user_id").Where("id = ?", userID).First(&user).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return model.ErrTeamNotFound
			}
			return err
		}
		answerID := ""
		if user.IdentityProvider != nil && *user.IdentityProvider == model.AnswerIdentityProvider && user.ExternalUserID != nil {
			answerID = strings.TrimSpace(*user.ExternalUserID)
		}
		owner := teamScopeKey(userID, answerID)
		// A repeated name within this account is the same registration, including
		// after a lost HTTP reply or browser reload. Configuration edits use their
		// existing revision-checked endpoints, never an implicit re-registration.
		source := teamScopeKey("dashboard-registration/v1", owner, input.DisplayName)
		var project model.TeamProject
		err := tx.Where("(source_key = ? OR registration_key = ?) AND owner_key = ?", source, source, owner).First(&project).Error
		if err == nil {
			var team model.Team
			if err := tx.Where("id = ? AND user_id = ?", project.TeamID, userID).First(&team).Error; err != nil {
				return err
			}
			var binding model.TeamProjectRepositoryBinding
			if err := tx.Where("id = ? AND owner_key = ? AND project_id = ?", project.RepositoryBindingID, owner, project.ID).First(&binding).Error; err != nil {
				return err
			}
			if team.TemplateKey != input.TemplateKey || binding.RepositoryID != input.RepositoryID || binding.State == "revoked" {
				return teamProtocolError("team_project_registration_conflict", 409, "project already registered; use its settings to change configuration")
			}
			result.ProjectID, result.TeamID = project.ID, project.TeamID
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		team, err := model.TeamForProjectRegistrationTx(tx, userID, input.TemplateKey)
		if err != nil {
			return err
		}
		now := time.Now().Unix()
		if s.Now != nil {
			now = s.Now().Unix()
		}
		project = model.TeamProject{ID: common.GetUUID(), OwnerKey: owner, SourceKey: source, RegistrationKey: source, UserID: userID, AnswerUserID: answerID, TeamID: team.ID, ProjectKey: "dashboard-" + source[:32], DisplayName: input.DisplayName, CreatedAt: now, Version: 1}
		if err := tx.Create(&project).Error; err != nil {
			return err
		}
		binder := s
		binder.DB = tx
		if _, err := binder.Bind(ctx, userID, project.ID, TeamProjectRepositoryInput{RepositoryID: input.RepositoryID, ConfirmRepositoryAuthorization: true, AIEnabled: true}); err != nil {
			return err
		}
		result.ProjectID, result.TeamID, result.Created = project.ID, team.ID, true
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}
