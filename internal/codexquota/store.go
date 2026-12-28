package codexquota

import (
	"context"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/usage"
)

const usagePluginName = "codex-passive-quota-snapshots"

const (
	SourceActiveOfficial = "active_official"
	SourcePassiveHeaders = "passive_headers"
)

const resetAtAdvanceTolerance = time.Minute
const activeSnapshotProtection = 10 * time.Minute

type Snapshot struct {
	Source              string
	PlanType            string
	WeeklyUsedPercent   float64
	WeeklyResetAt       time.Time
	LimitReached        bool
	LimitResetAt        time.Time
	ResetCredits        *int
	CreditBalance       *float64
	WeeklyExhaustedOnly bool
	ObservedAt          time.Time
	Epoch               string
	Sequence            int64
	CumulativePercent   float64
	ResetCount          int64
	LastResetKind       string
	LastResetBefore     float64
	LastResetAfter      float64
	lastRequestedAt     time.Time
}

// ResetEvent reports a transition from an almost exhausted weekly window to
// a freshly available one. Percentages are remaining quota percentages.
type ResetEvent struct {
	CardID                 string
	BeforeRemainingPercent float64
	AfterRemainingPercent  float64
	ObservedAt             time.Time
}

// ResetReporter receives a best-effort notification and must not block model
// traffic.
type ResetReporter interface {
	ReportReset(context.Context, ResetEvent)
}

type Store struct {
	mu       sync.RWMutex
	byIndex  map[string]Snapshot
	byID     map[string]Snapshot
	now      func() time.Time
	epoch    string
	reporter ResetReporter
}

var defaultStore = NewStore()

func NewStore() *Store {
	return &Store{
		byIndex: make(map[string]Snapshot),
		byID:    make(map[string]Snapshot),
		now:     time.Now,
		epoch:   strconv.FormatInt(time.Now().UnixNano(), 36),
	}
}

func DefaultStore() *Store {
	return defaultStore
}

func (s *Store) SetResetReporter(reporter ResetReporter) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.reporter = reporter
	s.mu.Unlock()
}

func RegisterDefaultPlugin() {
	usage.RegisterNamedPlugin(usagePluginName, defaultStore)
}

func (s *Store) HandleUsage(_ context.Context, record usage.Record) {
	if s == nil || !strings.EqualFold(strings.TrimSpace(record.Provider), "codex") {
		return
	}
	observedAt := s.now().UTC()
	snapshot, ok := snapshotFromHeaders(record.ResponseHeaders, observedAt)
	if !ok {
		return
	}

	authIndex := strings.TrimSpace(record.AuthIndex)
	authID := strings.TrimSpace(record.AuthID)
	if authIndex == "" && authID == "" {
		return
	}

	snapshot.Source = SourcePassiveHeaders
	s.observe(authIndex, authID, snapshot, record.RequestedAt, false)
}

// ObserveActive records a quota snapshot fetched directly from the official
// usage endpoint. Active observations take precedence over passive response
// headers so an in-flight model response cannot replace fresher official data.
func (s *Store) ObserveActive(authIndex, authID string, snapshot Snapshot) bool {
	if s == nil {
		return false
	}
	authIndex = strings.TrimSpace(authIndex)
	authID = strings.TrimSpace(authID)
	if authIndex == "" && authID == "" {
		return false
	}
	if snapshot.ObservedAt.IsZero() {
		snapshot.ObservedAt = s.now().UTC()
	} else {
		snapshot.ObservedAt = snapshot.ObservedAt.UTC()
	}
	snapshot.Source = SourceActiveOfficial
	return s.observe(authIndex, authID, snapshot, time.Time{}, true)
}

