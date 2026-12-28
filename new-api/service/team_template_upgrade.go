package service

import (
	"context"

	"github.com/QuantumNous/new-api/model"
)

func (TeamService) UpgradeTemplate(ctx context.Context, teamID int64, userID int, request model.TeamTemplateUpgrade) (*model.Team, []model.TeamRole, error) {
	return model.UpgradeTeamTemplate(ctx, teamID, userID, request)
}
