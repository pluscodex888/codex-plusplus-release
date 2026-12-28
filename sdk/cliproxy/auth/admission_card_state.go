package auth

import (
	"context"
	"time"

	log "github.com/sirupsen/logrus"
)

// SetCardDisabled fences new admissions and releases existing bindings in one CAS.
// Bindings with in-flight requests remain until those requests finish so a
// trusted session cannot be rebound to a second card while the old request is
// still executing. Re-enabling a card retains rate history and non-idle release
// reasons.
func (s *MemoryAdmissionStore) SetCardDisabled(cardID string, disabled bool, now time.Time) {
	if s == nil || cardID == "" {
		return
	}
	if s.backend != nil {
		// The revision read is the linearization point for an unchanged state.
		// A compact-only snapshot cannot prove that the full writer schema is
		// valid; let the original CAS path decode/validate it first. Read errors
		// also fall back rather than trust an older process-local generation.
		snapshot, err := s.backend.readSnapshot(context.Background())
		if err == nil && snapshot.fullStateValidated && snapshot.data.SchemaVersion == routingSchemaVersion {
			var events []admissionEvent
			if disabled {
				events = snapshot.cardEvents(cardID)
			}
			if cardDisabledUnchanged(cardID, disabled, snapshot.data.DisabledCards, events) {
				return
			}
		}
	} else {
		s.mu.Lock()
		unchanged := cardDisabledUnchanged(cardID, disabled, s.disabledCards, s.events)
		s.mu.Unlock()
		if unchanged {
			return
		}
	}
	change := func(local *MemoryAdmissionStore) {
		local.mu.Lock()
		defer local.mu.Unlock()
		if local.disabledCards == nil {
			local.disabledCards = map[string]bool{}
		}
		if disabled {
			local.disabledCards[cardID] = true
		} else {
			delete(local.disabledCards, cardID)
		}
		if disabled {
			for i := range local.events {
				e := &local.events[i]
				if e.Active && e.CardID == cardID && len(e.Requests) == 0 {
					e.Active = false
					e.ReleaseReason = "card_disabled"
					e.ReleasedAt = now
				}
			}
		}
	}
	err := s.routingTransaction(now, AdmissionConfig{}, func(state *admissionState) error {
		local := &MemoryAdmissionStore{events: state.Events, disabledCards: state.DisabledCards}
		change(local)
		state.Events = local.events
		state.DisabledCards = local.disabledCards
		return nil
	})
	if err != nil {
		log.WithError(err).Error("admission_card_state_update_failed")
	}
}

// An existing false entry still needs deletion. A disabled card may have idle
// leases to release even when its flag is unchanged; in-flight leases remain.
func cardDisabledUnchanged(cardID string, disabled bool, flags map[string]bool, events []admissionEvent) bool {
	current, present := flags[cardID]
	if !disabled {
		return !present
	}
	if !current {
		return false
	}
	for _, event := range events {
		if event.CardID == cardID && event.Active && len(event.Requests) == 0 {
			return false
		}
	}
	return true
}
