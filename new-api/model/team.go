package model

import (
	"context"
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	TeamTemplateSmallElite = "small_elite"
	TeamTemplateMedium     = "medium"
	TeamTemplateHeavy      = "heavy"

	TeamRoleAssistant             = "assistant"
	TeamRoleMainProgram           = "main_program"
	TeamRoleArt                   = "art"
	TeamRoleLeadArt               = "lead_art"
	TeamRoleRegressionTesting     = "regression_testing"
	TeamRoleBusinessArchitecture  = "business_architecture"
	TeamRoleTechnicalArchitecture = "technical_architecture"
	TeamRoleTechnicalExpert       = "technical_expert"
)

var (
	ErrTeamTemplateNotFound   = errors.New("team template not found")
	ErrTeamNotFound           = errors.New("team not found")
	ErrTeamRoleNotFound       = errors.New("team role not found")
	ErrTeamAlreadyExists      = errors.New("team already exists")
	ErrTeamRoleModelImmutable = errors.New("base team role model cannot be changed")
	ErrTeamInvalidModel       = errors.New("invalid team role model")
	ErrTeamInvalidName        = errors.New("invalid team name")
	ErrTeamInvalidDescription = errors.New("invalid team description")
)

type TeamTemplate struct {
	ID              int64  `json:"id" gorm:"primaryKey"`
	TemplateKey     string `json:"template_key" gorm:"type:varchar(64);uniqueIndex"`
	Name            string `json:"name" gorm:"type:varchar(128)"`
	Description     string `json:"description" gorm:"type:varchar(1000)"`
	Enabled         bool   `json:"enabled"`
	Revision        int64  `json:"revision" gorm:"bigint;default:0"`
	ContractVersion string `json:"contract_version" gorm:"type:varchar(32)"`
	CreatedAt       int64  `json:"created_at" gorm:"bigint;index"`
	UpdatedAt       int64  `json:"updated_at" gorm:"bigint;index"`
}

type TeamTemplateRole struct {
	ID                     int64  `json:"id" gorm:"primaryKey"`
	TemplateID             int64  `json:"template_id" gorm:"index:idx_team_template_role_key,unique,priority:1"`
	RoleKey                string `json:"role_key" gorm:"type:varchar(64);index:idx_team_template_role_key,unique,priority:2"`
	Name                   string `json:"name" gorm:"type:varchar(128)"`
	Description            string `json:"description" gorm:"type:varchar(1000)"`
	DefaultModel           string `json:"default_model" gorm:"type:varchar(128)"`
	DefaultReasoningEffort string `json:"default_reasoning_effort" gorm:"type:varchar(16)"`
	BaseRole               bool   `json:"base_role"`
	ModelChangeable        bool   `json:"model_changeable"`
	SortOrder              int    `json:"sort_order"`
	CreatedAt              int64  `json:"created_at" gorm:"bigint;index"`
	UpdatedAt              int64  `json:"updated_at" gorm:"bigint;index"`
}

type Team struct {
	ID                      int64  `json:"id" gorm:"primaryKey"`
	UserID                  int    `json:"user_id" gorm:"index:idx_team_user_template,unique,priority:1"`
	TemplateID              int64  `json:"template_id" gorm:"index:idx_team_user_template,unique,priority:2"`
	TemplateKey             string `json:"template_key" gorm:"type:varchar(64);index"`
	Name                    string `json:"name" gorm:"type:varchar(128)"`
	Description             string `json:"description" gorm:"type:varchar(1000)"`
	DefaultName             string `json:"default_name" gorm:"type:varchar(128)"`
	TemplateRevision        int64  `json:"template_revision" gorm:"bigint;default:0"`
	ExecutionConfigRevision int64  `json:"execution_config_revision" gorm:"bigint;default:0"`
	CatalogRevision         int64  `json:"catalog_revision" gorm:"bigint;default:0"`
	CreatedAt               int64  `json:"created_at" gorm:"bigint;index"`
	UpdatedAt               int64  `json:"updated_at" gorm:"bigint;index"`
}

