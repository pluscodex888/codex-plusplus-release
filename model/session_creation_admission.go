package model

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strconv"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const SessionCreationWindow = 30 * time.Minute
const SessionCreationCooldown = 3 * time.Hour

// Only identities and admission times are retained, never conversation payloads.
// These records outlive the rate window so an old session is never counted again.
type SessionCreationIdentity struct {
	ID        string `gorm:"primaryKey;size:64"`
	UserID    int    `gorm:"index:idx_session_creation_window,priority:1"`
	CreatedAt int64  `gorm:"index:idx_session_creation_window,priority:2"`
}

type SessionCreationQuota struct {
	UserID       int `gorm:"primaryKey;autoIncrement:false"`
	Revision     int64
	BlockedUntil int64
}

type SessionCreationDecision struct {
	Allowed           bool
	Existing          bool
	Used              int64
	Limit             int
	RetryAfterSeconds int64
	BlockedUntil      int64
}

// AdmitSessionCreation receives a stable authenticated session identity and a
// server-resolved limit. Model changes, tools, retries and compaction all use
// the same identity. No transaction is held while contacting a provider.
func AdmitSessionCreation(ctx context.Context, db *gorm.DB, userID int, sessionID string, limit int, now time.Time) (SessionCreationDecision, error) {
	decision := SessionCreationDecision{Limit: limit}
	if db == nil || userID <= 0 || sessionID == "" || len(sessionID) > 256 || limit <= 0 || now.IsZero() {
		return decision, errors.New("invalid session creation admission scope")
	}
	digest := sha256.Sum256([]byte(strconv.Itoa(userID) + "\x00" + sessionID))
	id := hex.EncodeToString(digest[:])
	var existing SessionCreationIdentity
	err := db.WithContext(ctx).Where("id = ?", id).Take(&existing).Error
	if err == nil {
		decision.Allowed, decision.Existing = true, true
		return decision, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return decision, err
	}
	// Rollout must not classify a server-recorded conversation as newly created.
	// Run this before context admission can register the current request.
	var legacy ContextSummarySession
	legacyID := contextSummaryKey(strconv.Itoa(userID), sessionID)
	err = db.WithContext(ctx).Select("id").Where("id = ? AND owner_user_id = ?", legacyID, userID).Take(&legacy).Error
	if err == nil {
		if err = db.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&SessionCreationIdentity{ID: id, UserID: userID}).Error; err != nil {
			return decision, err
		}
		decision.Allowed, decision.Existing = true, true
		return decision, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return decision, err
	}
	err = db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// INSERT/UPDATE serializes one user's admission across replicas. It also
		// obtains SQLite's write lock before any transaction reads.
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&SessionCreationQuota{UserID: userID}).Error; err != nil {
			return err
		}
		if err := tx.Model(&SessionCreationQuota{}).Where("user_id = ?", userID).UpdateColumn("revision", gorm.Expr("revision + 1")).Error; err != nil {
			return err
		}
		err := tx.Where("id = ?", id).Take(&existing).Error
		if err == nil {
			decision.Allowed, decision.Existing = true, true
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		var quota SessionCreationQuota
		if err := tx.Where("user_id = ?", userID).Take(&quota).Error; err != nil {
			return err
		}
		if quota.BlockedUntil > now.UnixMilli() {
			decision.BlockedUntil = quota.BlockedUntil
			decision.RetryAfterSeconds = (quota.BlockedUntil - now.UnixMilli() + 999) / 1000
			return nil
		}
		if err := tx.Model(&SessionCreationIdentity{}).Where("user_id = ? AND created_at > ?", userID, now.Add(-SessionCreationWindow).UnixMilli()).Count(&decision.Used).Error; err != nil {
			return err
		}
		if decision.Used >= int64(limit) {
			decision.BlockedUntil = now.Add(SessionCreationCooldown).UnixMilli()
			decision.RetryAfterSeconds = int64(SessionCreationCooldown / time.Second)
			// A rejected new session commits its cooldown; retries never extend it.
			return tx.Model(&SessionCreationQuota{}).Where("user_id = ?", userID).UpdateColumn("blocked_until", decision.BlockedUntil).Error
		}
		if err := tx.Create(&SessionCreationIdentity{ID: id, UserID: userID, CreatedAt: now.UnixMilli()}).Error; err != nil {
			return err
		}
		decision.Allowed = true
		decision.Used++
		return nil
	})
	return decision, err
}
