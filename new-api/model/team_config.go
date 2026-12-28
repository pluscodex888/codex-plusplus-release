package model

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"math"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const TeamRoleContractVersion = "team-role/v1"

var (
	ErrTeamConfigConflict    = errors.New("team configuration changed")
	ErrTeamSnapshotNotFound  = errors.New("team execution snapshot is not initialized")
	ErrTeamSnapshotInvalid   = errors.New("team execution snapshot integrity check failed")
	ErrTeamSnapshotImmutable = errors.New("team execution snapshots are immutable")
)

// TeamExecutionSnapshot is append-only. Display overrides are deliberately
// absent; each Run captures current labels separately from its execution grant.
type TeamExecutionSnapshot struct {
	ID                      int64  `json:"id" gorm:"primaryKey"`
	TeamID                  int64  `json:"team_id" gorm:"uniqueIndex:idx_team_execution_snapshot,priority:1"`
	UserID                  int    `json:"-" gorm:"index"`
	ExecutionConfigRevision int64  `json:"execution_config_revision" gorm:"bigint;uniqueIndex:idx_team_execution_snapshot,priority:2"`
	TemplateRevision        int64  `json:"template_revision" gorm:"bigint"`
	Digest                  string `json:"digest" gorm:"type:varchar(64)"`
	ConfigJSON              string `json:"-" gorm:"type:text"`
	CreatedAt               int64  `json:"created_at" gorm:"bigint"`
}

func (*TeamExecutionSnapshot) BeforeUpdate(*gorm.DB) error { return ErrTeamSnapshotImmutable }
func (*TeamExecutionSnapshot) BeforeDelete(*gorm.DB) error { return ErrTeamSnapshotImmutable }

type TeamExecutionConfig struct {
	SchemaVersion           int                 `json:"schema_version"`
	TeamID                  int64               `json:"team_id"`
	TemplateID              int64               `json:"template_id"`
	TemplateKey             string              `json:"template_key"`
	TemplateRevision        int64               `json:"template_revision"`
	ExecutionConfigRevision int64               `json:"execution_config_revision"`
	Roles                   []TeamExecutionRole `json:"roles"`
}

type TeamExecutionRole struct {
	ContractVersion string `json:"contract_version"`
	RoleKey         string `json:"role_key"`
	DefaultName     string `json:"default_name"`
	Description     string `json:"description"`
	DefaultModel    string `json:"default_model"`
	ModelOverride   string `json:"model_override,omitempty"`
	EffectiveModel  string `json:"effective_model"`
	ReasoningEffort string `json:"reasoning_effort"`
	BaseRole        bool   `json:"base_role"`
	ModelChangeable bool   `json:"model_changeable"`
	SortOrder       int    `json:"sort_order"`
	ActivationMode  string `json:"activation_mode"`
}

func TeamRoleActivationMode(roleKey string) string {
	if roleKey == TeamRoleTechnicalExpert {
		return "on_escalation"
	}
	return "on_assignment"
}

// Template upgrades replace only template-owned defaults. User model/name
// overrides and the stable team/template/role IDs survive the migration.
func syncTeamTemplateTx(tx *gorm.DB, team *Team, template TeamTemplate) error {
	keepHistorical, err := preserveHistoricalHeavyTeamTx(tx, *team, template)
	if err != nil {
		return err
	}
	if keepHistorical {
		// A previously created instance is pinned until an explicit upgrade.
		// Old rows without a snapshot capture only their existing role data.
		if team.ExecutionConfigRevision == 0 {
			return persistTeamExecutionSnapshotTx(tx, team)
		}
		return nil
	}
	var defaults []TeamTemplateRole
	if err := tx.Where("template_id = ?", template.ID).Order("sort_order asc, role_key asc").Find(&defaults).Error; err != nil {
		return err
	}
	if err := createMissingTeamRolesTx(tx, *team, defaults); err != nil {
		return err
	}
	for _, def := range defaults {
		var role TeamRole
		if err := tx.Where("team_id = ? AND role_key = ?", team.ID, def.RoleKey).First(&role).Error; err != nil {
			return err
		}
		if role.Name == def.Name && role.Description == def.Description && role.DefaultModel == def.DefaultModel && role.DefaultReasoningEffort == def.DefaultReasoningEffort && role.BaseRole == def.BaseRole && role.ModelChangeable == def.ModelChangeable && role.SortOrder == def.SortOrder {
			continue
		}
		if err := tx.Model(&role).Updates(map[string]any{"name": def.Name, "description": def.Description, "default_model": def.DefaultModel, "default_reasoning_effort": def.DefaultReasoningEffort, "base_role": def.BaseRole, "model_changeable": def.ModelChangeable, "sort_order": def.SortOrder, "updated_at": common.GetTimestamp()}).Error; err != nil {
			return err
		}
	}
	team.TemplateRevision, team.DefaultName = template.Revision, template.Name
	return persistTeamExecutionSnapshotTx(tx, team)
}

