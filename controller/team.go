package controller

import (
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

const teamRequestBodyLimit = 16 << 10

var teamService service.TeamService

type teamTemplateResponse struct {
	ID              int64              `json:"id"`
	TemplateKey     string             `json:"template_key"`
	Name            string             `json:"name"`
	Description     string             `json:"description"`
	Enabled         bool               `json:"enabled"`
	Revision        int64              `json:"revision"`
	ContractVersion string             `json:"contract_version"`
	Roles           []teamTemplateRole `json:"roles"`
}

type teamTemplateRole struct {
	ContractVersion        string `json:"contract_version"`
	ID                     int64  `json:"id"`
	RoleKey                string `json:"role_key"`
	Name                   string `json:"name"`
	Description            string `json:"description"`
	DefaultModel           string `json:"default_model"`
	DefaultReasoningEffort string `json:"default_reasoning_effort"`
	BaseRole               bool   `json:"base_role"`
	ModelChangeable        bool   `json:"model_changeable"`
	SortOrder              int    `json:"sort_order"`
	ActivationMode         string `json:"activation_mode"`
}

type teamResponse struct {
	ID                      int64      `json:"id"`
	TemplateID              int64      `json:"template_id"`
	TemplateKey             string     `json:"template_key"`
	Name                    string     `json:"name"`
	Description             string     `json:"description"`
	DefaultName             string     `json:"default_name"`
	TemplateRevision        int64      `json:"template_revision"`
	ExecutionConfigRevision int64      `json:"execution_config_revision"`
	CatalogRevision         int64      `json:"catalog_revision"`
	Roles                   []teamRole `json:"roles"`
}

type teamRole struct {
	ContractVersion        string `json:"contract_version"`
	ID                     int64  `json:"id"`
	RoleKey                string `json:"role_key"`
	Name                   string `json:"name"`
	Description            string `json:"description"`
	DefaultModel           string `json:"default_model"`
	DefaultReasoningEffort string `json:"default_reasoning_effort"`
	ModelOverride          string `json:"model_override,omitempty"`
	EffectiveModel         string `json:"effective_model"`
	BaseRole               bool   `json:"base_role"`
	ModelChangeable        bool   `json:"model_changeable"`
	SortOrder              int    `json:"sort_order"`
	RoleNameOverride       string `json:"role_name_override,omitempty"`
	DisplayName            string `json:"display_name"`
	ActivationMode         string `json:"activation_mode"`
}

type createTeamRequest struct {
	TemplateKey string `json:"template_key"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

type updateTeamRequest struct {
	Name                    *string `json:"name"`
	Description             *string `json:"description"`
	ExpectedCatalogRevision *int64  `json:"expected_catalog_revision"`
}

type updateTeamRoleModelRequest struct {
	Model                     string `json:"model"`
	ExpectedExecutionRevision *int64 `json:"expected_execution_config_revision"`
}

func ListTeamTemplates(c *gin.Context) {
	templates, roles, err := teamService.ListTemplates(c.Request.Context())
	if err != nil {
		teamError(c, err)
		return
	}
	result := make([]teamTemplateResponse, 0, len(templates))
	for _, template := range templates {
		result = append(result, renderTeamTemplate(template, roles[template.ID]))
	}
	teamOK(c, result)
}

func GetTeamTemplate(c *gin.Context) {
	template, roles, err := teamService.GetTemplate(c.Request.Context(), strings.TrimSpace(c.Param("template_key")))
	if err != nil {
		teamError(c, err)
		return
	}
	teamOK(c, renderTeamTemplate(*template, roles))
}

func ListUserTeams(c *gin.Context) {
	teams, roles, err := teamService.ListTeams(c.Request.Context(), c.GetInt("id"))
	if err != nil {
		teamError(c, err)
		return
	}
	result := make([]teamResponse, 0, len(teams))
	for _, team := range teams {
		result = append(result, renderTeam(team, roles[team.ID]))
	}
	teamOK(c, result)
}

func GetUserTeam(c *gin.Context) {
	teamID, ok := parseTeamID(c)
	if !ok {
		return
	}
	team, roles, err := teamService.GetTeam(c.Request.Context(), teamID, c.GetInt("id"))
	if err != nil {
		teamError(c, err)
		return
	}
	teamOK(c, renderTeam(*team, roles))
}

func CreateUserTeam(c *gin.Context) {
	var request createTeamRequest
	if !decodeTeamRequest(c, &request) {
		return
	}
	if strings.TrimSpace(request.TemplateKey) == "" {
		teamFailure(c, http.StatusBadRequest, "template_key is required")
		return
	}
	team, roles, err := teamService.CreateTeam(c.Request.Context(), c.GetInt("id"), request.TemplateKey, request.Name, request.Description)
	if err != nil {
		teamError(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"success": true, "message": "", "data": renderTeam(*team, roles)})
}

func UpdateUserTeam(c *gin.Context) {
	teamID, ok := parseTeamID(c)
	if !ok {
		return
	}
	var request updateTeamRequest
	if !decodeTeamRequest(c, &request) {
		return
	}
	if request.Name == nil && request.Description == nil {
		teamFailure(c, http.StatusBadRequest, "at least one team field is required")
		return
	}
	team, err := teamService.UpdateTeamWithRevision(c.Request.Context(), teamID, c.GetInt("id"), request.Name, request.Description, request.ExpectedCatalogRevision)
	if err != nil {
		teamError(c, err)
		return
	}
	teamDetail, roles, detailErr := teamService.GetTeam(c.Request.Context(), team.ID, c.GetInt("id"))
	if detailErr != nil {
		teamError(c, detailErr)
		return
	}
	teamOK(c, renderTeam(*teamDetail, roles))
}

func UpdateUserTeamRoleModel(c *gin.Context) {
	teamID, ok := parseTeamID(c)
	if !ok {
		return
	}
	var request updateTeamRoleModelRequest
	if !decodeTeamRequest(c, &request) {
		return
	}
	role, err := teamService.UpdateRoleModelWithRevision(c.Request.Context(), teamID, c.GetInt("id"), strings.TrimSpace(c.Param("role_key")), request.Model, request.ExpectedExecutionRevision)
	if err != nil {
		teamError(c, err)
		return
	}
	teamOK(c, renderTeamRole(*role))
}

func UpdateUserTeamRoleDisplayName(c *gin.Context) {
	teamID, ok := parseTeamID(c)
	if !ok {
		return
	}
	var request struct {
		DisplayName             *string `json:"display_name"`
		ExpectedCatalogRevision *int64  `json:"expected_catalog_revision"`
	}
	if !decodeTeamRequest(c, &request) {
		return
	}
	if request.DisplayName == nil {
		teamFailure(c, http.StatusBadRequest, "display_name is required")
		return
	}
	role, err := teamService.UpdateRoleDisplayNameWithRevision(c.Request.Context(), teamID, c.GetInt("id"), strings.TrimSpace(c.Param("role_key")), *request.DisplayName, request.ExpectedCatalogRevision)
	if err != nil {
		teamError(c, err)
		return
	}
	teamOK(c, renderTeamRole(*role))
}

func GetUserTeamExecutionSnapshot(c *gin.Context) {
	teamID, ok := parseTeamID(c)
	if !ok {
		return
	}
	snapshot, config, err := teamService.GetExecutionSnapshot(c.Request.Context(), teamID, c.GetInt("id"))
	if err != nil {
		teamError(c, err)
		return
	}
	teamOK(c, gin.H{"snapshot_id": snapshot.ID, "execution_config_revision": snapshot.ExecutionConfigRevision, "digest": snapshot.Digest, "configuration": config})
}

func decodeTeamRequest(c *gin.Context, target any) bool {
	body, err := io.ReadAll(io.LimitReader(c.Request.Body, teamRequestBodyLimit+1))
	if err != nil || len(body) == 0 || len(body) > teamRequestBodyLimit || common.DecodeJsonStrict(body, target) != nil {
		teamFailure(c, http.StatusBadRequest, "invalid team request")
		return false
	}
	return true
}

func parseTeamID(c *gin.Context) (int64, bool) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		teamFailure(c, http.StatusBadRequest, "invalid team id")
		return 0, false
	}
	return id, true
}

func renderTeamTemplate(template model.TeamTemplate, roles []model.TeamTemplateRole) teamTemplateResponse {
	result := teamTemplateResponse{ID: template.ID, TemplateKey: template.TemplateKey, Name: template.Name, Description: template.Description, Enabled: template.Enabled, Revision: template.Revision, ContractVersion: template.ContractVersion, Roles: make([]teamTemplateRole, 0, len(roles))}
	for _, role := range roles {
		result.Roles = append(result.Roles, teamTemplateRole{ID: role.ID, RoleKey: role.RoleKey, ContractVersion: model.TeamRoleContractFor(role.RoleKey), Name: role.Name, Description: role.Description, DefaultModel: role.DefaultModel, DefaultReasoningEffort: role.DefaultReasoningEffort, BaseRole: role.BaseRole, ModelChangeable: role.ModelChangeable, SortOrder: role.SortOrder, ActivationMode: model.TeamRoleActivationMode(role.RoleKey)})
	}
	return result
}

func renderTeam(team model.Team, roles []model.TeamRole) teamResponse {
	result := teamResponse{ID: team.ID, TemplateID: team.TemplateID, TemplateKey: team.TemplateKey, Name: team.Name, Description: team.Description, DefaultName: team.DefaultName, TemplateRevision: team.TemplateRevision, ExecutionConfigRevision: team.ExecutionConfigRevision, CatalogRevision: team.CatalogRevision, Roles: make([]teamRole, 0, len(roles))}
	for _, role := range roles {
		result.Roles = append(result.Roles, renderTeamRole(role))
	}
	return result
}

func renderTeamRole(role model.TeamRole) teamRole {
	return teamRole{ID: role.ID, RoleKey: role.RoleKey, ContractVersion: model.TeamRoleContractFor(role.RoleKey), Name: role.Name, Description: role.Description, DefaultModel: role.DefaultModel, DefaultReasoningEffort: role.DefaultReasoningEffort, ModelOverride: role.ModelOverride, EffectiveModel: role.EffectiveModel(), BaseRole: role.BaseRole, ModelChangeable: role.ModelChangeable, SortOrder: role.SortOrder, RoleNameOverride: role.RoleNameOverride, DisplayName: role.DisplayName(), ActivationMode: model.TeamRoleActivationMode(role.RoleKey)}
}

func teamOK(c *gin.Context, data any) {
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "", "data": data})
}

func teamFailure(c *gin.Context, status int, message string) {
	c.JSON(status, gin.H{"success": false, "message": message})
}

func teamError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, model.ErrTeamTemplateNotFound), errors.Is(err, model.ErrTeamNotFound), errors.Is(err, model.ErrTeamRoleNotFound):
		teamFailure(c, http.StatusNotFound, "team resource not found")
	case errors.Is(err, model.ErrTeamAlreadyExists), errors.Is(err, model.ErrTeamRoleModelImmutable):
		teamFailure(c, http.StatusConflict, err.Error())
	case errors.Is(err, model.ErrTeamConfigConflict), errors.Is(err, model.ErrTeamSnapshotNotFound):
		teamFailure(c, http.StatusConflict, err.Error())
	case errors.Is(err, model.ErrTeamInvalidModel), errors.Is(err, model.ErrTeamInvalidName), errors.Is(err, model.ErrTeamInvalidDescription):
		teamFailure(c, http.StatusBadRequest, err.Error())
	default:
		teamFailure(c, http.StatusInternalServerError, "team service unavailable")
	}
}