type TeamRole struct {
	ID                     int64  `json:"id" gorm:"primaryKey"`
	TeamID                 int64  `json:"team_id" gorm:"index:idx_team_role_key,unique,priority:1"`
	TemplateRoleID         int64  `json:"template_role_id" gorm:"index"`
	RoleKey                string `json:"role_key" gorm:"type:varchar(64);index:idx_team_role_key,unique,priority:2"`
	Name                   string `json:"name" gorm:"type:varchar(128)"`
	Description            string `json:"description" gorm:"type:varchar(1000)"`
	DefaultModel           string `json:"default_model" gorm:"type:varchar(128)"`
	DefaultReasoningEffort string `json:"default_reasoning_effort" gorm:"type:varchar(16)"`
	ModelOverride          string `json:"model_override,omitempty" gorm:"type:varchar(128)"`
	RoleNameOverride       string `json:"role_name_override,omitempty" gorm:"type:varchar(128)"`
	BaseRole               bool   `json:"base_role"`
	ModelChangeable        bool   `json:"model_changeable"`
	SortOrder              int    `json:"sort_order"`
	CreatedAt              int64  `json:"created_at" gorm:"bigint;index"`
	UpdatedAt              int64  `json:"updated_at" gorm:"bigint;index"`
}

func (role TeamRole) EffectiveModel() string {
	if strings.TrimSpace(role.ModelOverride) != "" {
		return role.ModelOverride
	}
	return role.DefaultModel
}

func (role TeamRole) DisplayName() string {
	if role.RoleNameOverride != "" {
		return role.Name + "·" + role.RoleNameOverride
	}
	return role.Name
}

type teamTemplateDefinition struct {
	Key             string
	Name            string
	Description     string
	Revision        int64
	ContractVersion string
	Roles           []teamRoleDefinition
}

type teamRoleDefinition struct {
	Key                    string
	Name                   string
	Description            string
	DefaultModel           string
	DefaultReasoningEffort string
	BaseRole               bool
	ModelChangeable        bool
	SortOrder              int
}

func builtInTeamTemplateDefinitions() []teamTemplateDefinition {
	definitions := []teamTemplateDefinition{
		{
			Key:         TeamTemplateSmallElite,
			Name:        "小型精英团队",
			Description: "适合小型项目的精干团队，助手负责阶段评估、工作分配和编码替补。",
			Roles: []teamRoleDefinition{
				{Key: TeamRoleAssistant, Name: "助手", Description: "项目阶段评估、工作分配、编码替补。", DefaultModel: "glm-5.3-flash", DefaultReasoningEffort: "high", BaseRole: true, SortOrder: 1},
				{Key: TeamRoleMainProgram, Name: "主程序", Description: "业务代码实现与自测。", DefaultModel: "gpt-6.1-sol", DefaultReasoningEffort: "high", ModelChangeable: true, SortOrder: 2},
				{Key: TeamRoleArt, Name: "美术", Description: "UI 与美术设计、素材制作。", DefaultModel: "gpt-image-1.5", DefaultReasoningEffort: "high", ModelChangeable: true, SortOrder: 3},
				{Key: TeamRoleRegressionTesting, Name: "回归测试", Description: "版本测试与回归测试。", DefaultModel: "glm-5.3-flash", DefaultReasoningEffort: "high", ModelChangeable: true, SortOrder: 4},
			},
		},
		{
			Key:         TeamTemplateMedium,
			Name:        "中型团队",
			Description: "适合中型项目的标准团队，助手统一负责阶段评估、工作分配和编码替补。",
			Roles: []teamRoleDefinition{
				{Key: TeamRoleAssistant, Name: "助手", Description: "项目阶段评估、工作分配、编码替补。", DefaultModel: "glm-5.3-flash", DefaultReasoningEffort: "high", BaseRole: true, SortOrder: 1},
				{Key: TeamRoleMainProgram, Name: "主程序", Description: "业务代码实现与自测。", DefaultModel: "gpt-6-sol", DefaultReasoningEffort: "high", ModelChangeable: true, SortOrder: 2},
				{Key: TeamRoleArt, Name: "美术", Description: "UI 与美术设计、素材制作。", DefaultModel: "gpt-image-2", DefaultReasoningEffort: "high", ModelChangeable: true, SortOrder: 3},
				{Key: TeamRoleRegressionTesting, Name: "回归测试", Description: "版本测试与回归测试。", DefaultModel: "glm-5.3-flash", DefaultReasoningEffort: "high", ModelChangeable: true, SortOrder: 4},
			},
		},
		{
			Key:             TeamTemplateHeavy,
			Name:            "重型团队",
			Description:     "适合复杂项目的完整团队，覆盖业务架构、技术架构、开发、主美、美术和回归测试。",
			Revision:        2,
			ContractVersion: TeamHeavyLeadArtTemplateContract,
			Roles: []teamRoleDefinition{
				{Key: TeamRoleBusinessArchitecture, Name: "业务架构", Description: "帮助用户在业务层梳理并完善业务需求描述文档。", DefaultModel: "gpt-6-astra", DefaultReasoningEffort: "xhigh", ModelChangeable: true, SortOrder: 1},
				{Key: TeamRoleTechnicalArchitecture, Name: "技术架构", Description: "将业务需求转为技术实现设计，规划技术架构，编写接口文档和前后台边界文档。", DefaultModel: "gpt-6-astra", DefaultReasoningEffort: "xhigh", ModelChangeable: true, SortOrder: 2},
				{Key: TeamRoleMainProgram, Name: "主程序", Description: "业务代码实现与自测。", DefaultModel: "gpt-6-sol", DefaultReasoningEffort: "high", ModelChangeable: true, SortOrder: 3},
				{Key: TeamRoleAssistant, Name: "助手", Description: "项目阶段评估、工作分配、编码替补。", DefaultModel: "glm-5.3-flash", DefaultReasoningEffort: "high", BaseRole: true, SortOrder: 4},
				{Key: TeamRoleLeadArt, Name: "主美", Description: "制定视觉规格、细分出图任务，完成切图加工、资源清单、实际自检和开发交接；助手全局协调，测试独立验收。", DefaultModel: "gpt-5.6-sol", DefaultReasoningEffort: "high", ModelChangeable: true, SortOrder: 5},
				{Key: TeamRoleArt, Name: "美术", Description: "UI 与美术设计、素材制作。", DefaultModel: "gpt-image-2", DefaultReasoningEffort: "high", ModelChangeable: true, SortOrder: 6},
				{Key: TeamRoleRegressionTesting, Name: "回归测试", Description: "版本测试与回归测试。", DefaultModel: "glm-5.3-flash", DefaultReasoningEffort: "high", ModelChangeable: true, SortOrder: 7},
			},
		},
	}
	for index := range definitions {
		if definitions[index].Revision == 0 {
			definitions[index].Revision = 1
		}
		if definitions[index].ContractVersion == "" {
			definitions[index].ContractVersion = TeamRoleContractVersion
		}
		definitions[index].Roles = append(definitions[index].Roles, teamRoleDefinition{
			Key: TeamRoleTechnicalExpert, Name: "技术专家", Description: "疑难问题根因诊断、最小实验与限定范围关键修补；仅按升级条件调用，修补须经回归验证。",
			DefaultModel: "gpt-6-astra", DefaultReasoningEffort: "xhigh", ModelChangeable: true, SortOrder: len(definitions[index].Roles) + 1,
		})
	}
	return definitions
}

