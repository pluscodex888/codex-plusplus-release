package controller

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

func appendTeamCatalogModels(c *gin.Context, models []dto.OpenAIModels) ([]dto.OpenAIModels, error) {
	if !common.GetEnvOrDefaultBool("TEAM_CATALOG_ENABLED", false) || c.GetHeader("X-AiOpenTool-Team-Protocol") != "team-context/v1" || c.GetInt("id") <= 0 {
		return models, nil
	}
	entries, err := teamService.ListCatalog(c.Request.Context(), c.GetInt("id"))
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		models = append(models, dto.OpenAIModels{
			Id: entry.ID, Object: "model", OwnedBy: "team", Name: entry.Name, Kind: "team",
			Description: entry.Description,
			// Team execution is Responses-only. Advertising the endpoint keeps
			// capable clients from filtering a valid team model as unsupported;
			// ExecutionEnabled remains false until the production gate is opened.
			SupportedEndpointTypes: []constant.EndpointType{constant.EndpointTypeOpenAIResponse},
			Team:                   &dto.TeamModelMetadata{Protocol: "team-context/v1", TemplateKey: entry.TemplateKey, TemplateRevision: entry.TemplateRevision, ExecutionConfigRevision: entry.ExecutionConfigRevision, CatalogRevision: entry.CatalogRevision, CatalogDigest: entry.Digest, SnapshotID: entry.SnapshotID, SnapshotDigest: entry.SnapshotDigest, ExecutionEnabled: false, Roles: teamCatalogRoles(entry.Roles)},
		})
	}
	return models, nil
}

func teamCatalogRoles(roles []model.TeamCatalogRole) []dto.TeamModelRoleMetadata {
	result := make([]dto.TeamModelRoleMetadata, 0, len(roles))
	for _, role := range roles {
		result = append(result, dto.TeamModelRoleMetadata{RoleKey: role.RoleKey, DefaultName: role.DefaultName, RoleNameOverride: role.RoleNameOverride, DisplayName: role.DisplayName})
	}
	return result
}