func lockedTeamForUser(tx *gorm.DB, teamID int64, userID int) (*Team, error) {
	var team Team
	if userID <= 0 || teamID <= 0 {
		return nil, ErrTeamNotFound
	}
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND user_id = ?", teamID, userID).First(&team).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrTeamNotFound
	}
	return &team, err
}

func initializeTeamConfigTx(tx *gorm.DB, team *Team) error {
	if team.ExecutionConfigRevision != 0 {
		return nil
	}
	var template TeamTemplate
	if err := tx.First(&template, team.TemplateID).Error; err != nil {
		return err
	}
	return syncTeamTemplateTx(tx, team, template)
}

// Every config writer holds the owner team row and commits the role mutation,
// CAS revision and immutable snapshot in one transaction. SQLite serializes
// writers; a conflicting transaction is returned to the caller, never replayed
// blindly. MySQL/PostgreSQL additionally use the row lock.
func persistTeamExecutionSnapshotTx(tx *gorm.DB, team *Team) error {
	var roles []TeamRole
	if err := tx.Where("team_id = ?", team.ID).Order("sort_order asc, role_key asc").Find(&roles).Error; err != nil {
		return err
	}
	config := TeamExecutionConfig{SchemaVersion: 1, TeamID: team.ID, TemplateID: team.TemplateID, TemplateKey: team.TemplateKey, TemplateRevision: team.TemplateRevision, ExecutionConfigRevision: team.ExecutionConfigRevision, Roles: make([]TeamExecutionRole, 0, len(roles))}
	for _, role := range roles {
		config.Roles = append(config.Roles, TeamExecutionRole{ContractVersion: TeamRoleContractFor(role.RoleKey), RoleKey: role.RoleKey, DefaultName: role.Name, Description: role.Description, DefaultModel: role.DefaultModel, ModelOverride: role.ModelOverride, EffectiveModel: role.EffectiveModel(), ReasoningEffort: role.DefaultReasoningEffort, BaseRole: role.BaseRole, ModelChangeable: role.ModelChangeable, SortOrder: role.SortOrder, ActivationMode: TeamRoleActivationMode(role.RoleKey)})
	}
	if team.ExecutionConfigRevision > 0 {
		var previous TeamExecutionSnapshot
		if err := tx.Where("team_id = ? AND execution_config_revision = ?", team.ID, team.ExecutionConfigRevision).First(&previous).Error; err != nil {
			return err
		}
		body, err := common.Marshal(config)
		if err != nil {
			return err
		}
		if string(body) == previous.ConfigJSON {
			return nil
		}
	}
	if team.ExecutionConfigRevision == math.MaxInt64 || team.CatalogRevision == math.MaxInt64 {
		return ErrTeamConfigConflict
	}
	config.ExecutionConfigRevision++
	body, err := common.Marshal(config)
	if err != nil {
		return err
	}
	digest := sha256.Sum256(body)
	result := tx.Model(&Team{}).Where("id = ? AND user_id = ? AND execution_config_revision = ? AND catalog_revision = ?", team.ID, team.UserID, team.ExecutionConfigRevision, team.CatalogRevision).
		Updates(map[string]any{"execution_config_revision": config.ExecutionConfigRevision, "catalog_revision": team.CatalogRevision + 1, "template_revision": team.TemplateRevision, "default_name": team.DefaultName, "updated_at": common.GetTimestamp()})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrTeamConfigConflict
	}
	snapshot := TeamExecutionSnapshot{TeamID: team.ID, UserID: team.UserID, ExecutionConfigRevision: config.ExecutionConfigRevision, TemplateRevision: team.TemplateRevision, Digest: hex.EncodeToString(digest[:]), ConfigJSON: string(body), CreatedAt: common.GetTimestamp()}
	if err := tx.Create(&snapshot).Error; err != nil {
		return err
	}
	team.ExecutionConfigRevision = config.ExecutionConfigRevision
	team.CatalogRevision++
	return nil
}

