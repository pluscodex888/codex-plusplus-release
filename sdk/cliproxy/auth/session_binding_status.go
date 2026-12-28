package auth

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strings"
	"time"

	log "github.com/sirupsen/logrus"
)

// Only stable management fields are published. No credentials, request bodies,
// event journal, or mutable scheduler maps escape the scheduler lock.
type sessionBindingCard struct {
	index         string
	disabled      bool
	expiresAt     time.Time
	poolAdmission poolAdmissionCard
}

type sessionBindingView struct {
	store        *MemoryAdmissionStore
	err          error
	affinity     *SessionAffinitySelector
	cards        map[string]sessionBindingCard
	poolMatching map[string]bool
}

// Called at the existing scheduler mutation boundaries, after durable changes.
// Publishing never changes selection, admission, or affinity policy.
func (s *authScheduler) publishBindingViewLocked() {
	view := &sessionBindingView{store: s.admission, err: s.admissionErr, affinity: s.affinity, cards: maps.Clone(s.bindingCards), poolMatching: maps.Clone(s.poolUserMatching)}
	s.bindingView.Store(view)
}

func (s *authScheduler) syncBindingCardLocked(a *Auth, models map[string]struct{}) {
	if s.bindingCards == nil {
		s.bindingCards = map[string]sessionBindingCard{}
	}
	if a.Index == "" {
		delete(s.bindingCards, a.ID)
		return
	}
	card := sessionBindingCard{index: a.Index, disabled: a.Disabled || a.Status == StatusDisabled || executorKeyFromAuth(a) == ""}
	if raw, ok := a.Metadata[MetadataDisposablePoolExpiresAt].(string); ok && strings.TrimSpace(raw) != "" {
		var err error
		card.expiresAt, err = time.Parse(time.RFC3339, strings.TrimSpace(raw))
		if err != nil {
			card.disabled = true
		}
	}
	previous, present := s.bindingCards[a.ID]
	if !present {
		// A rebuild retains the identity revision of unchanged cards.
		if published := s.bindingView.Load(); published != nil {
			previous = published.cards[a.ID]
		}
	}
	card.poolAdmission = newPoolAdmissionCard(a, models, previous.poolAdmission)
	s.bindingCards[a.ID] = card
}

type SessionBindingSnapshot struct {
	SampledAtMS       int64          `json:"sampled_at_ms"`
	Available         bool           `json:"available"`
	UserLevelMatching bool           `json:"user_level_matching"`
	AssignmentEpoch   uint64         `json:"assignment_epoch"`
	Cards             map[string]int `json:"cards"` // auth index, never raw sessions or emails
}

// SessionBindings samples the actual scheduling authorities. It neither renews
// bindings nor performs admission writes. Idle traffic is therefore still visible.
func (m *Manager) SessionBindings(ctx context.Context) (SessionBindingSnapshot, error) {
	if m == nil || m.scheduler == nil {
		return SessionBindingSnapshot{}, errors.New("scheduler unavailable")
	}
	s := m.scheduler
	if view := s.bindingView.Load(); view != nil {
		if view.err != nil {
			return SessionBindingSnapshot{}, view.err
		}
		if view.store != nil && view.store.backend != nil {
			return m.persistentSessionBindings(ctx, view)
		}
	}
	inventory := m.List()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.admissionErr != nil {
		return SessionBindingSnapshot{}, s.admissionErr
	}
	store := s.admission
	if store == nil {
		return SessionBindingSnapshot{}, errors.New("admission unavailable")
	}
	matching, epoch := s.userMatching, uint64(0)
	var events []admissionEvent
	if store.backend != nil {
		snapshot, err := store.readSnapshot(ctx, time.Now(), false)
		if err != nil {
			return SessionBindingSnapshot{}, err
		}
		matching, epoch, events = snapshot.data.Matching, snapshot.data.AssignmentEpoch, snapshot.data.Events
		if snapshot.data.Routing.Managed {
			matching = snapshot.data.Routing.Policy.Enabled
		}
	} else {
		store.mu.Lock()
		epoch = store.assignmentEpoch
		if store.routing != nil && store.routing.Managed {
			matching = store.routing.Policy.Enabled
		}
		events = append([]admissionEvent(nil), store.events...)
		// Count under the lock below only reads request maps; copy those too.
		for i := range events {
			requests := make(map[string]admissionRequestState, len(events[i].Requests))
			for k, v := range events[i].Requests {
				requests[k] = v
			}
			events[i].Requests = requests
		}
		store.mu.Unlock()
	}
	now := time.Now()
	result := SessionBindingSnapshot{SampledAtMS: now.UnixMilli(), Available: matching || s.affinity != nil, UserLevelMatching: matching, AssignmentEpoch: epoch, Cards: map[string]int{}}
	indices := map[string]string{}
	for _, a := range inventory {
		if a != nil && a.Index != "" {
			result.Cards[a.Index] = 0
		}
	}
	for _, provider := range s.providers {
		for _, meta := range provider.auths {
			a := meta.auth
			if a == nil || a.Index == "" {
				continue
			}
			result.Cards[a.Index] = 0
			if !a.Disabled && a.Status != StatusDisabled && !DisposablePoolExpired(a, now) {
				indices[a.ID] = a.Index
			}
		}
	}
	if s.affinity != nil {
		s.affinity.setUserLevelMatching(matching)
		s.affinity.setAssignmentEpoch(epoch)
	}
	if matching {
		for _, e := range events {
			if !e.Active {
				continue
			}
			activeRequest := false
			for _, req := range e.Requests {
				if now.Sub(req.HeartbeatAt) <= 2*time.Minute {
					activeRequest = true
					break
				}
			}
			if !activeRequest && now.Sub(e.LastRequestAt) >= admissionIdleTimeout(e.Channel) {
				continue
			}
			if index := indices[e.CardID]; index != "" {
				result.Cards[index]++
			}
		}
	} else if s.affinity != nil {
		s.affinity.cache.mu.RLock()
		defer s.affinity.cache.mu.RUnlock()
		for _, e := range s.affinity.cache.entries {
			if !e.expiresAt.IsZero() && !now.Before(e.expiresAt) {
				continue
			}
			if index := indices[e.authID]; index != "" {
				result.Cards[index]++
			}
		}
	}
	return result, nil
}