func (template *TeamTemplate) BeforeCreate(_ *gorm.DB) error {
	if template.Revision == 0 {
		template.Revision = 1
	}
	now := common.GetTimestamp()
	if template.CreatedAt == 0 {
		template.CreatedAt = now
	}
	if template.UpdatedAt == 0 {
		template.UpdatedAt = now
	}
	return nil
}

func (role *TeamTemplateRole) BeforeCreate(_ *gorm.DB) error {
	now := common.GetTimestamp()
	if role.CreatedAt == 0 {
		role.CreatedAt = now
	}
	if role.UpdatedAt == 0 {
		role.UpdatedAt = now
	}
	return nil
}

func (team *Team) BeforeCreate(_ *gorm.DB) error {
	now := common.GetTimestamp()
	if team.CreatedAt == 0 {
		team.CreatedAt = now
	}
	if team.UpdatedAt == 0 {
		team.UpdatedAt = now
	}
	return nil
}

func (role *TeamRole) BeforeCreate(_ *gorm.DB) error {
	now := common.GetTimestamp()
	if role.CreatedAt == 0 {
		role.CreatedAt = now
	}
	if role.UpdatedAt == 0 {
		role.UpdatedAt = now
	}
	return nil
}

func EnsureBuiltInTeamTemplates() error {
	if DB == nil {
		return errors.New("team database is not initialized")
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		if err := ensureBuiltInTeamTemplatesTx(tx); err != nil {
			return err
		}
		var templates []TeamTemplate
		if err := tx.Find(&templates).Error; err != nil {
			return err
		}
		for _, template := range templates {
			var teams []Team
			if err := tx.Where("template_id = ? AND (template_revision <> ? OR execution_config_revision = ?)", template.ID, template.Revision, 0).Find(&teams).Error; err != nil {
				return err
			}
			for _, existing := range teams {
				team, err := lockedTeamForUser(tx, existing.ID, existing.UserID)
				if err != nil {
					return err
				}
				if err := syncTeamTemplateTx(tx, team, template); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

func ensureBuiltInTeamTemplatesTx(tx *gorm.DB) error {
	for _, definition := range builtInTeamTemplateDefinitions() {
		var template TeamTemplate
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("template_key = ?", definition.Key).First(&template).Error
		newTemplate := errors.Is(err, gorm.ErrRecordNotFound)
		if newTemplate {
			template = TeamTemplate{TemplateKey: definition.Key, Name: definition.Name, Description: definition.Description, Enabled: true, Revision: definition.Revision}
			if err := tx.Create(&template).Error; err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
		changed := template.Revision < definition.Revision || template.ContractVersion != definition.ContractVersion || template.Name != definition.Name || template.Description != definition.Description || !template.Enabled
		for _, def := range definition.Roles {
			var role TeamTemplateRole
			err := tx.Where("template_id = ? AND role_key = ?", template.ID, def.Key).First(&role).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				role = TeamTemplateRole{TemplateID: template.ID, RoleKey: def.Key, Name: def.Name, Description: def.Description, DefaultModel: def.DefaultModel, DefaultReasoningEffort: def.DefaultReasoningEffort, BaseRole: def.BaseRole, ModelChangeable: def.ModelChangeable, SortOrder: def.SortOrder}
				if err := tx.Create(&role).Error; err != nil {
					return err
				}
				changed = true
			} else if err != nil {
				return err
			} else if role.Name != def.Name || role.Description != def.Description || role.DefaultModel != def.DefaultModel || role.DefaultReasoningEffort != def.DefaultReasoningEffort || role.BaseRole != def.BaseRole || role.ModelChangeable != def.ModelChangeable || role.SortOrder != def.SortOrder {
				if err := tx.Model(&role).Updates(map[string]any{"name": def.Name, "description": def.Description, "default_model": def.DefaultModel, "default_reasoning_effort": def.DefaultReasoningEffort, "base_role": def.BaseRole, "model_changeable": def.ModelChangeable, "sort_order": def.SortOrder, "updated_at": common.GetTimestamp()}).Error; err != nil {
					return err
				}
				changed = true
			}
		}
		if changed {
			if !newTemplate {
				template.Revision++
			}
			if template.Revision < definition.Revision {
				template.Revision = definition.Revision
			}
			if err := tx.Model(&template).Updates(map[string]any{"revision": template.Revision, "contract_version": definition.ContractVersion, "name": definition.Name, "description": definition.Description, "enabled": true, "updated_at": common.GetTimestamp()}).Error; err != nil {
				return err
			}
			template.Name, template.Description, template.Enabled = definition.Name, definition.Description, true
		}
	}
	return nil
}

func ListTeamTemplates(ctx context.Context) ([]TeamTemplate, map[int64][]TeamTemplateRole, error) {
	templates := make([]TeamTemplate, 0)
	if err := DB.WithContext(ctx).Where("enabled = ?", true).Order("id asc").Find(&templates).Error; err != nil {
		return nil, nil, err
	}
	roles := make([]TeamTemplateRole, 0)
	if len(templates) > 0 {
		ids := make([]int64, 0, len(templates))
		for _, template := range templates {
			ids = append(ids, template.ID)
		}
		if err := DB.WithContext(ctx).Where("template_id IN ?", ids).Order("sort_order asc, id asc").Find(&roles).Error; err != nil {
			return nil, nil, err
		}
	}
	byTemplate := make(map[int64][]TeamTemplateRole, len(templates))
	for _, role := range roles {
		byTemplate[role.TemplateID] = append(byTemplate[role.TemplateID], role)
	}
	return templates, byTemplate, nil
}

func GetTeamTemplateByKey(ctx context.Context, key string) (*TeamTemplate, []TeamTemplateRole, error) {
	var template TeamTemplate
	if err := DB.WithContext(ctx).Where("template_key = ? AND enabled = ?", key, true).First(&template).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, ErrTeamTemplateNotFound
		}
		return nil, nil, err
	}
	roles := make([]TeamTemplateRole, 0)
	if err := DB.WithContext(ctx).Where("template_id = ?", template.ID).Order("sort_order asc, id asc").Find(&roles).Error; err != nil {
		return nil, nil, err
	}
	return &template, roles, nil
}

func EnsureDefaultTeamsForUser(userID int) error {
	if userID <= 0 || DB == nil {
		return errors.New("invalid team user")
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		if err := ensureBuiltInTeamTemplatesTx(tx); err != nil {
			return err
		}
		for _, definition := range builtInTeamTemplateDefinitions() {
			var template TeamTemplate
			if err := tx.Where("template_key = ? AND enabled = ?", definition.Key, true).First(&template).Error; err != nil {
				return err
			}
			if err := ensureTeamForUserTx(tx, userID, template, definition.Name, definition.Description); err != nil {
				return err
			}
		}
		return nil
	})
}

func CreateTeamForUser(ctx context.Context, userID int, templateKey, name, description string) (*Team, []TeamRole, error) {
	template, templateRoles, err := GetTeamTemplateByKey(ctx, templateKey)
	if err != nil {
		return nil, nil, err
	}
	name, description, err = normalizeTeamIdentity(name, description, template.Name, template.Description)
	if err != nil {
		return nil, nil, err
	}
	var teamID int64
	err = DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var existing Team
		if err := tx.Where("user_id = ? AND template_id = ?", userID, template.ID).First(&existing).Error; err == nil {
			return ErrTeamAlreadyExists
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		team := Team{UserID: userID, TemplateID: template.ID, TemplateKey: template.TemplateKey, Name: name, Description: description, DefaultName: template.Name, TemplateRevision: template.Revision}
		if err := tx.Create(&team).Error; err != nil {
			return err
		}
		teamID = team.ID
		if err := createTeamRolesTx(tx, team, templateRoles); err != nil {
			return err
		}
		return persistTeamExecutionSnapshotTx(tx, &team)
	})
	if err != nil {
		return nil, nil, err
	}
	return GetTeamByIDForUser(ctx, teamID, userID)
}

