package model

import "gorm.io/gorm"

const (
	TeamHeavyLeadArtTemplateContract = "team-heavy/lead-art-v1"
	TeamLeadArtContractVersion       = "team-lead-art/v1"
)

// The new role has its own contract identity. Existing role/v1 snapshots and
// tool policies remain unchanged, including the image-only art contract.
func TeamRoleContractFor(roleKey string) string {
	if roleKey == TeamRoleLeadArt {
		return TeamLeadArtContractVersion
	}
	return TeamRoleContractVersion
}

// The historical automatic sync must not silently add a capable new role or
// replace defaults in an existing heavy instance. This boundary intentionally
// pins all its old defaults until a user requests an explicit CAS upgrade.
// Fresh instances have no role rows and can use the latest template normally.
func preserveHistoricalHeavyTeamTx(tx *gorm.DB, team Team, template TeamTemplate) (bool, error) {
	if template.TemplateKey != TeamTemplateHeavy || template.ContractVersion != TeamHeavyLeadArtTemplateContract {
		return false, nil
	}
	var roles []struct{ RoleKey string }
	if err := tx.Model(&TeamRole{}).Select("role_key").Where("team_id = ?", team.ID).Find(&roles).Error; err != nil {
		return false, err
	}
	if len(roles) == 0 {
		return false, nil
	}
	for _, role := range roles {
		if role.RoleKey == TeamRoleLeadArt {
			return false, nil
		}
	}
	return true, nil
}
