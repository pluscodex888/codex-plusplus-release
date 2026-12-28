package auth

import (
	"context"
	"time"

	log "github.com/sirupsen/logrus"
)

// SetCardSessionLimitsExempt updates existing leases when the operator toggles
// the lock. Counts and timestamps remain intact; unlocking restores admission.
func (s *MemoryAdmissionStore) SetCardSessionLimitsExempt(cardID string, exempt bool, now time.Time) {
	if s == nil || cardID == "" {
		return
	}
	unchanged := func(events []admissionEvent) bool {
		for _, e := range events {
			if e.CardID == cardID && e.SessionLimitsExempt != exempt {
				return false
			}
		}
		return true
	}
	if s.backend != nil {
		snapshot, err := s.backend.readSnapshot(context.Background())
		if err == nil && snapshot.fullStateValidated && unchanged(snapshot.cardEvents(cardID)) {
			return
		}
	} else {
		s.mu.Lock()
		same := unchanged(s.events)
		s.mu.Unlock()
		if same {
			return
		}
	}
	if err := s.routingTransaction(now, AdmissionConfig{}, func(state *admissionState) error {
		for i := range state.Events {
			if state.Events[i].CardID == cardID {
				state.Events[i].SessionLimitsExempt = exempt
			}
		}
		return nil
	}); err != nil {
		log.WithError(err).Error("admission_card_session_exemption_update_failed")
	}
}
