package model

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	agentPaymentOrderSequenceName = "agent_payment_order_change_v1"
	agentEventSourceSequenceName  = "agent_event_source_v1"

	AgentPaymentPeriodCloseReservationStatusReserved = "reserved"
	AgentPaymentPeriodCloseReservationStatusEmitted  = "emitted"

	// AgentOutboxSequenceKind is part of the reconciliation wire contract.
	// Values are allocated by a transactional counter and never from a table
	// identity, so a rolled-back business transaction does not consume one.
	AgentOutboxSequenceKind = "dedicated_contiguous_agent_event_v1"
)

// AgentAccountingSequence is a named transactional counter. Both the order
// change log and the integration event stream use this primitive, but they are
// deliberately separate watermarks.
type AgentAccountingSequence struct {
	Name      string `json:"name" gorm:"type:varchar(64);primaryKey"`
	Value     int64  `json:"value" gorm:"not null"`
	UpdatedAt int64  `json:"updated_at" gorm:"not null"`
}

func (AgentAccountingSequence) TableName() string { return "agent_accounting_sequences" }

// AgentPaymentOrderSequence proves the source-side order/change watermark.
// Pending fee reconciliation is still an authoritative order fact and gets an
// order sequence, even though it must not get an integration-event sequence.
type AgentPaymentOrderSequence struct {
	ID         int64  `json:"id" gorm:"primaryKey;autoIncrement:false"`
	BusinessID string `json:"business_id" gorm:"type:varchar(96);not null;uniqueIndex"`
	ChangeType string `json:"change_type" gorm:"type:varchar(64);not null"`
	CreatedAt  int64  `json:"created_at" gorm:"not null;index"`
}

func (AgentPaymentOrderSequence) TableName() string { return "agent_payment_order_sequences" }

// AgentPaymentSourceSequence is the dedicated, gap-free integration-event
// sequence. Every row has exactly one matching outbox row. It is not an
// AUTO_INCREMENT alias and it is not allocated for gross-only pending facts.
type AgentPaymentSourceSequence struct {
	ID        int64  `json:"id" gorm:"primaryKey;autoIncrement:false"`
	EventID   string `json:"event_id" gorm:"type:varchar(64);not null;uniqueIndex"`
	EventType string `json:"event_type" gorm:"type:varchar(64);not null"`
	CreatedAt int64  `json:"created_at" gorm:"not null;index"`
}

func (AgentPaymentSourceSequence) TableName() string { return "agent_payment_source_sequences" }

// AgentPaymentPeriodCloseReservation permanently owns the next dedicated
// source sequence at a Beijing-month boundary. A later month's business event
// may be allocated after the reservation, but the reserved sequence can only
// be consumed by that month's period.closed event.
type AgentPaymentPeriodCloseReservation struct {
	Period         string `json:"period" gorm:"type:char(7);primaryKey"`
	CutoffAt       string `json:"cutoff_at" gorm:"type:varchar(40);not null"`
	SourceSequence int64  `json:"source_sequence" gorm:"not null;uniqueIndex"`
	Status         string `json:"status" gorm:"type:varchar(16);not null;index"`
	EventID        string `json:"event_id" gorm:"type:varchar(64);not null"`
	OutboxID       int64  `json:"outbox_id" gorm:"not null"`
	CreatedAt      int64  `json:"created_at" gorm:"not null"`
	UpdatedAt      int64  `json:"updated_at" gorm:"not null"`
	EmittedAt      int64  `json:"emitted_at" gorm:"not null"`
}

func (AgentPaymentPeriodCloseReservation) TableName() string {
	return "agent_payment_period_close_reservations"
}

