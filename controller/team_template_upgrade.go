package controller

import (
	"errors"
	"net/http"

	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

type upgradeTeamTemplateRequest struct {
	ExpectedTemplateRevision        *int64 `json:"expected_template_revision"`
	ExpectedExecutionConfigRevision *int64 `json:"expected_execution_config_revision"`
	ExpectedCatalogRevision         *int64 `json:"expected_catalog_revision"`
	TargetTemplateRevision          *int64 `json:"target_template_revision"`
}

func UpgradeUserTeamTemplate(c *gin.Context) {
	teamID, ok := parseTeamID(c)
	if !ok {
		return
	}
	var request upgradeTeamTemplateRequest
	if !decodeTeamRequest(c, &request) {
		return
	}
	if request.ExpectedTemplateRevision == nil || request.ExpectedExecutionConfigRevision == nil || request.ExpectedCatalogRevision == nil || request.TargetTemplateRevision == nil || *request.ExpectedTemplateRevision < 0 || *request.ExpectedExecutionConfigRevision < 0 || *request.ExpectedCatalogRevision < 0 || *request.TargetTemplateRevision <= 0 {
		teamFailure(c, http.StatusBadRequest, "all four template upgrade revisions are required and must be valid")
		return
	}
	team, roles, err := teamService.UpgradeTemplate(c.Request.Context(), teamID, c.GetInt("id"), model.TeamTemplateUpgrade{ExpectedTemplateRevision: *request.ExpectedTemplateRevision, ExpectedExecutionConfigRevision: *request.ExpectedExecutionConfigRevision, ExpectedCatalogRevision: *request.ExpectedCatalogRevision, TargetTemplateRevision: *request.TargetTemplateRevision})
	if errors.Is(err, model.ErrTeamTemplateUpgradeUnsupported) {
		teamFailure(c, http.StatusBadRequest, err.Error())
		return
	}
	if err != nil {
		teamError(c, err)
		return
	}
	teamOK(c, renderTeam(*team, roles))
}
