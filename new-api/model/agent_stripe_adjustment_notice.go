package model

import (
	"errors"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

const (
	AgentStripeAdjustmentObjectRefund  = "refund"
	AgentStripeAdjustmentObjectDispute = "dispute"
	AgentStripeAdjustmentPlatformScope = "platform"
	AgentStripeAdjustmentAPIVersion    = "2025-02-24.acacia"

	AgentStripeAdjustmentNoticePending  = "pending"
	AgentStripeAdjustmentNoticeResolved = "resolved"
	AgentStripeAdjustmentNoticeBlocked  = "blocked"
)

var ErrAgentStripeAdjustmentNoticeLeaseLost = errors.New("agent Stripe adjustment notice lease was lost")

// AgentStripeAdjustmentNotice is the durable boundary between a verified
// Stripe webhook and provider-API accounting. The webhook stores identifiers
// only; monetary facts are fetched later from Refund/Dispute and their
// BalanceTransaction objects.
type AgentStripeAdjustmentNotice struct {
	ID                   int64  `json:"id" gorm:"primaryKey;autoIncrement"`
	StripeEventID        string `json:"stripe_event_id" gorm:"type:varchar(128);not null;uniqueIndex"`
	ProviderAccountScope string `json:"provider_account_scope" gorm:"type:varchar(128);not null"`
	StripeEventAccount   string `json:"stripe_event_account" gorm:"type:varchar(128);not null"`
	StripeAPIVersion     string `json:"stripe_api_version" gorm:"type:varchar(32);not null"`
	Livemode             bool   `json:"livemode" gorm:"not null"`
	ObjectType           string `json:"object_type" gorm:"type:varchar(16);not null;index:idx_agent_stripe_adjustment_ready,priority:2"`
	ObjectID             string `json:"object_id" gorm:"type:varchar(128);not null;index"`
	EventType            string `json:"event_type" gorm:"type:varchar(64);not null"`
	OccurredAt           string `json:"occurred_at" gorm:"type:varchar(40);not null;index"`
	Status               string `json:"status" gorm:"type:varchar(16);not null;index:idx_agent_stripe_adjustment_ready,priority:1"`
	Attempts             int    `json:"attempts" gorm:"not null"`
	NextAttemptAt        int64  `json:"next_attempt_at" gorm:"not null;index:idx_agent_stripe_adjustment_ready,priority:3"`
	LockedBy             string `json:"locked_by" gorm:"type:varchar(128);not null"`
	LockedUntil          int64  `json:"locked_until" gorm:"not null;index:idx_agent_stripe_adjustment_ready,priority:4"`
	LastError            string `json:"last_error" gorm:"type:varchar(512);not null"`
	CreatedAt            int64  `json:"created_at" gorm:"not null;index"`
	ResolvedAt           int64  `json:"resolved_at" gorm:"not null"`
}

func (AgentStripeAdjustmentNotice) TableName() string {
	return "agent_stripe_adjustment_notices"
}

func RecordAgentStripeAdjustmentNotice(eventID, objectType, objectID, eventType string, occurredAt time.Time) error {
	return RecordAgentStripeAdjustmentNoticeFromEvent(
		eventID, objectType, objectID, eventType, AgentStripeAdjustmentPlatformScope,
		"", AgentStripeAdjustmentAPIVersion, false, occurredAt,
	)
}

func RecordAgentStripeAdjustmentNoticeFromEvent(
	eventID, objectType, objectID, eventType, accountScope, eventAccount, apiVersion string,
	livemode bool,
	occurredAt time.Time,
) error {
	eventID, objectID = strings.TrimSpace(eventID), strings.TrimSpace(objectID)
	objectType, eventType = strings.TrimSpace(objectType), strings.TrimSpace(eventType)
	accountScope, eventAccount, apiVersion = strings.TrimSpace(accountScope), strings.TrimSpace(eventAccount), strings.TrimSpace(apiVersion)
	if !validProviderReference(eventID) || !validProviderReference(objectID) ||
		accountScope != AgentStripeAdjustmentPlatformScope || eventAccount != "" || apiVersion != AgentStripeAdjustmentAPIVersion ||
		(objectType != AgentStripeAdjustmentObjectRefund && objectType != AgentStripeAdjustmentObjectDispute) ||
		!strings.HasPrefix(eventType, objectType+".") && !(objectType == AgentStripeAdjustmentObjectDispute && strings.HasPrefix(eventType, "charge.dispute.")) {
		return errors.New("Stripe adjustment notice identity is invalid")
	}
	occurredAt = occurredAt.UTC().Truncate(time.Microsecond)
	if occurredAt.IsZero() || occurredAt.After(time.Now().UTC().Add(10*time.Minute)) {
		return errors.New("Stripe adjustment notice timestamp is invalid")
	}
	now := common.GetTimestamp()
	row := AgentStripeAdjustmentNotice{
		StripeEventID: eventID, ProviderAccountScope: accountScope, StripeEventAccount: eventAccount,
		StripeAPIVersion: apiVersion, Livemode: livemode, ObjectType: objectType, ObjectID: objectID,
		EventType: eventType, OccurredAt: utcMicrosecondText(occurredAt),
		Status: AgentStripeAdjustmentNoticePending, NextAttemptAt: now, CreatedAt: now,
	}
	result := DB.Create(&row)
	if result.Error == nil {
		return requeueBlockedAgentStripeAdjustmentNotices(objectType, objectID, now)
	}
	var existing AgentStripeAdjustmentNotice
	if err := DB.Where("stripe_event_id = ?", eventID).First(&existing).Error; err == nil &&
		existing.ProviderAccountScope == row.ProviderAccountScope && existing.StripeEventAccount == row.StripeEventAccount &&
		existing.StripeAPIVersion == row.StripeAPIVersion && existing.Livemode == row.Livemode &&
		existing.ObjectType == row.ObjectType && existing.ObjectID == row.ObjectID &&
		existing.EventType == row.EventType && existing.OccurredAt == row.OccurredAt {
		return requeueBlockedAgentStripeAdjustmentNotices(objectType, objectID, now)
	}
	return result.Error
}

// A later Stripe lifecycle event can change a blocked refund/dispute object.
// Requeue every notice for the same object so the API worker evaluates the
// current provider state instead of freezing an obsolete webhook snapshot.
func requeueBlockedAgentStripeAdjustmentNotices(objectType, objectID string, now int64) error {
	return DB.Model(&AgentStripeAdjustmentNotice{}).
		Where("object_type = ? AND object_id = ? AND status = ?", objectType, objectID, AgentStripeAdjustmentNoticeBlocked).
		Updates(map[string]any{
			"status": AgentStripeAdjustmentNoticePending, "next_attempt_at": now,
			"locked_by": "", "locked_until": 0, "last_error": "", "resolved_at": 0,
		}).Error
}

func ClaimAgentStripeAdjustmentNotices(workerID string, limit int, leaseDuration time.Duration) ([]*AgentStripeAdjustmentNotice, error) {
	workerID = strings.TrimSpace(workerID)
	if workerID == "" || len(workerID) > 128 || leaseDuration < 5*time.Second || leaseDuration > 10*time.Minute {
		return nil, errors.New("Stripe adjustment notice lease is invalid")
	}
	if limit < 1 {
		limit = 1
	}
	if limit > 50 {
		limit = 50
	}
	now := common.GetTimestamp()
	leaseSeconds := int64((leaseDuration + time.Second - 1) / time.Second)
	var ids []int64
	if err := DB.Model(&AgentStripeAdjustmentNotice{}).
		Where("status = ? AND next_attempt_at <= ? AND locked_until <= ?", AgentStripeAdjustmentNoticePending, now, now).
		Order("id asc").Limit(limit).Pluck("id", &ids).Error; err != nil {
		return nil, err
	}
	claimed := make([]*AgentStripeAdjustmentNotice, 0, len(ids))
	for _, id := range ids {
		result := DB.Model(&AgentStripeAdjustmentNotice{}).
			Where("id = ? AND status = ? AND next_attempt_at <= ? AND locked_until <= ?", id, AgentStripeAdjustmentNoticePending, now, now).
			Updates(map[string]any{"locked_by": workerID, "locked_until": now + leaseSeconds, "attempts": gorm.Expr("attempts + 1")})
		if result.Error != nil {
			return nil, result.Error
		}
		if result.RowsAffected != 1 {
			continue
		}
		var row AgentStripeAdjustmentNotice
		if err := DB.First(&row, id).Error; err != nil {
			return nil, err
		}
		claimed = append(claimed, &row)
	}
	return claimed, nil
}

func ResolveAgentStripeAdjustmentNotice(id int64, workerID string, attempts int) error {
	return finishAgentStripeAdjustmentNotice(id, workerID, attempts, AgentStripeAdjustmentNoticeResolved, "")
}

func BlockAgentStripeAdjustmentNotice(id int64, workerID string, attempts int, reason string) error {
	return finishAgentStripeAdjustmentNotice(id, workerID, attempts, AgentStripeAdjustmentNoticeBlocked, reason)
}

func finishAgentStripeAdjustmentNotice(id int64, workerID string, attempts int, status, reason string) error {
	workerID = strings.TrimSpace(workerID)
	reason = strings.Join(strings.Fields(reason), " ")
	if id <= 0 || workerID == "" || attempts < 1 ||
		(status != AgentStripeAdjustmentNoticeResolved && status != AgentStripeAdjustmentNoticeBlocked) {
		return errors.New("Stripe adjustment notice completion lease is invalid")
	}
	if len(reason) > 512 {
		reason = reason[:512]
	}
	now := common.GetTimestamp()
	result := DB.Model(&AgentStripeAdjustmentNotice{}).Where(
		"id = ? AND status = ? AND locked_by = ? AND locked_until > ? AND attempts = ?",
		id, AgentStripeAdjustmentNoticePending, workerID, now, attempts,
	).Updates(map[string]any{
		"status": status, "next_attempt_at": 0, "locked_by": "", "locked_until": 0,
		"last_error": reason, "resolved_at": now,
	})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrAgentStripeAdjustmentNoticeLeaseLost
	}
	return nil
}

func MarkAgentStripeAdjustmentNoticeRetry(id int64, workerID string, attempts int, cause string) error {
	workerID = strings.TrimSpace(workerID)
	cause = strings.Join(strings.Fields(cause), " ")
	if id <= 0 || workerID == "" || attempts < 1 {
		return errors.New("Stripe adjustment notice retry lease is invalid")
	}
	if len(cause) > 512 {
		cause = cause[:512]
	}
	now := common.GetTimestamp()
	result := DB.Model(&AgentStripeAdjustmentNotice{}).Where(
		"id = ? AND status = ? AND locked_by = ? AND locked_until > ? AND attempts = ?",
		id, AgentStripeAdjustmentNoticePending, workerID, now, attempts,
	).Updates(map[string]any{
		"next_attempt_at": now + agentPaymentReconciliationRetryDelay(attempts),
		"locked_by":       "", "locked_until": 0, "last_error": cause,
	})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrAgentStripeAdjustmentNoticeLeaseLost
	}
	return nil
}
