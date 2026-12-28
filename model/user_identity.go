package model

import (
	"strings"

	"gorm.io/gorm"
)

type registeredEmailRow struct {
	ID    int    `gorm:"column:id"`
	Email string `gorm:"column:email"`
}

// registeredEmailUserIDs resolves an exact registered email without assuming
// usage/log records live in the same database as users.
func registeredEmailUserIDs(search string) ([]int, error) {
	search = NormalizeEmail(search)
	if search == "" || !strings.Contains(search, "@") {
		return nil, nil
	}

	var ids []int
	err := DB.Model(&User{}).
		Where("email = ?", search).
		Pluck("id", &ids).Error
	return ids, err
}

func registeredEmailsByUserIDs(userIDs []int) (map[int]string, error) {
	unique := make(map[int]struct{}, len(userIDs))
	ids := make([]int, 0, len(userIDs))
	for _, userID := range userIDs {
		if userID <= 0 {
			continue
		}
		if _, ok := unique[userID]; ok {
			continue
		}
		unique[userID] = struct{}{}
		ids = append(ids, userID)
	}
	if len(ids) == 0 {
		return map[int]string{}, nil
	}

	var rows []registeredEmailRow
	if err := DB.Model(&User{}).
		Select("id, email").
		Where("id IN ?", ids).
		Find(&rows).Error; err != nil {
		return nil, err
	}
	emails := make(map[int]string, len(rows))
	for _, row := range rows {
		if email := strings.TrimSpace(row.Email); email != "" {
			emails[row.ID] = email
		}
	}
	return emails, nil
}

// applyRegisteredEmailOrLegacyUsername keeps legacy nickname filters working
// while allowing an administrator to search by the registered email.
func applyRegisteredEmailOrLegacyUsername(tx *gorm.DB, prefix string, search string) (*gorm.DB, error) {
	if strings.TrimSpace(search) == "" {
		return tx, nil
	}
	userIDs, err := registeredEmailUserIDs(search)
	if err != nil {
		return nil, err
	}
	if len(userIDs) > 0 {
		return tx.Where(prefix+"user_id IN ?", userIDs), nil
	}
	return applyExplicitLogTextFilter(tx, prefix+"username", search)
}
