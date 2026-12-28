package model

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"
)

// The SQL primary key, rather than a process-local cache, excludes replay
// across all New API instances. Only an opaque hash and expiry are persisted.
const SystemTaskTypeTeamVisualGatewayNonceCleanup = "team_visual_gateway_nonce_cleanup"

type TeamVisualGatewayNonce struct {
	ReplayKey string `gorm:"primaryKey;size:64;index:idx_team_visual_nonce_expiry,priority:2"`
	CreatedAt int64
	ExpiresAt int64 `gorm:"index:idx_team_visual_nonce_expiry,priority:1"`
}

// HasExpiredTeamVisualGatewayNonce is a bounded indexed probe for the existing
// master scheduler. It does not count or load the whole nonce table.
func HasExpiredTeamVisualGatewayNonce(ctx context.Context, db *gorm.DB, now time.Time) (bool, error) {
	if db == nil {
		return false, errors.New("visual gateway nonce database unavailable")
	}
	var row struct{ ReplayKey string }
	err := db.WithContext(ctx).Model(&TeamVisualGatewayNonce{}).Select("replay_key").Where("expires_at <= ?", now.Unix()).Limit(1).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	return err == nil, err
}

func ConsumeTeamVisualGatewayNonce(ctx context.Context, db *gorm.DB, replayKey string, now time.Time) (bool, error) {
	if db == nil {
		return false, errors.New("visual gateway nonce database unavailable")
	}
	row := TeamVisualGatewayNonce{ReplayKey: replayKey, CreatedAt: now.Unix(), ExpiresAt: now.Add(180 * time.Second).Unix()}
	err := db.WithContext(ctx).Create(&row).Error
	if err == nil {
		return true, nil
	}
	// Do not classify driver errors by message or trust dialect-specific
	// RowsAffected from INSERT IGNORE. A failed insert is a replay only when
	// the exact durable primary key is actually present. Ambiguity fails shut.
	var existing TeamVisualGatewayNonce
	if lookup := db.WithContext(ctx).Where("replay_key = ?", replayKey).Take(&existing).Error; lookup == nil {
		return false, nil
	}
	return false, err
}

// PruneTeamVisualGatewayNonces is a bounded maintenance operation, separate
// from the hot authentication insert. Callers must use current server time.
func PruneTeamVisualGatewayNonces(ctx context.Context, db *gorm.DB, now time.Time, limit int) (int64, error) {
	if db == nil || limit < 1 || limit > 256 {
		return 0, errors.New("invalid visual gateway nonce maintenance request")
	}
	var keys []string
	if err := db.WithContext(ctx).Model(&TeamVisualGatewayNonce{}).Where("expires_at <= ?", now.Unix()).Order("expires_at ASC").Order("replay_key ASC").Limit(limit).Pluck("replay_key", &keys).Error; err != nil {
		return 0, err
	}
	if len(keys) == 0 {
		return 0, nil
	}
	result := db.WithContext(ctx).Where("replay_key IN ? AND expires_at <= ?", keys, now.Unix()).Delete(&TeamVisualGatewayNonce{})
	return result.RowsAffected, result.Error
}
