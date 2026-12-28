package model

import (
	"sync"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// PoolManagedModel is an append-only exact routing fence. No secrets, prices,
// request bodies or user identity are stored in this bootstrap catalog.
type PoolManagedModel struct {
	ChannelID int    `gorm:"primaryKey;autoIncrement:false"`
	Model     string `gorm:"primaryKey;size:191"`
}

// This append-only fence is remembered only after durable success. The small
// bounded cache skips repeated manifest writes; it never grants new routing
// permission and is discarded when the database handle changes.
var poolManagedRemembered = struct {
	sync.Mutex
	db     *gorm.DB
	values map[PoolManagedModel]struct{}
}{}

const poolManagedRememberedLimit = 8192

func rememberPoolManagedCommitted(db *gorm.DB, values []PoolManagedModel) {
	poolManagedRemembered.Lock()
	defer poolManagedRemembered.Unlock()
	if poolManagedRemembered.db != db || len(poolManagedRemembered.values)+len(values) > poolManagedRememberedLimit {
		poolManagedRemembered.db = db
		poolManagedRemembered.values = make(map[PoolManagedModel]struct{})
	}
	for _, value := range values {
		if len(poolManagedRemembered.values) >= poolManagedRememberedLimit {
			break
		}
		poolManagedRemembered.values[value] = struct{}{}
	}
}

func RememberPoolManagedModels(channels []int, models []string) error {
	db := DB
	values := make([]PoolManagedModel, 0, len(channels)*len(models))
	unique := make(map[PoolManagedModel]struct{})
	poolManagedRemembered.Lock()
	for _, channel := range channels {
		if channel <= 0 {
			continue
		}
		for _, name := range models {
			if name != "" {
				value := PoolManagedModel{ChannelID: channel, Model: name}
				if _, exists := unique[value]; exists {
					continue
				}
				unique[value] = struct{}{}
				if poolManagedRemembered.db == db {
					if _, exists := poolManagedRemembered.values[value]; exists {
						continue
					}
				}
				values = append(values, value)
			}
		}
	}
	poolManagedRemembered.Unlock()
	if len(values) == 0 {
		return nil
	}
	if err := db.Clauses(clause.OnConflict{DoNothing: true}).CreateInBatches(values, 100).Error; err != nil {
		return err
	}
	rememberPoolManagedCommitted(db, values)
	return nil
}

func LoadPoolManagedModels(channels []int) ([]PoolManagedModel, error) {
	var rows []PoolManagedModel
	if len(channels) == 0 {
		return rows, nil
	}
	db := DB
	err := db.Where("channel_id IN ?", channels).Find(&rows).Error
	if err == nil {
		rememberPoolManagedCommitted(db, rows)
	}
	return rows, err
}
