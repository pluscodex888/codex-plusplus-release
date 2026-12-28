package auth

import "time"

// Both identities come from the scheduler's registered physical cards, never
// client provider labels. Same-provider pins retain their existing strict fence.
func (s *authScheduler) admissionProviderChanged(previous, next string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	before, after := s.authProviders[previous], s.authProviders[next]
	return before != "" && after != "" && before != after
}

func (s *MemoryAdmissionStore) releaseDrainedProviderBinding(bound AdmissionLease, pool string, cfg AdmissionConfig, now time.Time) (bool, error) {
	released := false
	err := s.routingTransaction(now, cfg, func(state *admissionState) error {
		released = false
		indexes := state.sourceCardIndex
		if indexes == nil {
			indexes = indexAdmissionCards(state.Events)
		}
		for _, index := range indexes[bound.CardID] {
			event := &state.Events[index]
			if !event.Active || event.Version != bound.Version || event.UserID != bound.UserID || event.SessionID != bound.SessionID || normalizeAdmissionPool(event.Pool) != normalizeAdmissionPool(pool) {
				continue
			}
			if len(event.Requests) != 0 {
				return nil
			}
			event.Active = false
			event.ReleaseReason, event.ReleasedAt = "provider_transition", now.UTC()
			released = true
			break
		}
		return nil
	})
	return released, err
}
