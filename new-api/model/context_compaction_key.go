package model

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
)

// ContextCompactionSecretOptionKey is an internal, persistent encryption key.
// It is not an operator-editable setting: replacing it invalidates checkpoints.
const ContextCompactionSecretOptionKey = "ContextCompactionSecret"

// GetOrCreateContextCompactionKey shares one durable key across restarts and
// replicas. A concurrent creator must read the row that actually won insertion.
func GetOrCreateContextCompactionKey(ctx context.Context) ([]byte, error) {
	return contextCompactionKey(ctx, true)
}

// LoadContextCompactionKey is for metadata/receipt reads. It must not repair a
// missing key by silently generating a new key that cannot open old history.
func LoadContextCompactionKey(ctx context.Context) ([]byte, error) {
	return contextCompactionKey(ctx, false)
}

func contextCompactionKey(ctx context.Context, create bool) ([]byte, error) {
	if DB == nil {
		return nil, errors.New("context compaction key database is unavailable")
	}
	// SQL errors must not print generated key material through the ORM logger.
	db := DB.WithContext(ctx).Session(&gorm.Session{Logger: DB.Logger.LogMode(logger.Silent)})
	var option Option
	err := db.Where(&Option{Key: ContextCompactionSecretOptionKey}).First(&option).Error
	if errors.Is(err, gorm.ErrRecordNotFound) && create {
		key := make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			return nil, errors.New("failed to generate context compaction key")
		}
		candidate := Option{Key: ContextCompactionSecretOptionKey, Value: base64.RawStdEncoding.EncodeToString(key)}
		if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&candidate).Error; err != nil {
			return nil, errors.New("failed to persist context compaction key")
		}
		err = db.Where(&Option{Key: ContextCompactionSecretOptionKey}).First(&option).Error
	}
	if err != nil {
		return nil, errors.New("failed to load context compaction key")
	}
	key, err := base64.RawStdEncoding.DecodeString(option.Value)
	if err != nil || len(key) != 32 {
		return nil, errors.New("stored context compaction key is invalid")
	}
	return key, nil
}