func ensureTeamForUserTx(tx *gorm.DB, userID int, template TeamTemplate, name, description string) error {
	var team Team
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("user_id = ? AND template_id = ?", userID, template.ID).First(&team).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		team = Team{UserID: userID, TemplateID: template.ID, TemplateKey: template.TemplateKey, Name: name, Description: description}
		if err := tx.Create(&team).Error; err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	return syncTeamTemplateTx(tx, &team, template)
}

func createTeamRolesTx(tx *gorm.DB, team Team, templateRoles []TeamTemplateRole) error {
	for _, templateRole := range templateRoles {
		role := TeamRole{
			TeamID: team.ID, TemplateRoleID: templateRole.ID, RoleKey: templateRole.RoleKey,
			Name: templateRole.Name, Description: templateRole.Description, DefaultModel: templateRole.DefaultModel,
			DefaultReasoningEffort: templateRole.DefaultReasoningEffort,
			BaseRole:               templateRole.BaseRole, ModelChangeable: templateRole.ModelChangeable, SortOrder: templateRole.SortOrder,
		}
		if err := tx.Create(&role).Error; err != nil {
			return err
		}
	}
	return nil
}

func createMissingTeamRolesTx(tx *gorm.DB, team Team, templateRoles []TeamTemplateRole) error {
	for _, templateRole := range templateRoles {
		var count int64
		if err := tx.Model(&TeamRole{}).Where("team_id = ? AND role_key = ?", team.ID, templateRole.RoleKey).Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			continue
		}
		if err := createTeamRolesTx(tx, team, []TeamTemplateRole{templateRole}); err != nil {
			return err
		}
	}
	return nil
}

