package auth

import (
	"context"
	"strings"
	"time"

	log "github.com/sirupsen/logrus"
)

type admissionReference struct {
	UserID, SessionID, CardID, Version, RequestID string
	Ephemeral                                     bool
}

// UpdateRequest is fenced by both lease generation and request ID. An old
// stream completion cannot decrement or renew a newly established lease.
func (s *MemoryAdmissionStore) UpdateRequest(ref admissionReference, finished bool, now time.Time) {
	if s.tryUpdateRequestHot(ref, finished, now) {
		return
	}
	s.mutateEvents(func(local *MemoryAdmissionStore) {
		local.mu.Lock()
		defer local.mu.Unlock()
		for i := range local.events {
			event := &local.events[i]
			if !event.Active || event.Version != ref.Version || event.UserID != ref.UserID ||
				(event.SessionID != ref.SessionID && "codex:"+event.SessionID != ref.SessionID) || event.CardID != ref.CardID {
				continue
			}
			request, exists := event.Requests[ref.RequestID]
			if !exists {
				return
			}
			if finished {
				delete(event.Requests, ref.RequestID)
				if len(event.Requests) == 0 && local.disabledCards[event.CardID] {
					event.Active = false
					event.ReleaseReason = "card_disabled"
					event.ReleasedAt = now
				} else if ref.Ephemeral && len(event.Requests) == 0 {
					event.Active = false
					event.ReleaseReason = "request_completed"
					event.ReleasedAt = now
				}
			} else {
				request.HeartbeatAt = now
				event.Requests[ref.RequestID] = request
			}
			return
		}
	})
}

func (s *MemoryAdmissionStore) ActiveBinding(userID, sessionID string, now time.Time) (AdmissionLease, error) {
	return s.ActiveBindingForPool(userID, sessionID, "", now)
}

// ActiveBindingForPool keeps session affinity scoped to one credential group.
// The same logical session ID may be used in more than one business pool.
func (s *MemoryAdmissionStore) ActiveBindingForPool(userID, sessionID, pool string, now time.Time) (AdmissionLease, error) {
	pool = strings.ToLower(strings.TrimSpace(pool))
	snapshot, err := s.readSnapshot(context.Background(), now, true)
	if err != nil {
		return AdmissionLease{}, err
	}
	for _, event := range snapshot.userEvents(userID, sessionID) {
		eventPool := strings.ToLower(strings.TrimSpace(event.Pool))
		if event.Active && event.SessionID == sessionID && (pool == "" || eventPool == pool || pool == "default" && eventPool == "") {
			return AdmissionLease{CardID: event.CardID, UserID: event.UserID, SessionID: event.SessionID, Channel: event.Channel, Version: event.Version, InFlight: len(event.Requests)}, nil
		}
	}
	return AdmissionLease{}, nil
}

func (s *MemoryAdmissionStore) UserVip2Cards(userID string, now time.Time) map[string]bool {
	return s.UserVip2CardsForPool(userID, "", now)
}

func (s *MemoryAdmissionStore) UserVip2CardsForPool(userID, pool string, now time.Time) map[string]bool {
	pool = strings.ToLower(strings.TrimSpace(pool))
	cards := map[string]bool{}
	snapshot, err := s.readSnapshot(context.Background(), now, true)
	if err != nil {
		log.WithError(err).Error("admission_query_failed")
		return cards
	}
	for _, e := range snapshot.userEvents(userID, "") {
		eventPool := strings.ToLower(strings.TrimSpace(e.Pool))
		if e.Active && e.Channel == "vip2" && (pool == "" || eventPool == pool || pool == "default" && eventPool == "") {
			cards[e.CardID] = true
		}
	}
	return cards
}

// RejectRequest cancels a post-selection rejection before execution. A lone
// reservation must not consume concurrency or a successful-binding rate slot.
func (s *MemoryAdmissionStore) RejectRequest(ref admissionReference, now time.Time) {
	if s.tryRejectRequestHot(ref, now) {
		return
	}
	s.mutateEvents(func(local *MemoryAdmissionStore) {
		local.mu.Lock()
		defer local.mu.Unlock()
		for i := range local.events {
			e := &local.events[i]
			if !e.Active || e.Version != ref.Version || e.UserID != ref.UserID || e.SessionID != ref.SessionID || e.CardID != ref.CardID {
				continue
			}
			if _, ok := e.Requests[ref.RequestID]; !ok {
				return
			}
			delete(e.Requests, ref.RequestID)
			e.RequestCount--
			if len(e.Requests) == 0 && local.disabledCards[e.CardID] {
				e.Active = false
				e.ReleaseReason = "card_disabled"
				e.ReleasedAt = now
			} else if e.RequestCount == 0 && !e.Reserved {
				e.Active = false
				e.Counted = false
				e.ReleaseReason = "admission_rejected"
				e.ReleasedAt = now
			}
			return
		}
	})
}