func (s *Store) observe(authIndex, authID string, snapshot Snapshot, requestedAt time.Time, authoritative bool) bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	previous, hasPrevious := s.latestLocked(authIndex, authID)
	if hasPrevious && !authoritative && previous.Source == SourceActiveOfficial &&
		snapshot.ObservedAt.Before(previous.ObservedAt.Add(activeSnapshotProtection)) {
		s.mu.Unlock()
		return false
	}
	if hasPrevious && !requestedAt.IsZero() && requestedAt.Equal(previous.lastRequestedAt) &&
		snapshot.WeeklyUsedPercent == previous.WeeklyUsedPercent && snapshot.WeeklyResetAt.Equal(previous.WeeklyResetAt) {
		s.mu.Unlock()
		return false
	}
	snapshot.Epoch = s.epoch
	snapshot.Sequence = 1
	snapshot.lastRequestedAt = requestedAt
	if hasPrevious {
		snapshot.Sequence = previous.Sequence + 1
		snapshot.CumulativePercent = previous.CumulativePercent
		snapshot.ResetCount = previous.ResetCount
		delta, resetKind := observationDelta(previous, snapshot)
		snapshot.CumulativePercent += delta
		quotaReset := quotaResetTransition(previous, snapshot)
		if quotaReset && resetKind == "" {
			resetKind = "quota"
		}
		if resetKind != "" {
			snapshot.ResetCount++
			snapshot.LastResetKind = resetKind
			snapshot.LastResetBefore = previous.WeeklyUsedPercent
			snapshot.LastResetAfter = snapshot.WeeklyUsedPercent
		}
		if quotaReset && s.reporter != nil {
			before := remainingPercent(previous.WeeklyUsedPercent)
			after := remainingPercent(snapshot.WeeklyUsedPercent)
			cardID := strings.TrimSpace(authIndex)
			if cardID == "" {
				cardID = strings.TrimSpace(authID)
			}
			reporter := s.reporter
			event := ResetEvent{CardID: cardID, BeforeRemainingPercent: before, AfterRemainingPercent: after, ObservedAt: snapshot.ObservedAt}
			go reporter.ReportReset(context.Background(), event)
		}
	}
	if authIndex != "" {
		s.byIndex[authIndex] = snapshot
	}
	if authID != "" {
		s.byID[authID] = snapshot
	}
	s.mu.Unlock()
	return true
}

func (s *Store) latestLocked(authIndex, authID string) (Snapshot, bool) {
	if authIndex != "" {
		if snapshot, ok := s.byIndex[authIndex]; ok {
			return snapshot, true
		}
	}
	if authID != "" {
		snapshot, ok := s.byID[authID]
		return snapshot, ok
	}
	return Snapshot{}, false
}

func observationDelta(previous, current Snapshot) (float64, string) {
	if current.ResetCredits != nil && previous.ResetCredits != nil && *current.ResetCredits < *previous.ResetCredits {
		return current.WeeklyUsedPercent, "manual"
	}
	if !current.WeeklyResetAt.IsZero() && !previous.WeeklyResetAt.IsZero() &&
		current.WeeklyResetAt.Sub(previous.WeeklyResetAt) > resetAtAdvanceTolerance {
		return current.WeeklyUsedPercent, "weekly"
	}
	if current.WeeklyUsedPercent >= previous.WeeklyUsedPercent {
		return current.WeeklyUsedPercent - previous.WeeklyUsedPercent, ""
	}
	return 0, ""
}

const (
	resetLowRemainingPercent  = 5.0
	resetHighRemainingPercent = 96.0
)

func remainingPercent(used float64) float64 {
	return 100 - used
}

func quotaResetTransition(previous, current Snapshot) bool {
	if math.IsNaN(previous.WeeklyUsedPercent) || math.IsNaN(current.WeeklyUsedPercent) ||
		math.IsInf(previous.WeeklyUsedPercent, 0) || math.IsInf(current.WeeklyUsedPercent, 0) {
		return false
	}
	return remainingPercent(previous.WeeklyUsedPercent) <= resetLowRemainingPercent &&
		remainingPercent(current.WeeklyUsedPercent) >= resetHighRemainingPercent
}

