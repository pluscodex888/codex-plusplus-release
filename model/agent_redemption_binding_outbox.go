package model

import (
	"errors"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

const (
	AgentRedemptionCodePrefix = "AGC-"
	agentRedemptionAlphabet   = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	agentRedemptionRandomSize = 24

	AgentRedemptionBindingStatusPending = "pending"
	AgentRedemptionBindingStatusSending = "sending"
	AgentRedemptionBindingStatusSent    = "sent"
)

func IsAgentRedemptionCode(value string) bool {
	if len(value) != len(AgentRedemptionCodePrefix)+agentRedemptionRandomSize ||
		!strings.HasPrefix(value, AgentRedemptionCodePrefix) {
		return false
	}
	for _, character := range value[len(AgentRedemptionCodePrefix):] {
		if !strings.ContainsRune(agentRedemptionAlphabet, character) {
			return false
		}
	}
	return true
}

// AgentRedemptionBindingOutbox is committed in the same transaction as the
// gift quota and redemption state. This prevents a transient AgentSystem
// outage from losing the permanent first-parent binding notification.
type AgentRedemptionBindingOutbox struct {
	ID             int64  `json:"id" gorm:"primaryKey;autoIncrement"`
	RedemptionID   int    `json:"redemption_id" gorm:"not null;uniqueIndex"`
	UserID         int    `json:"user_id" gorm:"not null;index"`
	AccountID      string `json:"account_id" gorm:"type:varchar(128);not null"`
	RedemptionCode string `json:"redemption_code" gorm:"type:varchar(64);not null"`
	Status         string `json:"status" gorm:"type:varchar(16);not null;index:idx_agent_redemption_binding_ready,priority:1"`
	Attempts       int    `json:"attempts" gorm:"not null"`
	AvailableAt    int64  `json:"available_at" gorm:"not null;index:idx_agent_redemption_binding_ready,priority:2"`
	LockedBy       string `json:"locked_by" gorm:"type:varchar(128);not null"`
	LockedUntil    int64  `json:"locked_until" gorm:"not null;index"`
	LastError      string `json:"last_error" gorm:"type:varchar(512);not null"`
	CreatedAt      int64  `json:"created_at" gorm:"not null;index"`
	RedeemedAt     int64  `json:"redeemed_at" gorm:"not null;index"`
	DeliveredAt    int64  `json:"delivered_at" gorm:"not null"`
}

func (AgentRedemptionBindingOutbox) TableName() string {
	return "agent_redemption_binding_outboxes"
}

func ClaimAgentRedemptionBindingOutbox(workerID string, limit int, leaseDuration time.Duration) ([]*AgentRedemptionBindingOutbox, error) {
	workerID = strings.TrimSpace(workerID)
	if workerID == "" || len(workerID) > 128 {
		return nil, errors.New("agent redemption binding worker id is invalid")
	}
	if limit < 1 {
		limit = 1
	}
	if limit > 50 {
		limit = 50
	}
	if leaseDuration < 5*time.Second || leaseDuration > 10*time.Minute {
		return nil, errors.New("agent redemption binding lease duration is invalid")
	}

	now := common.GetTimestamp()
	if err := DB.Model(&AgentRedemptionBindingOutbox{}).
		Where("status = ? AND locked_until < ?", AgentRedemptionBindingStatusSending, now).
		Updates(map[string]any{
			"status": AgentRedemptionBindingStatusPending, "available_at": now,
			"locked_by": "", "locked_until": 0,
		}).Error; err != nil {
		return nil, err
	}

	var candidateIDs []int64
	if err := DB.Model(&AgentRedemptionBindingOutbox{}).
		Where("status = ? AND available_at <= ?", AgentRedemptionBindingStatusPending, now).
		Order("id asc").Limit(limit*3).Pluck("id", &candidateIDs).Error; err != nil {
		return nil, err
	}

	claimed := make([]*AgentRedemptionBindingOutbox, 0, limit)
	lockUntil := now + int64(leaseDuration/time.Second)
	for _, id := range candidateIDs {
		result := DB.Model(&AgentRedemptionBindingOutbox{}).
			Where("id = ? AND status = ? AND available_at <= ?", id, AgentRedemptionBindingStatusPending, now).
			Updates(map[string]any{
				"status": AgentRedemptionBindingStatusSending, "attempts": gorm.Expr("attempts + 1"),
				"locked_by": workerID, "locked_until": lockUntil,
			})
		if result.Error != nil {
			return nil, result.Error
		}
		if result.RowsAffected == 0 {
			continue
		}
		var row AgentRedemptionBindingOutbox
		if err := DB.Where("id = ? AND status = ? AND locked_by = ?", id, AgentRedemptionBindingStatusSending, workerID).First(&row).Error; err != nil {
			return nil, err
		}
		claimed = append(claimed, &row)
		if len(claimed) == limit {
			break
		}
	}
	return claimed, nil
}

func MarkAgentRedemptionBindingDelivered(id int64, workerID string) error {
	return MarkAgentRedemptionBindingConfirmed(id, workerID, 0)
}

// firstActivatedAt must come from an authoritative successful first binding,
// not HTTP delivery alone. Zero acknowledges delivery without eligibility.
func MarkAgentRedemptionBindingConfirmed(id int64, workerID string, firstActivatedAt int64) error {
	now := common.GetTimestamp()
	return DB.Transaction(func(tx *gorm.DB) error {
		var row AgentRedemptionBindingOutbox
		if err := tx.Where("id = ? AND status = ? AND locked_by = ? AND locked_until >= ?", id, AgentRedemptionBindingStatusSending, workerID, now).First(&row).Error; err != nil {
			return err
		}
		result := tx.Model(&AgentRedemptionBindingOutbox{}).
			Where("id = ? AND status = ? AND locked_by = ? AND locked_until >= ?", id, AgentRedemptionBindingStatusSending, workerID, now).
			Updates(map[string]any{
				"status": AgentRedemptionBindingStatusSent, "delivered_at": now,
				"locked_by": "", "locked_until": 0, "last_error": "",
			})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return errors.New("agent redemption binding delivery lease was lost")
		}
		if firstActivatedAt > 0 {
			if firstActivatedAt > now {
				return errors.New("agent activation time is in the future")
			}
			if err := recordNewcomerRechargeEligibilityTx(tx, &row, firstActivatedAt); err != nil {
				return err
			}
		}
		return nil
	})
}

func MarkAgentRedemptionBindingRetry(id int64, workerID string, attempts int, deliveryError string) error {
	if attempts < 1 {
		attempts = 1
	}
	shift := attempts - 1
	if shift > 10 {
		shift = 10
	}
	delay := int64(2 * (1 << shift))
	if delay > 3600 {
		delay = 3600
	}
	deliveryError = strings.Join(strings.Fields(deliveryError), " ")
	if len(deliveryError) > 512 {
		deliveryError = deliveryError[:512]
	}
	result := DB.Model(&AgentRedemptionBindingOutbox{}).
		Where("id = ? AND status = ? AND locked_by = ?", id, AgentRedemptionBindingStatusSending, workerID).
		Updates(map[string]any{
			"status": AgentRedemptionBindingStatusPending, "available_at": common.GetTimestamp() + delay,
			"locked_by": "", "locked_until": 0, "last_error": deliveryError,
		})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return errors.New("agent redemption binding delivery lease was lost")
	}
	return nil
}
