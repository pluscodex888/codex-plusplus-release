package api

import (
	"math/rand"
	"strings"
	"sync"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/auth"
)

const (
	// codexQuotaRefreshInterval is the nominal per-card cadence. The panel used
	// to drive one synchronized fan-out for every card, which made eleven
	// ChatGPT connections appear in the same second on a fixed period.
	codexQuotaRefreshInterval = 320 * time.Second
	// codexQuotaRefreshJitter spreads each card by +/-80s around that cadence so
	// cards drift apart instead of forming a recognizable burst.
	codexQuotaRefreshJitter = 80 * time.Second
	// defaultCodexQuotaSchedulerTick bounds how late a due refresh may be.
	defaultCodexQuotaSchedulerTick = 10 * time.Second
)

// codexQuotaSchedulerTick is a variable so tests can drive the loop quickly.
var codexQuotaSchedulerTick = defaultCodexQuotaSchedulerTick

// codexQuotaScheduler owns the per-card refresh cadence.
//
// Each card carries its own next-due time drawn from
// codexQuotaRefreshInterval +/- codexQuotaRefreshJitter. A card is reserved
// before its request starts, so a slow refresh cannot be started twice, and the
// recorded error is what the panel later reports for that card.
type codexQuotaScheduler struct {
	mu      sync.Mutex
	entries map[string]*codexQuotaScheduleEntry
	jitter  func() time.Duration
	initial func() time.Duration
}

type codexQuotaScheduleEntry struct {
	nextDue  time.Time
	lastErr  string
	inflight bool
}

func newCodexQuotaScheduler() *codexQuotaScheduler {
	return &codexQuotaScheduler{
		entries: make(map[string]*codexQuotaScheduleEntry),
		jitter:  defaultCodexQuotaJitter,
		initial: defaultCodexQuotaInitialDelay,
	}
}

// defaultCodexQuotaJitter returns a uniform offset in [-80s, +80s].
func defaultCodexQuotaJitter() time.Duration {
	span := int64(2 * codexQuotaRefreshJitter)
	return time.Duration(rand.Int63n(span)) - codexQuotaRefreshJitter
}

// defaultCodexQuotaInitialDelay spreads first-time cards across the first
// interval, so a restart does not align every card on one startup burst.
func defaultCodexQuotaInitialDelay() time.Duration {
	const floor = 10 * time.Second
	span := int64(codexQuotaRefreshInterval - floor)
	return floor + time.Duration(rand.Int63n(span))
}

// bootstrap marks a card that has never been scheduled. It is registered from
// the polling path so a freshly added card is observed without waiting for an
// external trigger; its first due time is drawn from the jittered initial
// spread rather than "right now".
func (q *codexQuotaScheduler) bootstrap(cardID string, now time.Time) {
	if q == nil || cardID == "" {
		return
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if _, ok := q.entries[cardID]; !ok {
		q.entries[cardID] = &codexQuotaScheduleEntry{nextDue: now.Add(q.initial())}
	}
}

// due reports whether the card may start a refresh now.
func (q *codexQuotaScheduler) due(cardID string, now time.Time) bool {
	if q == nil || cardID == "" {
		return false
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	entry, ok := q.entries[cardID]
	if !ok {
		entry = &codexQuotaScheduleEntry{nextDue: now.Add(q.initial())}
		q.entries[cardID] = entry
	}
	return !entry.inflight && !now.Before(entry.nextDue)
}

// reserve marks the card as in flight. The next due time is deliberately not
// computed here: it depends on when the refresh actually completed.
func (q *codexQuotaScheduler) reserve(cardID string, now time.Time) bool {
	if q == nil || cardID == "" {
		return false
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	entry, ok := q.entries[cardID]
	if !ok {
		entry = &codexQuotaScheduleEntry{}
		q.entries[cardID] = entry
	}
	if entry.inflight {
		return false
	}
	entry.inflight = true
	entry.lastErr = ""
	return true
}

// complete records the outcome and schedules the card's next attempt with a
// fresh jittered interval, so repeated rounds do not re-align.
func (q *codexQuotaScheduler) complete(cardID string, refreshErr string, completedAt time.Time) {
	if q == nil || cardID == "" {
		return
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	entry, ok := q.entries[cardID]
	if !ok {
		entry = &codexQuotaScheduleEntry{}
		q.entries[cardID] = entry
	}
	entry.inflight = false
	entry.lastErr = refreshErr
	entry.nextDue = completedAt.Add(codexQuotaRefreshInterval + q.jitter())
}

// lastError returns the most recent refresh error for a card.
func (q *codexQuotaScheduler) lastError(cardID string) string {
	if q == nil || cardID == "" {
		return ""
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if entry, ok := q.entries[cardID]; ok {
		return entry.lastErr
	}
	return ""
}

// codexQuotaCardID resolves the stable identity used for scheduling and for the
// snapshot store, so both agree on which card a refresh belongs to.
func codexQuotaCardID(entry *auth.Auth) string {
	if entry == nil {
		return ""
	}
	if cardID := entry.EnsureIndex(); cardID != "" {
		return cardID
	}
	return entry.ID
}

func codexQuotaEntry(entry *auth.Auth) bool {
	return entry != nil && strings.EqualFold(strings.TrimSpace(entry.Provider), "codex")
}