func (m *Manager) persistentSessionBindings(ctx context.Context, view *sessionBindingView) (result SessionBindingSnapshot, err error) {
	started := time.Now()
	stage := "admission_snapshot"
	var readElapsed time.Duration
	defer func() {
		if err != nil || time.Since(started) >= 500*time.Millisecond {
			log.WithError(err).WithFields(log.Fields{"event": "session_bindings_query", "stage": stage,
				"elapsed_ms": time.Since(started).Milliseconds(), "snapshot_ms": readElapsed.Milliseconds(),
				"scheduler_lock_required": false}).Warn("session bindings query slow or failed")
		}
	}()
	snapshot, err := view.store.readSnapshot(ctx, started, false)
	readElapsed = time.Since(started)
	if err != nil {
		return result, fmt.Errorf("admission_snapshot: %w", err)
	}
	matching := snapshot.data.Matching
	if snapshot.data.Routing != nil && snapshot.data.Routing.Managed {
		matching = snapshot.data.Routing.Policy.Enabled
	}
	stage = "card_counts"
	now := time.Now()
	result = SessionBindingSnapshot{SampledAtMS: now.UnixMilli(), Available: matching || view.affinity != nil,
		UserLevelMatching: matching, AssignmentEpoch: snapshot.data.AssignmentEpoch, Cards: map[string]int{}}
	indices := map[string]string{}
	for id, card := range view.cards {
		result.Cards[card.index] = 0
		if !card.disabled && !snapshot.data.DisabledCards[id] && (card.expiresAt.IsZero() || now.Before(card.expiresAt)) {
			indices[id] = card.index
		}
	}
	if matching {
		for _, e := range snapshot.data.Events {
			if !e.Active {
				continue
			}
			active := false
			for _, request := range e.Requests {
				if now.Sub(request.HeartbeatAt) <= 2*time.Minute {
					active = true
					break
				}
			}
			if !active && now.Sub(e.LastRequestAt) >= admissionIdleTimeout(e.Channel) {
				continue
			}
			if index := indices[e.CardID]; index != "" {
				result.Cards[index]++
			}
		}
	} else if selector := view.affinity; selector != nil {
		stage = "affinity_counts"
		selector.mu.Lock()
		defer selector.mu.Unlock()
		// A query must not reset live routing using an older revision. A mode or
		// epoch mismatch makes old affinity entries ineligible until the picker
		// observes the authoritative policy through its existing reset path.
		if selector.userLevelMatching == matching && selector.assignmentEpoch == snapshot.data.AssignmentEpoch {
			selector.cache.mu.RLock()
			defer selector.cache.mu.RUnlock()
			for _, e := range selector.cache.entries {
				if !e.expiresAt.IsZero() && !now.Before(e.expiresAt) {
					continue
				}
				if index := indices[e.authID]; index != "" {
					result.Cards[index]++
				}
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return SessionBindingSnapshot{}, fmt.Errorf("%s: %w", stage, err)
	}
	stage = "complete"
	return result, nil
}
