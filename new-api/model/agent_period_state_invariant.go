package model

import (
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const agentPaymentPeriodInvariantBatchSize = 200

func validateAgentPaymentPeriodStateBounds(
	state *AgentPaymentPeriodCloseState,
	period, startText, cutoffText, providerJSON string,
) error {
	if state == nil || state.ID <= 0 || state.Period != period || state.MonthStartAt != startText ||
		state.CutoffAt != cutoffText || state.ProviderCoverageJSON != providerJSON {
		return ErrAgentPaymentPeriodConflict
	}
	switch state.Status {
	case AgentPaymentPeriodStatusOpen, AgentPaymentPeriodStatusClosed, AgentPaymentPeriodStatusConflict:
		return nil
	default:
		return ErrAgentPaymentPeriodConflict
	}
}

// recoverMissingAgentPaymentClosedStateTx only reconstructs a state when the
// complete immutable close tuple already exists. A lone manifest or reservation
// is an accounting corruption/barrier and must never be interpreted as OPEN.
func recoverMissingAgentPaymentClosedStateTx(
	tx *gorm.DB,
	period, startText, cutoffText, providerJSON string,
) (*AgentPaymentPeriodCloseState, bool, error) {
	if tx == nil {
		return nil, false, errors.New("agent payment period transaction is required")
	}
	manifestTable := tx.Migrator().HasTable(&AgentPaymentPeriodManifest{})
	reservationTable := tx.Migrator().HasTable(&AgentPaymentPeriodCloseReservation{})
	if !manifestTable && !reservationTable {
		return nil, false, nil
	}

	var manifest AgentPaymentPeriodManifest
	manifestLookup := gorm.ErrRecordNotFound
	if manifestTable {
		query := tx.Where("period = ?", period).Order("generation desc, id desc")
		if tx.Dialector.Name() != "sqlite" {
			query = query.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		manifestLookup = query.First(&manifest).Error
		if manifestLookup != nil && !errors.Is(manifestLookup, gorm.ErrRecordNotFound) {
			return nil, false, manifestLookup
		}
	}

	var reservation AgentPaymentPeriodCloseReservation
	reservationLookup := gorm.ErrRecordNotFound
	if reservationTable {
		query := tx.Where("period = ?", period)
		if tx.Dialector.Name() != "sqlite" {
			query = query.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		reservationLookup = query.First(&reservation).Error
		if reservationLookup != nil && !errors.Is(reservationLookup, gorm.ErrRecordNotFound) {
			return nil, false, reservationLookup
		}
	}

	hasManifest := manifestLookup == nil
	hasReservation := reservationLookup == nil
	if !hasManifest && !hasReservation {
		return nil, false, nil
	}
	if !hasManifest || !hasReservation || reservation.Status != AgentPaymentPeriodCloseReservationStatusEmitted {
		return nil, true, fmt.Errorf("%w: period %s has an incomplete immutable close barrier", ErrAgentPaymentPeriodConflict, period)
	}
	if err := validateAgentPaymentClosedArtifactsTx(tx, nil, &manifest, &reservation, period, startText, cutoffText, providerJSON); err != nil {
		return nil, true, err
	}
	finalizedAt, err := time.Parse(time.RFC3339Nano, manifest.FinalizedAt)
	if err != nil || finalizedAt.Location() != time.UTC {
		return nil, true, ErrAgentPaymentPeriodConflict
	}
	createdAt := manifest.CreatedAt
	if createdAt <= 0 {
		createdAt = finalizedAt.Unix()
	}
	recovered := &AgentPaymentPeriodCloseState{
		Period: period, MonthStartAt: startText, CutoffAt: cutoffText,
		ProviderCoverageJSON: providerJSON, Status: AgentPaymentPeriodStatusClosed,
		ManifestID: manifest.ID, PeriodClosedOutboxID: manifest.PeriodClosedOutboxID,
		PeriodClosedSourceSequence: manifest.PeriodClosedSourceSequence,
		CreatedAt:                  createdAt, ClosedAt: finalizedAt.Unix(),
	}
	if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(recovered).Error; err != nil {
		return nil, true, err
	}
	var stored AgentPaymentPeriodCloseState
	query := tx.Where("period = ?", period)
	if tx.Dialector.Name() != "sqlite" {
		query = query.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	if err := query.First(&stored).Error; err != nil {
		return nil, true, err
	}
	if err := validateAgentPaymentClosedArtifactsTx(tx, &stored, &manifest, &reservation, period, startText, cutoffText, providerJSON); err != nil {
		return nil, true, err
	}
	return &stored, true, nil
}

func validateAgentPaymentClosedArtifactsTx(
	tx *gorm.DB,
	state *AgentPaymentPeriodCloseState,
	manifest *AgentPaymentPeriodManifest,
	reservation *AgentPaymentPeriodCloseReservation,
	period, startText, cutoffText, providerJSON string,
) error {
	if tx == nil || manifest == nil || reservation == nil || manifest.ID <= 0 ||
		manifest.Period != period || manifest.MonthStartAt != startText || manifest.CutoffAt != cutoffText ||
		manifest.Source != AgentPaymentEventSource || manifest.Kind != AgentPaymentManifestKind || manifest.ManifestVersion <= 0 ||
		manifest.PeriodClosedEventID == "" || manifest.PeriodClosedOutboxID <= 0 ||
		manifest.PeriodClosedOutboxSequence <= 0 || manifest.PeriodClosedSourceSequence <= 0 {
		return ErrAgentPaymentPeriodConflict
	}
	if err := validateAgentPaymentPeriodCloseReservation(reservation); err != nil ||
		reservation.Status != AgentPaymentPeriodCloseReservationStatusEmitted || reservation.Period != period ||
		reservation.CutoffAt != cutoffText || reservation.EventID != manifest.PeriodClosedEventID ||
		reservation.OutboxID != manifest.PeriodClosedOutboxID ||
		reservation.SourceSequence != manifest.PeriodClosedSourceSequence ||
		manifest.PeriodClosedOutboxSequence != manifest.PeriodClosedSourceSequence {
		return ErrAgentPaymentPeriodConflict
	}
	finalizedAt, err := time.Parse(time.RFC3339Nano, manifest.FinalizedAt)
	_, _, cutoff, boundsErr := agentPaymentPeriodBounds(period)
	if err != nil || finalizedAt.Location() != time.UTC || boundsErr != nil || finalizedAt.Before(cutoff) {
		return ErrAgentPaymentPeriodConflict
	}

	var outbox AgentEventOutbox
	if err := tx.Where("id = ?", manifest.PeriodClosedOutboxID).First(&outbox).Error; err != nil {
		return fmt.Errorf("%w: period close outbox is missing", ErrAgentPaymentPeriodConflict)
	}
	validCloseOrderVersion := outbox.OrderVersion == int64(manifest.ManifestVersion)
	if manifest.Generation > 1 {
		validCloseOrderVersion = outbox.OrderVersion == int64(agentPaymentLegacyManifestVersion) ||
			outbox.OrderVersion == int64(agentPaymentManifestVersion)
	}
	if outbox.ID != reservation.OutboxID || outbox.EventID != reservation.EventID || outbox.EventType != "period.closed" ||
		outbox.Source != AgentPaymentEventSource || outbox.SourceSequence != reservation.SourceSequence ||
		outbox.SourceOrderID != "period:"+period || !validCloseOrderVersion ||
		outbox.OccurredAt != manifest.FinalizedAt ||
		(outbox.Status != AgentEventOutboxStatusPending && outbox.Status != AgentEventOutboxStatusSending && outbox.Status != AgentEventOutboxStatusSent) {
		return ErrAgentPaymentPeriodConflict
	}

	var mapping AgentPaymentSourceSequence
	if err := tx.Where("id = ?", reservation.SourceSequence).First(&mapping).Error; err != nil ||
		mapping.EventID != reservation.EventID || mapping.EventType != "period.closed" {
		return fmt.Errorf("%w: period close source sequence mapping is invalid", ErrAgentPaymentPeriodConflict)
	}
	if state != nil {
		if err := validateAgentPaymentPeriodStateBounds(state, period, startText, cutoffText, providerJSON); err != nil ||
			state.Status != AgentPaymentPeriodStatusClosed || state.ManifestID != manifest.ID ||
			state.PeriodClosedOutboxID != manifest.PeriodClosedOutboxID ||
			state.PeriodClosedSourceSequence != manifest.PeriodClosedSourceSequence || state.ClosedAt <= 0 {
			return ErrAgentPaymentPeriodConflict
		}
	}
	return nil
}

// migrateAgentPaymentPeriodStateInvariants validates both directions of the
// state/manifest/reservation relationship. It repairs only a fully provable
// CLOSED state and otherwise aborts startup.
func migrateAgentPaymentPeriodStateInvariants() error {
	if DB == nil || !DB.Migrator().HasTable(&AgentPaymentPeriodCloseState{}) ||
		!DB.Migrator().HasTable(&AgentPaymentPeriodManifest{}) ||
		!DB.Migrator().HasTable(&AgentPaymentPeriodCloseReservation{}) {
		return nil
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		if err := auditAgentPaymentManifestStatesTx(tx); err != nil {
			return err
		}
		if err := auditAgentPaymentPeriodStatesTx(tx); err != nil {
			return err
		}
		return auditAgentPaymentReservationStatesTx(tx)
	})
}

func auditAgentPaymentManifestStatesTx(tx *gorm.DB) error {
	var afterID int64
	for {
		var manifests []AgentPaymentPeriodManifest
		if err := tx.Select("id", "period").Where("id > ?", afterID).
			Order("id asc").Limit(agentPaymentPeriodInvariantBatchSize).Find(&manifests).Error; err != nil {
			return err
		}
		if len(manifests) == 0 {
			return nil
		}
		for index := range manifests {
			afterID = manifests[index].ID
			state, err := ensureAgentPaymentPeriodCloseStateTx(tx, manifests[index].Period)
			if err != nil {
				return err
			}
			if state.Status != AgentPaymentPeriodStatusClosed {
				return fmt.Errorf("%w: manifest period %s is not closed", ErrAgentPaymentPeriodConflict, manifests[index].Period)
			}
		}
		if len(manifests) < agentPaymentPeriodInvariantBatchSize {
			return nil
		}
	}
}

func auditAgentPaymentPeriodStatesTx(tx *gorm.DB) error {
	var afterID int64
	for {
		var states []AgentPaymentPeriodCloseState
		if err := tx.Where("id > ?", afterID).Order("id asc").Limit(agentPaymentPeriodInvariantBatchSize).Find(&states).Error; err != nil {
			return err
		}
		if len(states) == 0 {
			return nil
		}
		for index := range states {
			state := &states[index]
			afterID = state.ID
			loaded, err := ensureAgentPaymentPeriodCloseStateTx(tx, state.Period)
			if err != nil {
				return err
			}
			switch loaded.Status {
			case AgentPaymentPeriodStatusOpen:
				var manifests int64
				if err := tx.Model(&AgentPaymentPeriodManifest{}).Where("period = ?", loaded.Period).Count(&manifests).Error; err != nil {
					return err
				}
				if manifests != 0 || loaded.ManifestID != 0 || loaded.PeriodClosedOutboxID != 0 || loaded.PeriodClosedSourceSequence != 0 || loaded.ClosedAt != 0 {
					return ErrAgentPaymentPeriodConflict
				}
				var reservation AgentPaymentPeriodCloseReservation
				lookup := tx.Where("period = ?", loaded.Period).First(&reservation).Error
				if lookup == nil {
					if err := validateAgentPaymentPeriodCloseReservation(&reservation); err != nil || reservation.Status != AgentPaymentPeriodCloseReservationStatusReserved {
						return ErrAgentPaymentPeriodConflict
					}
				} else if !errors.Is(lookup, gorm.ErrRecordNotFound) {
					return lookup
				}
			case AgentPaymentPeriodStatusClosed:
				var manifest AgentPaymentPeriodManifest
				if err := tx.Where("id = ?", loaded.ManifestID).First(&manifest).Error; err != nil {
					return err
				}
				var reservation AgentPaymentPeriodCloseReservation
				if err := tx.Where("period = ?", loaded.Period).First(&reservation).Error; err != nil {
					return err
				}
				if err := validateAgentPaymentClosedArtifactsTx(
					tx, loaded, &manifest, &reservation, loaded.Period,
					loaded.MonthStartAt, loaded.CutoffAt, loaded.ProviderCoverageJSON,
				); err != nil {
					return err
				}
			case AgentPaymentPeriodStatusConflict:
				// Conflict is already a durable fail-closed state. Operators must
				// resolve it explicitly; startup must not turn it back into OPEN.
			default:
				return ErrAgentPaymentPeriodConflict
			}
		}
		if len(states) < agentPaymentPeriodInvariantBatchSize {
			return nil
		}
	}
}

func auditAgentPaymentReservationStatesTx(tx *gorm.DB) error {
	afterPeriod := ""
	for {
		var reservations []AgentPaymentPeriodCloseReservation
		if err := tx.Where("period > ?", afterPeriod).Order("period asc").Limit(agentPaymentPeriodInvariantBatchSize).Find(&reservations).Error; err != nil {
			return err
		}
		if len(reservations) == 0 {
			return nil
		}
		for index := range reservations {
			reservation := &reservations[index]
			afterPeriod = reservation.Period
			if err := validateAgentPaymentPeriodCloseReservation(reservation); err != nil {
				return err
			}
			var state AgentPaymentPeriodCloseState
			if err := tx.Where("period = ?", reservation.Period).First(&state).Error; err != nil {
				return fmt.Errorf("%w: reservation period %s has no state", ErrAgentPaymentPeriodConflict, reservation.Period)
			}
			if reservation.Status == AgentPaymentPeriodCloseReservationStatusReserved && state.Status != AgentPaymentPeriodStatusOpen {
				return ErrAgentPaymentPeriodConflict
			}
			if reservation.Status == AgentPaymentPeriodCloseReservationStatusEmitted && state.Status != AgentPaymentPeriodStatusClosed {
				return ErrAgentPaymentPeriodConflict
			}
		}
		if len(reservations) < agentPaymentPeriodInvariantBatchSize {
			return nil
		}
	}
}