func normalizeTeamIdentity(name, description, defaultName, defaultDescription string) (string, string, error) {
	name = strings.TrimSpace(name)
	description = strings.TrimSpace(description)
	if name == "" {
		name = defaultName
	}
	if description == "" {
		description = defaultDescription
	}
	if len(name) == 0 || len(name) > 128 {
		return "", "", ErrTeamInvalidName
	}
	if len(description) > 1000 {
		return "", "", ErrTeamInvalidDescription
	}
	return name, description, nil
}

func ListTeamsForUser(ctx context.Context, userID int) ([]Team, map[int64][]TeamRole, error) {
	teams := make([]Team, 0)
	if err := DB.WithContext(ctx).Where("user_id = ?", userID).Order("id asc").Find(&teams).Error; err != nil {
		return nil, nil, err
	}
	roles := make([]TeamRole, 0)
	if len(teams) > 0 {
		ids := make([]int64, 0, len(teams))
		for _, team := range teams {
			ids = append(ids, team.ID)
		}
		if err := DB.WithContext(ctx).Where("team_id IN ?", ids).Order("sort_order asc, id asc").Find(&roles).Error; err != nil {
			return nil, nil, err
		}
	}
	byTeam := make(map[int64][]TeamRole, len(teams))
	for _, role := range roles {
		byTeam[role.TeamID] = append(byTeam[role.TeamID], role)
	}
	return teams, byTeam, nil
}

