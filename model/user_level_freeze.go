package model

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/userlevel"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"sort"
	"time"
)

// Frozen inputs and snapshots have no automatic deletion. The unique day row
// fences all writers, including direct/manual runs, across database instances.
type UserLevelFrozenInput struct {
	BusinessDate string `gorm:"type:char(10);primaryKey"`
	FrozenAt     int64
	InputVersion string `gorm:"type:varchar(64)"`
	// An unbounded string maps to LONGTEXT on MySQL and TEXT on PostgreSQL/SQLite.
	Inputs           string
	CardIDs          string
	ExcludedPayments int
}

func FreezeUserLevelInputs(ctx context.Context, db *gorm.DB, day time.Time, pool func(context.Context) ([]string, error)) (*UserLevelFrozenInput, error) {
	result := UserLevelFrozenInput{BusinessDate: day.Format("2006-01-02")}
	err := db.WithContext(ctx).First(&result, "business_date = ?", result.BusinessDate).Error
	if err == nil {
		if result.InputVersion == userlevel.InputVersion {
			return &result, nil
		}
		// A stale claim can be rebuilt when no published batch owns the day.
		// Completed snapshots remain immutable and are returned by the caller
		// before reaching this function.
		var batch UserLevelBatch
		batchErr := db.WithContext(ctx).First(&batch, "business_date = ?", result.BusinessDate).Error
		if batchErr == nil {
			return &result, nil
		}
		if !errors.Is(batchErr, gorm.ErrRecordNotFound) {
			return nil, batchErr
		}
	}
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	err = db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		claim := UserLevelFrozenInput{BusinessDate: result.BusinessDate}
		inserted := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&claim)
		if inserted.Error != nil {
			return inserted.Error
		}
		if inserted.RowsAffected == 0 {
			if err := tx.First(&result, "business_date = ?", claim.BusinessDate).Error; err != nil {
				return err
			}
			if result.InputVersion == userlevel.InputVersion {
				return nil
			}
		}
		result.FrozenAt, result.InputVersion = time.Now().Unix(), userlevel.InputVersion
		cards, err := pool(ctx)
		if err != nil {
			return err
		}
		sort.Strings(cards)
		inputs, excluded, err := LoadUserLevelInputs(ctx, tx, day, day.AddDate(0, 0, 1))
		if err != nil {
			return err
		}
		sort.Slice(inputs, func(i, j int) bool { return inputs[i].UserID < inputs[j].UserID })
		inputJSON, err := common.Marshal(inputs)
		if err != nil {
			return err
		}
		cardJSON, err := common.Marshal(cards)
		if err != nil {
			return err
		}
		result.Inputs, result.CardIDs, result.ExcludedPayments = string(inputJSON), string(cardJSON), excluded
		return tx.Save(&result).Error
	}, &sql.TxOptions{Isolation: sql.LevelSerializable})
	return &result, err
}
func RankFrozenUserLevelInput(frozen *UserLevelFrozenInput) (UserLevelBatch, []userlevel.Entry, error) {
	batch := UserLevelBatch{}
	if frozen.InputVersion != userlevel.InputVersion {
		return batch, nil, errors.New("user level frozen input version unsupported")
	}
	var inputs []userlevel.Input
	var cards []string
	if err := common.Unmarshal([]byte(frozen.Inputs), &inputs); err != nil {
		return batch, nil, err
	}
	if err := common.Unmarshal([]byte(frozen.CardIDs), &cards); err != nil {
		return batch, nil, err
	}
	entries, err := userlevel.Rank(inputs, len(cards))
	if err != nil {
		return batch, nil, err
	}
	day, err := time.ParseInLocation("2006-01-02", frozen.BusinessDate, userlevel.Shanghai)
	if err != nil {
		return batch, nil, err
	}
	eligible := 0
	for _, entry := range entries {
		if entry.Rank > 0 {
			eligible++
		}
	}
	digest := sha256.Sum256([]byte(frozen.Inputs))
	poolDigest := sha256.Sum256([]byte(frozen.CardIDs))
	batch = UserLevelBatch{BusinessDate: frozen.BusinessDate, ComputedAt: time.Now().Unix(), FrozenAt: frozen.FrozenAt, Timezone: "Asia/Shanghai", WindowStart: day.Unix(), WindowEnd: day.AddDate(0, 0, 1).Unix(), SevenDayStart: day.AddDate(0, 0, -6).Unix(), PoolSize: len(cards), EligibleUsers: eligible, InputVersion: frozen.InputVersion, InputDigest: hex.EncodeToString(digest[:]), PoolDigest: hex.EncodeToString(poolDigest[:]), ExcludedPayments: frozen.ExcludedPayments}
	return batch, entries, nil
}