func (s *Store) Latest(authIndex, authID string) (Snapshot, bool) {
	if s == nil {
		return Snapshot{}, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if authIndex = strings.TrimSpace(authIndex); authIndex != "" {
		if snapshot, ok := s.byIndex[authIndex]; ok {
			return snapshot, true
		}
	}
	if authID = strings.TrimSpace(authID); authID != "" {
		snapshot, ok := s.byID[authID]
		return snapshot, ok
	}
	return Snapshot{}, false
}

type quotaWindow struct {
	usedPercent *float64
	resetAt     time.Time
	minutes     float64
}

func snapshotFromHeaders(headers http.Header, observedAt time.Time) (Snapshot, bool) {
	if len(headers) == 0 {
		return Snapshot{}, false
	}
	primary := parseWindow(headers, observedAt, "Primary")
	secondary := parseWindow(headers, observedAt, "Secondary")
	window, ok := weeklyWindow(primary, secondary)
	if !ok || window.usedPercent == nil {
		return Snapshot{}, false
	}

	snapshot := Snapshot{
		PlanType:          strings.TrimSpace(headers.Get("X-Codex-Plan-Type")),
		WeeklyUsedPercent: clampPercent(*window.usedPercent),
		WeeklyResetAt:     window.resetAt,
		ObservedAt:        observedAt,
	}
	for _, key := range []string{
		"X-Codex-Rate-Limit-Reset-Credits-Available-Count",
		"X-Codex-Reset-Credits-Available-Count",
	} {
		if value, okParse := parseIntHeader(headers.Get(key)); okParse && value >= 0 {
			snapshot.ResetCredits = &value
			break
		}
	}
	return snapshot, true
}

func parseWindow(headers http.Header, observedAt time.Time, source string) quotaWindow {
	prefix := "X-Codex-" + source + "-"
	window := quotaWindow{}
	if value, ok := parseFloatHeader(headers.Get(prefix + "Used-Percent")); ok {
		window.usedPercent = &value
	}
	if value, ok := parseFloatHeader(headers.Get(prefix + "Window-Minutes")); ok && value > 0 {
		window.minutes = value
	}
	if resetAt, ok := parseResetAt(headers.Get(prefix + "Reset-At")); ok {
		window.resetAt = resetAt
	} else if seconds, okSeconds := parseFloatHeader(headers.Get(prefix + "Reset-After-Seconds")); okSeconds && seconds > 0 {
		window.resetAt = observedAt.Add(time.Duration(seconds * float64(time.Second))).UTC()
	}
	return window
}

func weeklyWindow(primary, secondary quotaWindow) (quotaWindow, bool) {
	windows := []quotaWindow{primary, secondary}
	var selected quotaWindow
	found := false
	for _, window := range windows {
		if window.usedPercent == nil || window.minutes < 24*60 {
			continue
		}
		if !found || window.minutes > selected.minutes {
			selected = window
			found = true
		}
	}
	if found {
		return selected, true
	}
	if secondary.usedPercent != nil {
		return secondary, true
	}
	if primary.usedPercent != nil {
		return primary, true
	}
	return quotaWindow{}, false
}

func parseFloatHeader(value string) (float64, bool) {
	parsed, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
	return parsed, err == nil
}

func parseIntHeader(value string) (int, bool) {
	parsed, err := strconv.Atoi(strings.TrimSpace(value))
	return parsed, err == nil
}

func parseResetAt(value string) (time.Time, bool) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return time.Time{}, false
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, time.RFC1123, time.RFC1123Z} {
		if parsed, err := time.Parse(layout, trimmed); err == nil {
			return parsed.UTC(), true
		}
	}
	number, err := strconv.ParseFloat(trimmed, 64)
	if err != nil || number <= 0 {
		return time.Time{}, false
	}
	if number > 1_000_000_000_000 {
		return time.UnixMilli(int64(number)).UTC(), true
	}
	if number > 1_000_000_000 {
		return time.Unix(int64(number), 0).UTC(), true
	}
	return time.Time{}, false
}

func clampPercent(value float64) float64 {
	if value < 0 {
		return 0
	}
	if value > 100 {
		return 100
	}
	return value
}
