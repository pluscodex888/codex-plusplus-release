package model

import (
	"errors"

	"gorm.io/gorm"
)

// TeamForProjectRegistrationTx reuses an owned team without refreshing its
// configuration. Only a missing team is initialized from its enabled template.
// The caller holds the owning user row lock for concurrent registrations.
func TeamForProjectRegistrationTx(tx *gorm.DB, userID int, templateKey string) (*Team, error) {
	var template TeamTemplate
	if err := tx.Where("template_key = ? AND enabled = ?", templateKey, true).First(&template).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrTeamTemplateNotFound
		}
		return nil, err
	}
	var team Team
	err := tx.Where("user_id = ? AND template_id = ?", userID, template.ID).First(&team).Error
	if err == nil {
		return &team, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	if err := ensureTeamForUserTx(tx, userID, template, template.Name, template.Description); err != nil {
		return nil, err
	}
	if err := tx.Where("user_id = ? AND template_id = ?", userID, template.ID).First(&team).Error; err != nil {
		return nil, err
	}
	return &team, nil
}
