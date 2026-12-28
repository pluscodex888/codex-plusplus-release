package poolrouting

import (
	"sort"
	"sync"
	"time"
)

// Event stores exact route identity and settled usage, never prompts, API keys
// or raw user identities. Unknown usage/cost remains nil rather than becoming
// a fabricated zero-cost successful call.
type Event struct {
	At               time.Time `json:"at"`
	RequestID        string    `json:"request_id"`
	PlanRevision     string    `json:"plan_revision"`
	AttemptIndex     int       `json:"attempt_index"`
	Mode             string    `json:"mode"`
	RequestedModel   string    `json:"requested_model"`
	ActualModel      string    `json:"actual_model"`
	BillingModel     string    `json:"billing_model"`
	Pool             Pool      `json:"pool"`
	ProviderID       string    `json:"provider_id"`
	Outcome          string    `json:"outcome"`
	Reason           string    `json:"reason,omitempty"`
	SuspensionReason string    `json:"suspension_reason,omitempty"`
	CrossPoolBypass  bool      `json:"cross_pool_bypass,omitempty"`
	BypassReason     string    `json:"bypass_reason,omitempty"`
	Usage            *Usage    `json:"usage,omitempty"`
}

type Usage struct {
	Input            int64        `json:"input"`
	Output           int64        `json:"output"`
	CacheRead        int64        `json:"cache_read"`
	CacheWrite       int64        `json:"cache_write"`
	Cost             *float64     `json:"cost,omitempty"`
	WebSearch        int64        `json:"web_search,omitempty"`
	WebSearchPreview int64        `json:"web_search_preview,omitempty"`
	FileSearch       int64        `json:"file_search,omitempty"`
	Images           []ImageUsage `json:"images,omitempty"`
}

type ImageUsage struct {
	Quality string `json:"quality"`
	Size    string `json:"size"`
}

type statKey struct {
	minute                                                 int64
	mode, requested, actual, billing, provider, suspension string
	pool                                                   Pool
}
type StatRow struct {
	Mode             string  `json:"mode"`
	RequestedModel   string  `json:"requested_model"`
	ActualModel      string  `json:"actual_model"`
	BillingModel     string  `json:"billing_model"`
	ProviderID       string  `json:"provider_id"`
	Pool             Pool    `json:"pool"`
	SuspensionReason string  `json:"suspension_reason,omitempty"`
	Attempts         int64   `json:"attempts"`
	Successes        int64   `json:"successes"`
	Failures         int64   `json:"failures"`
	LateFailures     int64   `json:"late_failures"`
	Canceled         int64   `json:"canceled"`
	Skipped          int64   `json:"skipped"`
	CrossPoolBypass  int64   `json:"cross_pool_bypass"`
	UsageKnown       int64   `json:"usage_known"`
	CostKnown        int64   `json:"cost_known"`
	Input            int64   `json:"input"`
	Output           int64   `json:"output"`
	CacheRead        int64   `json:"cache_read"`
	CacheWrite       int64   `json:"cache_write"`
	Cost             float64 `json:"cost"`
}

type Statistics struct {
	mu         sync.Mutex
	buckets    map[statKey]StatRow
	events     []Event
	started    time.Time
	lastMinute int64
	dropped    int64
	store      *statisticsStore
	persistErr string
}

type StatisticsView struct {
	WindowSeconds    int64     `json:"window_seconds"`
	RecordedSince    time.Time `json:"recorded_since"`
	Rows             []StatRow `json:"rows"`
	Events           []Event   `json:"events"`
	Dropped          int64     `json:"dropped"`
	Persistence      string    `json:"persistence"`
	PersistenceError string    `json:"persistence_error,omitempty"`
}

