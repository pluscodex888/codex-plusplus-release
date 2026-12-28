package controller

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
)

type teamBridgeCapabilities struct {
	Protocol             string                     `json:"protocol"`
	ReadEnabled          bool                       `json:"read_enabled"`
	ExecutionEnabled     bool                       `json:"execution_enabled"`
	ContextExecution     teamBridgeContextExecution `json:"context_execution"`
	OwnerScope           *teamBridgeOwnerScope      `json:"owner_scope,omitempty"`
	DefaultBudget        service.TeamDefaultBudget  `json:"default_budget"`
	HandoffAckRecovery   *teamBridgeRoleLifetime    `json:"handoff_ack_recovery,omitempty"`
	HandoffAckValidation *teamBridgeRoleLifetime    `json:"handoff_ack_validation,omitempty"`
	TaskBudgetRecovery   *teamBridgeRoleLifetime    `json:"task_budget_recovery,omitempty"`
}

type teamBridgeContextExecution struct {
	Protocol     string                  `json:"protocol"`
	Enabled      bool                    `json:"enabled"`
	RoleLifetime *teamBridgeRoleLifetime `json:"role_lifetime,omitempty"`
}

type teamBridgeRoleLifetime struct {
	Schema  string `json:"schema"`
	Enabled bool   `json:"enabled"`
}

type teamBridgeOwnerScope struct {
	AnswerUserID string `json:"answer_user_id"`
	RelayUserID  string `json:"relay_user_id"`
}

type teamBridgeInstances struct {
	Instances []teamResponse         `json:"instances"`
	Templates []teamTemplateResponse `json:"templates"`
}

func GetTeamBridgeCapabilities(c *gin.Context) {
	userID := c.GetInt("id")
	if userID <= 0 {
		teamFailure(c, http.StatusUnauthorized, "authenticated team owner is required")
		return
	}
	capabilities, err := readTeamBridgeCapabilities(userID)
	if err != nil {
		teamFailure(c, http.StatusServiceUnavailable, "team owner is temporarily unavailable")
		return
	}
	teamOK(c, capabilities)
}

func readTeamBridgeCapabilities(userID int) (*teamBridgeCapabilities, error) {
	user, err := model.GetUserCache(userID)
	if err != nil {
		return nil, err
	}
	if user == nil {
		return nil, errors.New("team owner is unavailable")
	}
	executionEnabled := teamContextExecutionAvailable(userID, user)
	capabilities := teamBridgeCapabilities{Protocol: "team-read/v1", ReadEnabled: true, ExecutionEnabled: false, ContextExecution: teamBridgeContextExecution{Protocol: "team-context/v1", Enabled: executionEnabled}, DefaultBudget: service.ReadTeamDefaultBudget()}
	if executionEnabled && service.TeamRoleLifetimeEnabled() {
		capabilities.ContextExecution.RoleLifetime = &teamBridgeRoleLifetime{Schema: service.TeamRoleLifetimeSchema, Enabled: true}
	}
	if executionEnabled && user.AnswerUserID != "" {
		capabilities.TaskBudgetRecovery = &teamBridgeRoleLifetime{Schema: dto.TeamTaskBudgetRecoverySchema, Enabled: true}
	}
	if user.AnswerUserID != "" {
		capabilities.OwnerScope = &teamBridgeOwnerScope{AnswerUserID: user.AnswerUserID, RelayUserID: strconv.Itoa(userID)}
		capabilities.HandoffAckRecovery = &teamBridgeRoleLifetime{Schema: dto.TeamHandoffAckRecoverySchema, Enabled: true}
		capabilities.HandoffAckValidation = &teamBridgeRoleLifetime{Schema: dto.TeamHandoffAckValidationSchema, Enabled: true}
	}
	return &capabilities, nil
}

// ListTeamBridgeInstances projects stored configuration only. It does not seed
// missing teams, add model catalog entries or advertise execution capability.
func ListTeamBridgeInstances(c *gin.Context) {
	// TokenAuthReadOnly writes the token owner's identity to "id". Query, body
	// and compatibility identity headers are never an ownership source here.
	userID := c.GetInt("id")
	if userID <= 0 {
		teamFailure(c, http.StatusUnauthorized, "authenticated team owner is required")
		return
	}
	teams, roles, err := teamService.ListTeams(c.Request.Context(), userID)
	if err != nil {
		teamError(c, err)
		return
	}
	templates, templateRoles, err := teamService.ListTemplates(c.Request.Context())
	if err != nil {
		teamError(c, err)
		return
	}
	result := teamBridgeInstances{
		Instances: make([]teamResponse, 0, len(teams)),
		Templates: make([]teamTemplateResponse, 0, len(templates)),
	}
	for _, team := range teams {
		result.Instances = append(result.Instances, renderTeam(team, roles[team.ID]))
	}
	for _, template := range templates {
		result.Templates = append(result.Templates, renderTeamTemplate(template, templateRoles[template.ID]))
	}
	teamOK(c, result)
}

func GetTeamBridgeInstance(c *gin.Context) {
	if c.GetInt("id") <= 0 {
		teamFailure(c, http.StatusUnauthorized, "authenticated team owner is required")
		return
	}
	GetUserTeam(c)
}
