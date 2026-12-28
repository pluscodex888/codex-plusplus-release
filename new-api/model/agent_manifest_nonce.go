package model

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"time"
)

// AgentManifestNonce is the durable replay barrier shared by every instance
// serving the internal manifest API. Raw nonces are not retained.
type AgentManifestNonce struct {
	ReplayKey  string `json:"-" gorm:"type:char(64);primaryKey"`
	AppID      string `json:"-" gorm:"type:varchar(64);not null;index"`
	KeyVersion string `json:"-" gorm:"type:varchar(32);not null"`
	NonceHash  string `json:"-" gorm:"type:char(64);not null"`
	UsedAt     int64  `json:"-" gorm:"not null"`
	ExpiresAt  int64  `json:"-" gorm:"not null;index"`
}

func (AgentManifestNonce) TableName() string { return "agent_manifest_nonces" }

func ConsumeAgentManifestNonce(appID, keyVersion, nonce string, now time.Time, retention time.Duration) error {
	if DB == nil || strings.TrimSpace(appID) == "" || strings.TrimSpace(keyVersion) == "" ||
		len(nonce) != 48 || retention < time.Minute {
		return errors.New("agent manifest nonce input is invalid")
	}
	nowUnix := now.UTC().Unix()
	_ = DB.Where("expires_at <= ?", nowUnix).Delete(&AgentManifestNonce{}).Error
	nonceHash := sha256.Sum256([]byte(nonce))
	replayMaterial := strings.Join([]string{appID, keyVersion, nonce}, "\n")
	replayHash := sha256.Sum256([]byte(replayMaterial))
	row := &AgentManifestNonce{
		ReplayKey: hex.EncodeToString(replayHash[:]), AppID: appID, KeyVersion: keyVersion,
		NonceHash: hex.EncodeToString(nonceHash[:]), UsedAt: nowUnix,
		ExpiresAt: now.Add(retention).UTC().Unix(),
	}
	if err := DB.Create(row).Error; err != nil {
		return err
	}
	return nil
}

func MarkAgentPaymentPeriodWarning(id int64, horizon time.Duration, now time.Time) (bool, error) {
	if id <= 0 || (horizon != time.Hour && horizon != 24*time.Hour) {
		return false, errors.New("agent period warning input is invalid")
	}
	column := "warning_60_at"
	if horizon == 24*time.Hour {
		column = "warning_24_at"
	}
	result := DB.Model(&AgentPaymentPeriodCloseState{}).
		Where("id = ? AND status = ? AND "+column+" = ?", id, AgentPaymentPeriodStatusOpen, 0).
		Update(column, now.UTC().Unix())
	return result.RowsAffected == 1, result.Error
}