func GetTeamByIDForUser(ctx context.Context, teamID int64, userID int) (*Team, []TeamRole, error) {
	var team Team
	if err := DB.WithContext(ctx).Where("id = ? AND user_id = ?", teamID, userID).First(&team).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, ErrTeamNotFound
		}
		return nil, nil, err
	}
	roles := make([]TeamRole, 0)
	if err := DB.WithContext(ctx).Where("team_id = ?", team.ID).Order("sort_order asc, id asc").Find(&roles).Error; err != nil {
		return nil, nil, err
	}
	return &team, roles, nil
}

func UpdateTeamIdentity(ctx context.Context, teamID int64, userID int, name, description *string) (*Team, error) {
	return UpdateTeamIdentityWithRevision(ctx, teamID, userID, name, description, nil)
}

func UpdateTeamIdentityWithRevision(ctx context.Context, teamID int64, userID int, name, description *string, expectedCatalogRevision *int64) (*Team, error) {
	var result *Team
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		team, err := lockedTeamForUser(tx, teamID, userID)
		if err != nil {
			return err
		}
		if err := initializeTeamConfigTx(tx, team); err != nil {
			return err
		}
		if expectedCatalogRevision != nil && *expectedCatalogRevision != team.CatalogRevision {
			return ErrTeamConfigConflict
		}
		result = team
		newName, newDescription := team.Name, team.Description
		if name != nil {
			newName = strings.TrimSpace(*name)
		}
		if description != nil {
			newDescription = strings.TrimSpace(*description)
		}
		if !validTeamDisplayName(newName, false) {
			return ErrTeamInvalidName
		}
		if len(newDescription) > 1000 {
			return ErrTeamInvalidDescription
		}
		if newName == team.Name && newDescription == team.Description {
			return nil
		}
		if err := bumpTeamCatalogTx(tx, team, map[string]any{"name": newName, "description": newDescription}); err != nil {
			return err
		}
		team.Name, team.Description, team.UpdatedAt = newName, newDescription, common.GetTimestamp()
		return nil
	})
	return result, err
}

func UpdateTeamRoleModel(ctx context.Context, teamID int64, userID int, roleKey, modelName string) (*TeamRole, error) {
	return UpdateTeamRoleModelWithRevision(ctx, teamID, userID, roleKey, modelName, nil)
}

func UpdateTeamRoleModelWithRevision(ctx context.Context, teamID int64, userID int, roleKey, modelName string, expectedExecutionRevision *int64) (*TeamRole, error) {
	modelName = strings.TrimSpace(modelName)
	if modelName == "" || len(modelName) > 128 || strings.ContainsAny(modelName, "\r\n\t") {
		return nil, ErrTeamInvalidModel
	}
	var role TeamRole
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		team, err := lockedTeamForUser(tx, teamID, userID)
		if err != nil {
			return err
		}
		if err := initializeTeamConfigTx(tx, team); err != nil {
			return err
		}
		if expectedExecutionRevision != nil && *expectedExecutionRevision != team.ExecutionConfigRevision {
			return ErrTeamConfigConflict
		}
		if err := tx.Where("team_id = ? AND role_key = ?", team.ID, roleKey).First(&role).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrTeamRoleNotFound
			}
			return err
		}
		if !role.ModelChangeable || role.BaseRole || role.RoleKey == TeamRoleAssistant {
			return ErrTeamRoleModelImmutable
		}
		if role.ModelOverride == modelName {
			return nil
		}
		if err := tx.Model(&role).Updates(map[string]any{"model_override": modelName, "updated_at": common.GetTimestamp()}).Error; err != nil {
			return err
		}
		role.ModelOverride, role.UpdatedAt = modelName, common.GetTimestamp()
		return persistTeamExecutionSnapshotTx(tx, team)
	})
	return &role, err
}
