package auth

import (
	"sync"
	"time"
)

type directStatKey struct {
	minute                int64
	provider, model, kind string
}
type directCallStatistics struct {
	mu         sync.Mutex
	started    int64
	buckets    map[directStatKey]map[string]int64
	events     []directCallEvent
	lastMinute int64
}

// This isolated in-memory ledger never touches disk, admission or scheduler
// locks. Durable per-request evidence is recorded by the existing trace sink.
func (s *directCallStatistics) record(event directCallEvent) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.buckets == nil {
		s.buckets = map[directStatKey]map[string]int64{}
		s.started = event.At
	}
	minute := event.At / 60
	if minute != s.lastMinute {
		for key := range s.buckets {
			if key.minute < minute-1440 {
				delete(s.buckets, key)
			}
		}
		s.lastMinute = minute
	}
	key := directStatKey{minute, event.Provider, event.Model, event.Kind}
	if s.buckets[key] == nil {
		s.buckets[key] = map[string]int64{}
	}
	counter := map[string]string{"attempt": "direct_calls", "success": "direct_successes", "failed": "direct_failures", "late_failure": "direct_late_failures", "skipped": "direct_skips"}[event.Outcome]
	s.buckets[key][counter]++
	s.events = append(s.events, event)
	if len(s.events) > 200 {
		copy(s.events, s.events[len(s.events)-200:])
		s.events = s.events[:200]
	}
}
func (s *directCallStatistics) view(window time.Duration) ([]map[string]any, []directCallEvent, int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cutoff := time.Now().Add(-window).Unix()
	byProvider := map[string]map[string]int64{}
	kinds := map[string]string{}
	for key, counts := range s.buckets {
		if key.minute < cutoff/60 {
			continue
		}
		if byProvider[key.provider] == nil {
			byProvider[key.provider] = map[string]int64{}
		}
		kinds[key.provider] = key.kind
		for kind, count := range counts {
			byProvider[key.provider][kind] += count
		}
	}
	rows := []map[string]any{}
	for provider, counts := range byProvider {
		rows = append(rows, map[string]any{"name": provider, "kind": kinds[provider], "counts": counts})
	}
	events := []directCallEvent{}
	for _, event := range s.events {
		if event.At >= cutoff {
			events = append(events, event)
		}
	}
	return rows, events, s.started
}
