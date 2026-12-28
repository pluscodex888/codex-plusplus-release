package model

import (
	"context"
	"errors"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var ErrTeamTemplateUpgradeUnsupported = errors.New("team template upgrade is not supported")

// All four revisions are mandatory at the HTTP boundary. The target is the
// exact template shown in the user's diff, never an implicit "latest".
type TeamTemplateUpgrade struct {
	ExpectedTemplateRevision        int64
	ExpectedExecutionConfigRevision int64
	ExpectedCatalogRevision         int64
	TargetTemplateRevision          int64
}

func UpgradeTeamTemplate(ctx context.Context, teamID int64, userID int, request TeamTemplateUpgrade) (*Team, []TeamRole, error) {
	if userID <= 0 || teamID <= 0 {
		return nil, nil, ErrTeamNotFound
	}
	if request.ExpectedTemplateRevision < 0 || request.ExpectedExecutionConfigRevision < 0 || request.ExpectedCatalogRevision < 0 || request.TargetTemplateRevision <= 0 {
		return nil, nil, ErrTeamConfigConflict
	}
	var result *Team
	var roles []TeamRole
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Match automatic seeding's template -> team lock order. This first
		// owner-filtered read authorizes only locating the template; recheck the
		// entire binding and CAS after both locks have been acquired.
		var locator Team
		if err := tx.Where("id = ? AND user_id = ?", teamID, userID).First(&locator).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrTeamNotFound
			}
			return err
		}
		var template TeamTemplate
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND enabled = ?", locator.TemplateID, true).First(&template).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrTeamTemplateNotFound
			}
			return err
		}
		team, err := lockedTeamForUser(tx, teamID, userID)
		if err != nil {
			return err
		}
		if team.TemplateID != template.ID || team.TemplateKey != template.TemplateKey || team.TemplateRevision != request.ExpectedTemplateRevision || team.ExecutionConfigRevision != request.ExpectedExecutionConfigRevision || team.CatalogRevision != request.ExpectedCatalogRevision || template.Revision != request.TargetTemplateRevision || team.TemplateRevision > template.Revision {
			return ErrTeamConfigConflict
		}
		if template.TemplateKey != TeamTemplateHeavy || template.ContractVersion != TeamHeavyLeadArtTemplateContract {
			return ErrTeamTemplateUpgradeUnsupported
		}
		if team.ExecutionConfigRevision > 0 {
			var frozen TeamExecutionSnapshot
			if err := tx.Where("team_id = ? AND user_id = ? AND execution_config_revision = ?", team.ID, userID, team.ExecutionConfigRevision).First(&frozen).Error; err != nil {
				return err
			}
			_, config, err := decodeTeamExecutionSnapshot(frozen)
			if err != nil {
				return err
			}
			if config.TemplateID != template.ID || config.TemplateKey != team.TemplateKey || config.TemplateRevision != team.TemplateRevision {
				return ErrTeamSnapshotInvalid
			}
		}
		if team.TemplateRevision == template.Revision {
			var leadCount int64
			if err := tx.Model(&TeamRole{}).Where("team_id = ? AND role_key = ?", team.ID, TeamRoleLeadArt).Count(&leadCount).Error; err != nil {
				return err
			}
			if leadCount != 1 || team.ExecutionConfigRevision == 0 {
				return ErrTeamConfigConflict
			}
		} else {
			var defaults []TeamTemplateRole
			if err := tx.Where("template_id = ?", template.ID).Order("sort_order asc, role_key asc").Find(&defaults).Error; err != nil {
				return err
			}
			var hasLead bool
			for _, role := range defaults {
				if role.RoleKey == TeamRoleLeadArt {
					hasLead = true
				}
			}
			if !hasLead {
				return ErrTeamTemplateUpgradeUnsupported
			}
			// Adding the explicitly approved role inside this transaction opts
			// the instance into the existing template-default synchronizer. It
			// never touches user name/model overrides or earlier snapshots/runs.
			if err := createMissingTeamRolesTx(tx, *team, defaults); err != nil {
				return err
			}
			if err := syncTeamTemplateTx(tx, team, template); err != nil {
				return err
			}
		}
		if err := tx.Where("team_id = ?", team.ID).Order("sort_order asc, id asc").Find(&roles).Error; err != nil {
			return err
		}
		result = team
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return result, roles, nil
}
