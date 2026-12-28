package model

import "context"

type UserLastUsedSyncResult struct {
	ScannedUsers int   `json:"scanned_users"`
	UpdatedUsers int64 `json:"updated_users"`
	Since        int64 `json:"since"`
}

type userLastConsumption struct {
	UserId     int   `gorm:"column:user_id"`
	LastUsedAt int64 `gorm:"column:last_used_at"`
}

// SyncUserLastUsedAtSince records each user's latest consumption time in the
// requested window. Updates are monotonic so overlapping scans are safe.
func SyncUserLastUsedAtSince(ctx context.Context, since int64) (UserLastUsedSyncResult, error) {
	result := UserLastUsedSyncResult{Since: since}
	latest := make([]userLastConsumption, 0)
	err := LOG_DB.WithContext(ctx).
		Model(&Log{}).
		Select("user_id, MAX(created_at) AS last_used_at").
		Where("type = ? AND user_id > 0 AND created_at >= ?", LogTypeConsume, since).
		Group("user_id").
		Scan(&latest).Error
	if err != nil {
		return result, err
	}

	result.ScannedUsers = len(latest)
	for _, item := range latest {
		update := DB.WithContext(ctx).
			Model(&User{}).
			Where("id = ? AND (last_used_at = 0 OR last_used_at < ?)", item.UserId, item.LastUsedAt).
			Update("last_used_at", item.LastUsedAt)
		if update.Error != nil {
			return result, update.Error
		}
		result.UpdatedUsers += update.RowsAffected
	}
	return result, nil
}