// Record performs no I/O and does not touch manager/admission/health locks.
// Cardinality is bounded even under many configured models and request IDs.
// Durable execution/settlement authority belongs to the stage ledger; this is
// explicitly a bounded operational projection.
func (s *Statistics) Record(e Event) {
	if e.At.IsZero() || e.RequestID == "" {
		return
	}
	if e.Usage != nil {
		copyUsage := *e.Usage
		copyUsage.Images = append([]ImageUsage(nil), e.Usage.Images...)
		if copyUsage.Cost != nil {
			cost := *copyUsage.Cost
			copyUsage.Cost = &cost
		}
		e.Usage = &copyUsage
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.buckets == nil {
		s.buckets = map[statKey]StatRow{}
		s.started = e.At
	}
	minute := e.At.Unix() / 60
	if minute > s.lastMinute {
		for key := range s.buckets {
			if key.minute < minute-1440 {
				delete(s.buckets, key)
			}
		}
		s.lastMinute = minute
	}
	key := statKey{minute, e.Mode, e.RequestedModel, e.ActualModel, e.BillingModel, e.ProviderID, e.SuspensionReason, e.Pool}
	row, exists := s.buckets[key]
	if !exists {
		if len(s.buckets) >= 65536 {
			s.dropped++
			return
		}
		row = StatRow{Mode: e.Mode, RequestedModel: e.RequestedModel, ActualModel: e.ActualModel, BillingModel: e.BillingModel, ProviderID: e.ProviderID, SuspensionReason: e.SuspensionReason, Pool: e.Pool}
	}
	accepted := true
	switch e.Outcome {
	case "success":
		row.Attempts++
		row.Successes++
	case "failure":
		row.Attempts++
		row.Failures++
	case "late_failure":
		row.Attempts++
		row.Failures++
		row.LateFailures++
	case "skipped":
		row.Skipped++
	case "canceled":
		row.Attempts++
		row.Canceled++
	default:
		accepted = false
	}
	if !accepted {
		return
	}
	if e.CrossPoolBypass {
		row.CrossPoolBypass++
	}
	if e.Usage != nil {
		row.UsageKnown++
		row.Input += e.Usage.Input
		row.Output += e.Usage.Output
		row.CacheRead += e.Usage.CacheRead
		row.CacheWrite += e.Usage.CacheWrite
		if e.Usage.Cost != nil {
			row.CostKnown++
			row.Cost += *e.Usage.Cost
		}
	}
	s.buckets[key] = row
	if len(s.events) == 200 {
		copy(s.events, s.events[1:])
		s.events[199] = e
	} else {
		s.events = append(s.events, e)
	}
	if s.store != nil {
		select {
		case s.store.dirty <- struct{}{}:
		default:
		}
	}
}

// View only accepts the three requested windows. Filters preserve exact model
// identity; brand summaries cannot silently replace the requested/actual pair.
func (s *Statistics) View(now time.Time, window time.Duration, requested, actual, provider string) StatisticsView {
	if window != 10*time.Minute && window != time.Hour && window != 24*time.Hour {
		window = time.Hour
	}
	view := StatisticsView{WindowSeconds: int64(window / time.Second), Rows: []StatRow{}, Events: []Event{}, Persistence: "operational_memory"}
	cutoff := now.Add(-window)
	s.mu.Lock()
	view.RecordedSince, view.Dropped = s.started, s.dropped
	if s.store != nil {
		view.Persistence = "async_checkpoint"
	}
	view.PersistenceError = s.persistErr
	rows := make(map[statKey]StatRow)
	for k, v := range s.buckets {
		if k.minute < cutoff.Unix()/60 || k.minute > now.Unix()/60 || (requested != "" && k.requested != requested) || (actual != "" && k.actual != actual) || (provider != "" && k.provider != provider) {
			continue
		}
		k.minute = 0
		r := rows[k]
		if r.RequestedModel == "" {
			r = v
		} else {
			r.Attempts += v.Attempts
			r.Successes += v.Successes
			r.Failures += v.Failures
			r.LateFailures += v.LateFailures
			r.Canceled += v.Canceled
			r.Skipped += v.Skipped
			r.CrossPoolBypass += v.CrossPoolBypass
			r.UsageKnown += v.UsageKnown
			r.CostKnown += v.CostKnown
			r.Input += v.Input
			r.Output += v.Output
			r.CacheRead += v.CacheRead
			r.CacheWrite += v.CacheWrite
			r.Cost += v.Cost
		}
		rows[k] = r
	}
	for _, e := range s.events {
		if e.At.Before(cutoff) || e.At.After(now) || (requested != "" && e.RequestedModel != requested) || (actual != "" && e.ActualModel != actual) || (provider != "" && e.ProviderID != provider) {
			continue
		}
		if e.Usage != nil {
			u := *e.Usage
			u.Images = append([]ImageUsage(nil), e.Usage.Images...)
			if u.Cost != nil {
				cost := *u.Cost
				u.Cost = &cost
			}
			e.Usage = &u
		}
		view.Events = append(view.Events, e)
	}
	s.mu.Unlock()
	for _, r := range rows {
		view.Rows = append(view.Rows, r)
	}
	sort.Slice(view.Rows, func(i, j int) bool {
		a, b := view.Rows[i], view.Rows[j]
		if a.RequestedModel != b.RequestedModel {
			return a.RequestedModel < b.RequestedModel
		}
		if a.ActualModel != b.ActualModel {
			return a.ActualModel < b.ActualModel
		}
		if a.ProviderID != b.ProviderID {
			return a.ProviderID < b.ProviderID
		}
		if a.SuspensionReason != b.SuspensionReason {
			return a.SuspensionReason < b.SuspensionReason
		}
		if a.Mode != b.Mode {
			return a.Mode < b.Mode
		}
		return a.Pool < b.Pool
	})
	return view
}
