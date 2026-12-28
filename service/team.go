package service

import (
	"context"

	"github.com/QuantumNous/new-api/model"
)

// TeamService keeps the HTTP layer independent from the persistence details
// while preserving the ownership checks implemented by the model layer.
type TeamService struct{}

func (TeamService) ListTemplates(ctx context.Context) ([]model.TeamTemplate, map[int64][]model.TeamTemplateRole, error) {
	return model.ListTeamTemplates(ctx)
}

func (TeamService) GetTemplate(ctx context.Context, key string) (*model.TeamTemplate, []model.TeamTemplateRole, error) {
	return model.GetTeamTemplateByKey(ctx, key)
}

func (TeamService) ListTeams(ctx context.Context, userID int) ([]model.Team, map[int64][]model.TeamRole, error) {
	return model.ListTeamsForUser(ctx, userID)
}

func (TeamService) GetTeam(ctx context.Context, teamID int64, userID int) (*model.Team, []model.TeamRole, error) {
	return model.GetTeamByIDForUser(ctx, teamID, userID)
}

func (TeamService) CreateTeam(ctx context.Context, userID int, templateKey, name, description string) (*model.Team, []model.TeamRole, error) {
	return model.CreateTeamForUser(ctx, userID, templateKey, name, description)
}

func (TeamService) UpdateTeam(ctx context.Context, teamID int64, userID int, name, description *string) (*model.Team, error) {
	return model.UpdateTeamIdentity(ctx, teamID, userID, name, description)
}

func (TeamService) UpdateRoleModel(ctx context.Context, teamID int64, userID int, roleKey, modelName string) (*model.TeamRole, error) {
	return model.UpdateTeamRoleModel(ctx, teamID, userID, roleKey, modelName)
}

func (TeamService) UpdateRoleDisplayName(ctx context.Context, teamID int64, userID int, roleKey, displayName string) (*model.TeamRole, error) {
	return model.UpdateTeamRoleDisplayName(ctx, teamID, userID, roleKey, displayName)
}

func (TeamService) GetExecutionSnapshot(ctx context.Context, teamID int64, userID int) (*model.TeamExecutionSnapshot, *model.TeamExecutionConfig, error) {
	return model.GetTeamExecutionSnapshot(ctx, teamID, userID)
}

func (TeamService) ListCatalog(ctx context.Context, userID int) ([]model.TeamCatalogEntry, error) {
	return model.ListTeamCatalog(ctx, userID)
}

func (TeamService) UpdateTeamWithRevision(ctx context.Context, teamID int64, userID int, name, description *string, revision *int64) (*model.Team, error) {
	return model.UpdateTeamIdentityWithRevision(ctx, teamID, userID, name, description, revision)
}

func (TeamService) UpdateRoleModelWithRevision(ctx context.Context, teamID int64, userID int, roleKey, modelName string, revision *int64) (*model.TeamRole, error) {
	return model.UpdateTeamRoleModelWithRevision(ctx, teamID, userID, roleKey, modelName, revision)
}

func (TeamService) UpdateRoleDisplayNameWithRevision(ctx context.Context, teamID int64, userID int, roleKey, displayName string, revision *int64) (*model.TeamRole, error) {
	return model.UpdateTeamRoleDisplayNameWithRevision(ctx, teamID, userID, roleKey, displayName, revision)
}