// The current revision and its entire immutable body are selected in one SQL
// statement. A concurrent model edit cannot combine a new revision with old roles.
func GetTeamExecutionSnapshot(ctx context.Context, teamID int64, userID int) (*TeamExecutionSnapshot, *TeamExecutionConfig, error) {
	if userID <= 0 {
		return nil, nil, ErrTeamNotFound
	}
	var snapshot TeamExecutionSnapshot
	err := DB.WithContext(ctx).Table("team_execution_snapshots").Select("team_execution_snapshots.*").
		Joins("JOIN teams ON teams.id = team_execution_snapshots.team_id AND teams.execution_config_revision = team_execution_snapshots.execution_config_revision").
		Where("teams.id = ? AND teams.user_id = ? AND team_execution_snapshots.user_id = ?", teamID, userID, userID).Take(&snapshot).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		var count int64
		if countErr := DB.WithContext(ctx).Model(&Team{}).Where("id = ? AND user_id = ?", teamID, userID).Count(&count).Error; countErr != nil {
			return nil, nil, countErr
		}
		if count == 0 {
			return nil, nil, ErrTeamNotFound
		}
		return nil, nil, ErrTeamSnapshotNotFound
	}
	if err != nil {
		return nil, nil, err
	}
	return decodeTeamExecutionSnapshot(snapshot)
}

func GetTeamExecutionSnapshotByID(ctx context.Context, snapshotID, teamID int64, userID int) (*TeamExecutionSnapshot, *TeamExecutionConfig, error) {
	if userID <= 0 {
		return nil, nil, ErrTeamNotFound
	}
	var snapshot TeamExecutionSnapshot
	err := DB.WithContext(ctx).Where("id = ? AND team_id = ? AND user_id = ?", snapshotID, teamID, userID).First(&snapshot).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil, ErrTeamNotFound
	}
	if err != nil {
		return nil, nil, err
	}
	return decodeTeamExecutionSnapshot(snapshot)
}

func decodeTeamExecutionSnapshot(snapshot TeamExecutionSnapshot) (*TeamExecutionSnapshot, *TeamExecutionConfig, error) {
	digest := sha256.Sum256([]byte(snapshot.ConfigJSON))
	var config TeamExecutionConfig
	if hex.EncodeToString(digest[:]) != snapshot.Digest || common.UnmarshalJsonStr(snapshot.ConfigJSON, &config) != nil || config.SchemaVersion != 1 || config.TeamID != snapshot.TeamID || config.ExecutionConfigRevision != snapshot.ExecutionConfigRevision || config.TemplateRevision != snapshot.TemplateRevision {
		return nil, nil, ErrTeamSnapshotInvalid
	}
	return &snapshot, &config, nil
}

func UpdateTeamRoleDisplayName(ctx context.Context, teamID int64, userID int, roleKey, displayName string) (*TeamRole, error) {
	return UpdateTeamRoleDisplayNameWithRevision(ctx, teamID, userID, roleKey, displayName, nil)
}

func UpdateTeamRoleDisplayNameWithRevision(ctx context.Context, teamID int64, userID int, roleKey, displayName string, expectedCatalogRevision *int64) (*TeamRole, error) {
	displayName = strings.TrimSpace(displayName)
	if !validTeamDisplayName(displayName, true) {
		return nil, ErrTeamInvalidName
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
		if expectedCatalogRevision != nil && *expectedCatalogRevision != team.CatalogRevision {
			return ErrTeamConfigConflict
		}
		if err := tx.Where("team_id = ? AND role_key = ?", team.ID, roleKey).First(&role).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrTeamRoleNotFound
			}
			return err
		}
		if role.RoleNameOverride == displayName {
			return nil
		}
		if err := bumpTeamCatalogTx(tx, team, nil); err != nil {
			return err
		}
		if err := tx.Model(&TeamRole{}).Where("id = ?", role.ID).Updates(map[string]any{"role_name_override": displayName, "updated_at": common.GetTimestamp()}).Error; err != nil {
			return err
		}
		role.RoleNameOverride = displayName
		return nil
	})
	return &role, err
}

func validTeamDisplayName(value string, allowEmpty bool) bool {
	if !utf8.ValidString(value) || len(value) > 128 || (!allowEmpty && value == "") {
		return false
	}
	for _, r := range value {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func bumpTeamCatalogTx(tx *gorm.DB, team *Team, changes map[string]any) error {
	if team.CatalogRevision == math.MaxInt64 {
		return ErrTeamConfigConflict
	}
	if changes == nil {
		changes = make(map[string]any)
	}
	changes["catalog_revision"] = team.CatalogRevision + 1
	changes["updated_at"] = common.GetTimestamp()
	result := tx.Model(&Team{}).Where("id = ? AND user_id = ? AND catalog_revision = ?", team.ID, team.UserID, team.CatalogRevision).Updates(changes)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrTeamConfigConflict
	}
	team.CatalogRevision++
	return nil
}
