package poolrouting

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

// A single coalescing writer keeps storage out of request/selection locks.
// Settlement authority remains in New API; this checkpoint only restores the
// bounded 24-hour operational projection, including unknown-usage indicators.
type statisticsStore struct {
	path    string
	dirty   chan struct{}
	stop    chan struct{}
	done    chan struct{}
	once    sync.Once
	writeMu sync.Mutex
	blocked bool
}
type statisticsBucket struct {
	Minute int64   `json:"minute"`
	Row    StatRow `json:"row"`
}
type statisticsCheckpoint struct {
	Version int                `json:"version"`
	Started time.Time          `json:"started"`
	Dropped int64              `json:"dropped"`
	Buckets []statisticsBucket `json:"buckets"`
	Events  []Event            `json:"events"`
}

// NewStatistics loads only on the control plane. A damaged checkpoint is
// retained unchanged and reported; telemetry failure cannot block generation.
func NewStatistics(path string) *Statistics {
	s := &Statistics{}
	if path == "" {
		return s
	}
	s.store = &statisticsStore{path: path, dirty: make(chan struct{}, 1), stop: make(chan struct{}), done: make(chan struct{})}
	if err := s.loadCheckpoint(); err != nil {
		s.persistErr = "statistics_checkpoint_read_failed"
		s.store.blocked = true
	}
	go s.persistLoop()
	return s
}

func (s *Statistics) loadCheckpoint() error {
	f, err := os.Open(s.store.path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, (64<<20)+1))
	if err != nil || len(raw) > 64<<20 {
		return errors.New("statistics checkpoint unreadable")
	}
	var saved statisticsCheckpoint
	if json.Unmarshal(raw, &saved) != nil || saved.Version != 1 || len(saved.Buckets) > 65536 || len(saved.Events) > 200 || saved.Dropped < 0 {
		return errors.New("statistics checkpoint invalid")
	}
	now := time.Now()
	s.buckets = make(map[statKey]StatRow, len(saved.Buckets))
	s.started, s.dropped = saved.Started, saved.Dropped
	s.lastMinute = now.Unix() / 60
	for _, b := range saved.Buckets {
		if b.Minute < s.lastMinute-1440 || b.Minute > s.lastMinute {
			continue
		}
		r := b.Row
		k := statKey{b.Minute, r.Mode, r.RequestedModel, r.ActualModel, r.BillingModel, r.ProviderID, r.SuspensionReason, r.Pool}
		if _, exists := s.buckets[k]; exists {
			return errors.New("duplicate statistics bucket")
		}
		s.buckets[k] = r
	}
	for _, e := range saved.Events {
		if !e.At.Before(now.Add(-24*time.Hour)) && !e.At.After(now) {
			s.events = append(s.events, e)
		}
	}
	return nil
}

func (s *Statistics) persistLoop() {
	defer close(s.store.done)
	for {
		select {
		case <-s.store.stop:
			_ = s.Flush()
			return
		case <-s.store.dirty:
		}
		// Coalesce completion bursts; no timer, disk or persistence wait belongs
		// to the model-selection path.
		timer := time.NewTimer(250 * time.Millisecond)
		select {
		case <-s.store.stop:
			timer.Stop()
			_ = s.Flush()
			return
		case <-timer.C:
			_ = s.Flush()
		}
	}
}

// Flush is a control/shutdown operation. Never call it while holding a
// scheduler or manager lock. Record remains usable while disk I/O is blocked.
func (s *Statistics) Flush() error {
	if s == nil || s.store == nil {
		return nil
	}
	p := s.store
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	if p.blocked {
		return errors.New("statistics checkpoint preserved after read failure")
	}
	s.mu.Lock()
	saved := statisticsCheckpoint{Version: 1, Started: s.started, Dropped: s.dropped, Buckets: make([]statisticsBucket, 0, len(s.buckets)), Events: append([]Event(nil), s.events...)}
	for k, r := range s.buckets {
		saved.Buckets = append(saved.Buckets, statisticsBucket{Minute: k.minute, Row: r})
	}
	s.mu.Unlock()
	// Executor error strings may contain payloads/credentials; durable stats
	// retain identity and outcome, while diagnostics remain in the trace sink.
	for i := range saved.Events {
		if saved.Events[i].Reason != "" {
			saved.Events[i].Reason = "details_available_in_server_log"
		}
		if saved.Events[i].BypassReason != "" {
			saved.Events[i].BypassReason = "details_available_in_server_log"
		}
	}
	sort.Slice(saved.Buckets, func(i, j int) bool {
		a, b := saved.Buckets[i], saved.Buckets[j]
		if a.Minute != b.Minute {
			return a.Minute < b.Minute
		}
		x, _ := json.Marshal(a.Row)
		y, _ := json.Marshal(b.Row)
		return string(x) < string(y)
	})
	raw, err := json.Marshal(saved)
	if err == nil {
		err = os.MkdirAll(filepath.Dir(p.path), 0700)
	}
	if err == nil {
		err = os.WriteFile(p.path+".next", raw, 0600)
	}
	if err == nil {
		err = os.Rename(p.path+".next", p.path)
	}
	s.mu.Lock()
	if err != nil {
		s.persistErr = "statistics_checkpoint_write_failed"
	} else {
		s.persistErr = ""
	}
	s.mu.Unlock()
	return err
}

func (s *Statistics) Close() {
	if s == nil || s.store == nil {
		return
	}
	s.store.once.Do(func() { close(s.store.stop) })
	<-s.store.done
}