func lockAgentAccountingSequenceTx(tx *gorm.DB, name string, now int64) (*AgentAccountingSequence, error) {
	if tx == nil || strings.TrimSpace(name) == "" {
		return nil, errors.New("agent accounting sequence transaction or name is invalid")
	}
	seed := &AgentAccountingSequence{Name: name, UpdatedAt: now}
	if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(seed).Error; err != nil {
		return nil, err
	}
	var row AgentAccountingSequence
	query := tx.Where("name = ?", name)
	if tx.Dialector.Name() != "sqlite" {
		query = query.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	if err := query.First(&row).Error; err != nil {
		return nil, err
	}
	if row.Value < 0 {
		return nil, errors.New("agent accounting sequence is corrupt")
	}
	return &row, nil
}

func nextAgentAccountingSequenceTx(tx *gorm.DB, name string, now int64) (int64, error) {
	row, err := lockAgentAccountingSequenceTx(tx, name, now)
	if err != nil {
		return 0, err
	}
	return advanceAgentAccountingSequenceTx(tx, row, now)
}

func advanceAgentAccountingSequenceTx(tx *gorm.DB, row *AgentAccountingSequence, now int64) (int64, error) {
	if tx == nil || row == nil || strings.TrimSpace(row.Name) == "" || row.Value < 0 {
		return 0, errors.New("agent accounting sequence is invalid")
	}
	if row.Value == int64(^uint64(0)>>1) {
		return 0, errors.New("agent accounting sequence exhausted")
	}
	next := row.Value + 1
	result := tx.Model(&AgentAccountingSequence{}).
		Where("name = ? AND value = ?", row.Name, row.Value).
		Updates(map[string]any{"value": next, "updated_at": now})
	if result.Error != nil {
		return 0, result.Error
	}
	if result.RowsAffected != 1 {
		return 0, errors.New("agent accounting sequence compare-and-swap was lost")
	}
	row.Value, row.UpdatedAt = next, now
	return next, nil
}

func allocateAgentPaymentOrderSequenceTx(tx *gorm.DB, businessID, changeType string, now int64) (int64, error) {
	businessID = strings.TrimSpace(businessID)
	changeType = strings.TrimSpace(changeType)
	if tx == nil || businessID == "" || len(businessID) > 96 || changeType == "" || len(changeType) > 64 {
		return 0, errors.New("agent payment order sequence identity is invalid")
	}
	var existing AgentPaymentOrderSequence
	lookup := tx.Where("business_id = ?", businessID).First(&existing).Error
	if lookup == nil {
		if existing.ChangeType != changeType || existing.ID <= 0 {
			return 0, errors.New("agent payment order sequence identity conflicts")
		}
		return existing.ID, nil
	}
	if !errors.Is(lookup, gorm.ErrRecordNotFound) {
		return 0, lookup
	}
	next, err := nextAgentAccountingSequenceTx(tx, agentPaymentOrderSequenceName, now)
	if err != nil {
		return 0, err
	}
	row := &AgentPaymentOrderSequence{ID: next, BusinessID: businessID, ChangeType: changeType, CreatedAt: now}
	if err := tx.Create(row).Error; err != nil {
		return 0, fmt.Errorf("insert agent payment order sequence: %w", err)
	}
	return next, nil
}

func allocateAgentPaymentSourceSequenceTx(tx *gorm.DB, eventID, eventType string, now int64) (int64, error) {
	eventID = strings.TrimSpace(eventID)
	eventType = strings.TrimSpace(eventType)
	if tx == nil || eventID == "" || len(eventID) > 64 || eventType == "" || len(eventType) > 64 {
		return 0, errors.New("agent event source sequence identity is invalid")
	}
	var existing AgentPaymentSourceSequence
	lookup := tx.Where("event_id = ?", eventID).First(&existing).Error
	if lookup == nil {
		if existing.EventType != eventType || existing.ID <= 0 {
			return 0, errors.New("agent event source sequence identity conflicts")
		}
		return existing.ID, nil
	}
	if !errors.Is(lookup, gorm.ErrRecordNotFound) {
		return 0, lookup
	}
	next, err := nextAgentAccountingSequenceTx(tx, agentEventSourceSequenceName, now)
	if err != nil {
		return 0, err
	}
	row := &AgentPaymentSourceSequence{ID: next, EventID: eventID, EventType: eventType, CreatedAt: now}
	if err := tx.Create(row).Error; err != nil {
		return 0, fmt.Errorf("insert agent event source sequence: %w", err)
	}
	return next, nil
}

// allocateAgentPaymentSourceSequenceForEventTx reserves every missing close
// fence through the month preceding occurredAt before allocating the business
// event. A backdated event cannot cross a later fence.
func allocateAgentPaymentSourceSequenceForEventTx(
	tx *gorm.DB,
	eventID string,
	eventType string,
	occurredAt time.Time,
	now int64,
) (int64, error) {
	if tx == nil || occurredAt.IsZero() {
		return 0, errors.New("agent event source sequence occurrence is invalid")
	}
	var existing AgentPaymentSourceSequence
	lookup := tx.Where("event_id = ?", strings.TrimSpace(eventID)).First(&existing).Error
	if lookup == nil {
		if existing.EventType != strings.TrimSpace(eventType) || existing.ID <= 0 {
			return 0, errors.New("agent event source sequence identity conflicts")
		}
		return existing.ID, nil
	}
	if !errors.Is(lookup, gorm.ErrRecordNotFound) {
		return 0, lookup
	}

	targetPeriod, err := agentPaymentPreviousPeriod(occurredAt)
	if err != nil {
		return 0, err
	}
	counter, err := lockAgentAccountingSequenceTx(tx, agentEventSourceSequenceName, now)
	if err != nil {
		return 0, err
	}
	reservation, err := reserveAgentPaymentPeriodClosesThroughLockedTx(tx, counter, targetPeriod, now)
	if err != nil {
		return 0, err
	}
	var latest AgentPaymentPeriodCloseReservation
	query := tx.Order("period desc")
	if tx.Dialector.Name() != "sqlite" {
		query = query.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	if err := query.First(&latest).Error; err != nil {
		return 0, err
	}
	if reservation == nil || latest.Period != targetPeriod || latest.SourceSequence != reservation.SourceSequence {
		return 0, fmt.Errorf("%w: event month is already fenced by a later period close", ErrAgentPaymentPeriodConflict)
	}
	next, err := advanceAgentAccountingSequenceTx(tx, counter, now)
	if err != nil {
		return 0, err
	}
	row := &AgentPaymentSourceSequence{
		ID: next, EventID: strings.TrimSpace(eventID), EventType: strings.TrimSpace(eventType), CreatedAt: now,
	}
	if row.EventID == "" || len(row.EventID) > 64 || row.EventType == "" || len(row.EventType) > 64 {
		return 0, errors.New("agent event source sequence identity is invalid")
	}
	if err := tx.Create(row).Error; err != nil {
		return 0, fmt.Errorf("insert agent event source sequence: %w", err)
	}
	return next, nil
}

func reserveAgentPaymentPeriodCloseThroughTx(tx *gorm.DB, period string, now int64) (*AgentPaymentPeriodCloseReservation, error) {
	counter, err := lockAgentAccountingSequenceTx(tx, agentEventSourceSequenceName, now)
	if err != nil {
		return nil, err
	}
	return reserveAgentPaymentPeriodClosesThroughLockedTx(tx, counter, period, now)
}

func reserveAgentPaymentPeriodClosesThroughLockedTx(
	tx *gorm.DB,
	counter *AgentAccountingSequence,
	targetPeriod string,
	now int64,
) (*AgentPaymentPeriodCloseReservation, error) {
	targetPeriod, _, _, err := agentPaymentPeriodBounds(targetPeriod)
	if err != nil {
		return nil, err
	}
	var target AgentPaymentPeriodCloseReservation
	query := tx.Where("period = ?", targetPeriod)
	if tx.Dialector.Name() != "sqlite" {
		query = query.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	lookup := query.First(&target).Error
	if lookup == nil {
		if err := validateAgentPaymentPeriodCloseReservation(&target); err != nil {
			return nil, err
		}
		return &target, nil
	}
	if !errors.Is(lookup, gorm.ErrRecordNotFound) {
		return nil, lookup
	}

	location, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		return nil, err
	}
	targetStart, err := time.ParseInLocation("2006-01", targetPeriod, location)
	if err != nil {
		return nil, err
	}
	cursor := targetStart
	var latest AgentPaymentPeriodCloseReservation
	latestQuery := tx.Order("period desc")
	if tx.Dialector.Name() != "sqlite" {
		latestQuery = latestQuery.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	latestLookup := latestQuery.First(&latest).Error
	if latestLookup == nil {
		if err := validateAgentPaymentPeriodCloseReservation(&latest); err != nil {
			return nil, err
		}
		latestStart, parseErr := time.ParseInLocation("2006-01", latest.Period, location)
		if parseErr != nil {
			return nil, ErrAgentPaymentPeriodConflict
		}
		cursor = latestStart.AddDate(0, 1, 0)
		if cursor.After(targetStart) {
			return nil, fmt.Errorf("%w: close reservation history skips period %s", ErrAgentPaymentPeriodConflict, targetPeriod)
		}
	} else if !errors.Is(latestLookup, gorm.ErrRecordNotFound) {
		return nil, latestLookup
	}

	for !cursor.After(targetStart) {
		period := cursor.Format("2006-01")
		if err := agentPaymentPeriodReservationReadyTx(tx, period); err != nil {
			return nil, err
		}
		sequence, err := advanceAgentAccountingSequenceTx(tx, counter, now)
		if err != nil {
			return nil, err
		}
		_, _, cutoff, err := agentPaymentPeriodBounds(period)
		if err != nil {
			return nil, err
		}
		reservation := &AgentPaymentPeriodCloseReservation{
			Period: period, CutoffAt: utcMicrosecondText(cutoff), SourceSequence: sequence,
			Status: AgentPaymentPeriodCloseReservationStatusReserved, CreatedAt: now, UpdatedAt: now,
		}
		if err := tx.Create(reservation).Error; err != nil {
			return nil, fmt.Errorf("insert agent period close reservation %s: %w", period, err)
		}
		if period == targetPeriod {
			target = *reservation
		}
		cursor = cursor.AddDate(0, 1, 0)
	}
	if err := validateAgentPaymentPeriodCloseReservation(&target); err != nil {
		return nil, err
	}
	return &target, nil
}

func agentPaymentPeriodReservationReadyTx(tx *gorm.DB, period string) error {
	_, start, cutoff, err := agentPaymentPeriodBounds(period)
	if err != nil {
		return err
	}
	startText, cutoffText := utcMicrosecondText(start), utcMicrosecondText(cutoff)
	var pendingPayments int64
	if err := tx.Model(&AgentPaymentReconciliation{}).
		Where("paid_at >= ? AND paid_at <= ? AND status <> ?", startText, cutoffText, AgentPaymentReconciliationStatusOutboxReady).
		Count(&pendingPayments).Error; err != nil {
		return err
	}
	var pendingAdjustments int64
	if err := tx.Model(&AgentPaymentAdjustment{}).
		Where("adjusted_at >= ? AND adjusted_at <= ? AND status <> ?", startText, cutoffText, AgentPaymentAdjustmentStatusOutboxReady).
		Count(&pendingAdjustments).Error; err != nil {
		return err
	}
	if pendingPayments != 0 || pendingAdjustments != 0 {
		return fmt.Errorf("%w: period %s has %d pending payments and %d pending adjustments",
			ErrAgentPaymentPeriodNotReady, period, pendingPayments, pendingAdjustments)
	}
	return nil
}

func agentPaymentPreviousPeriod(occurredAt time.Time) (string, error) {
	location, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		return "", err
	}
	local := occurredAt.UTC().In(location)
	month := time.Date(local.Year(), local.Month(), 1, 0, 0, 0, 0, location)
	return month.AddDate(0, -1, 0).Format("2006-01"), nil
}

func validateAgentPaymentPeriodCloseReservation(row *AgentPaymentPeriodCloseReservation) error {
	if row == nil || row.SourceSequence <= 0 ||
		(row.Status != AgentPaymentPeriodCloseReservationStatusReserved && row.Status != AgentPaymentPeriodCloseReservationStatusEmitted) {
		return ErrAgentPaymentPeriodConflict
	}
	period, _, cutoff, err := agentPaymentPeriodBounds(row.Period)
	if err != nil || period != row.Period || row.CutoffAt != utcMicrosecondText(cutoff) {
		return ErrAgentPaymentPeriodConflict
	}
	if row.Status == AgentPaymentPeriodCloseReservationStatusReserved &&
		(row.EventID != "" || row.OutboxID != 0 || row.EmittedAt != 0) {
		return ErrAgentPaymentPeriodConflict
	}
	if row.Status == AgentPaymentPeriodCloseReservationStatusEmitted &&
		(row.EventID == "" || row.OutboxID <= 0 || row.EmittedAt <= 0) {
		return ErrAgentPaymentPeriodConflict
	}
	return nil
}

func bindAgentPaymentPeriodCloseReservationTx(
	tx *gorm.DB,
	reservation *AgentPaymentPeriodCloseReservation,
	eventID string,
	now int64,
) error {
	if tx == nil || reservation == nil || reservation.Status != AgentPaymentPeriodCloseReservationStatusReserved {
		return ErrAgentPaymentPeriodConflict
	}
	if err := validateAgentPaymentPeriodCloseReservation(reservation); err != nil {
		return err
	}
	mapping := &AgentPaymentSourceSequence{
		ID: reservation.SourceSequence, EventID: strings.TrimSpace(eventID), EventType: "period.closed", CreatedAt: now,
	}
	if mapping.EventID == "" || len(mapping.EventID) > 64 {
		return ErrAgentPaymentPeriodConflict
	}
	return tx.Create(mapping).Error
}

func agentAccountingSequenceValueTx(tx *gorm.DB, name string, now int64) (int64, error) {
	row, err := lockAgentAccountingSequenceTx(tx, name, now)
	if err != nil {
		return 0, err
	}
	return row.Value, nil
}
