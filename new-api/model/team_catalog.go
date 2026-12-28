package model

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strconv"

	"github.com/QuantumNous/new-api/common"
)

// TeamCatalogEntry is a safe configuration projection, not an execution grant
// or a promise that the configured model is currently available/paid for.
type TeamCatalogEntry struct {
	ID                      string            `json:"id"`
	TeamID                  int64             `json:"team_id"`
	Name                    string            `json:"name"`
	DefaultName             string            `json:"default_name"`
	Description             string            `json:"description"`
	TemplateKey             string            `json:"template_key"`
	TemplateRevision        int64             `json:"template_revision"`
	ExecutionConfigRevision int64             `json:"execution_config_revision"`
	CatalogRevision         int64             `json:"catalog_revision"`
	SnapshotID              int64             `json:"snapshot_id"`
	SnapshotDigest          string            `json:"snapshot_digest"`
	Roles                   []TeamCatalogRole `json:"roles"`
	Digest                  string            `json:"digest,omitempty"`
}

type TeamCatalogRole struct {
	RoleKey          string `json:"role_key"`
	DefaultName      string `json:"default_name"`
	RoleNameOverride string `json:"role_name_override,omitempty"`
	DisplayName      string `json:"display_name"`
}

func ListTeamCatalog(ctx context.Context, userID int) ([]TeamCatalogEntry, error) {
	if userID <= 0 {
		return nil, ErrTeamNotFound
	}
	var rows []struct {
		TeamID                                                                 int64
		Name, DefaultName, Description, TemplateKey                            string
		TemplateRevision, ExecutionConfigRevision, CatalogRevision, SnapshotID int64
		SnapshotDigest, RoleKey, RoleDefaultName, RoleNameOverride             string
	}
	// One statement projects the labels and catalog revision consistently, even
	// while another transaction renames a role or commits a new execution config.
	err := DB.WithContext(ctx).Table("teams").Select("teams.id AS team_id, teams.name, teams.default_name, teams.description, teams.template_key, teams.template_revision, teams.execution_config_revision, teams.catalog_revision, team_execution_snapshots.id AS snapshot_id, team_execution_snapshots.digest AS snapshot_digest, team_roles.role_key, team_roles.name AS role_default_name, team_roles.role_name_override").
		Joins("LEFT JOIN team_execution_snapshots ON team_execution_snapshots.team_id = teams.id AND team_execution_snapshots.execution_config_revision = teams.execution_config_revision AND team_execution_snapshots.user_id = teams.user_id").
		Joins("LEFT JOIN team_roles ON team_roles.team_id = teams.id").
		Where("teams.user_id = ?", userID).Order("teams.id asc, team_roles.sort_order asc, team_roles.role_key asc").Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	entries := make([]TeamCatalogEntry, 0)
	for _, row := range rows {
		if row.SnapshotID == 0 || row.SnapshotDigest == "" {
			return nil, ErrTeamSnapshotNotFound
		}
		if len(entries) == 0 || entries[len(entries)-1].TeamID != row.TeamID {
			entries = append(entries, TeamCatalogEntry{ID: "team:" + strconv.FormatInt(row.TeamID, 10), TeamID: row.TeamID, Name: row.Name, DefaultName: row.DefaultName, Description: row.Description, TemplateKey: row.TemplateKey, TemplateRevision: row.TemplateRevision, ExecutionConfigRevision: row.ExecutionConfigRevision, CatalogRevision: row.CatalogRevision, SnapshotID: row.SnapshotID, SnapshotDigest: row.SnapshotDigest, Roles: make([]TeamCatalogRole, 0)})
		}
		if row.RoleKey != "" {
			displayName := (TeamRole{Name: row.RoleDefaultName, RoleNameOverride: row.RoleNameOverride}).DisplayName()
			entry := &entries[len(entries)-1]
			entry.Roles = append(entry.Roles, TeamCatalogRole{RoleKey: row.RoleKey, DefaultName: row.RoleDefaultName, RoleNameOverride: row.RoleNameOverride, DisplayName: displayName})
		}
	}
	for index := range entries {
		body, err := common.Marshal(entries[index])
		if err != nil {
			return nil, err
		}
		digest := sha256.Sum256(body)
		entries[index].Digest = hex.EncodeToString(digest[:])
	}
	return entries, nil
}
