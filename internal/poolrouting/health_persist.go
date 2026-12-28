package poolrouting

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type savedHealthProvider struct {
	Epoch         uint64         `json:"epoch"`
	Level         int            `json:"level"`
	WindowStart   int64          `json:"window_start"`
	LastOutcome   int64          `json:"last_outcome"`
	CooldownUntil int64          `json:"cooldown_until"`
	Buckets       []healthBucket `json:"buckets,omitempty"`
}

type savedHealth struct {
	SchemaVersion int                            `json:"schema_version"`
	Providers     map[string]savedHealthProvider `json:"providers"`
}

// NewHealth loads only the dedicated pool-health journal. No legacy direct-call
// state, provider fields, or official fallback associations are read or changed.
// A malformed journal returns an explicit error and is never silently replaced.
func NewHealth(path string) (*Health, error) {
	h := &Health{path: strings.TrimSpace(path), states: map[string]*healthState{}, notify: make(chan struct{}), persistWrite: writeHealthSnapshot}
	if h.path == "" {
		return h, nil
	}
	file, err := os.Open(h.path)
	if os.IsNotExist(err) {
		return h, nil
	}
	if err != nil {
		return nil, errors.New("health_state_read_failed")
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, (8<<20)+1))
	if err != nil {
		return nil, errors.New("health_state_read_failed")
	}
	if len(raw) > 8<<20 {
		return nil, errors.New("health_state_invalid")
	}
	var saved savedHealth
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if decoder.Decode(&saved) != nil || decoder.Decode(new(any)) != io.EOF || saved.SchemaVersion != 1 {
		return nil, errors.New("health_state_invalid")
	}
	now := time.Now().Unix()
	for id, row := range saved.Providers {
		if id == "" || len(id) > 128 || row.Epoch == 0 || row.Epoch == ^uint64(0) || row.Level < 0 || row.Level > len(healthCooldowns) || len(row.Buckets) > healthWindow {
			return nil, errors.New("health_state_invalid")
		}
		state := &healthState{Epoch: row.Epoch + 1, Level: row.Level, WindowStart: row.WindowStart, LastOutcome: row.LastOutcome, CooldownUntil: row.CooldownUntil, Active: map[uint64]uint64{}}
		seen := map[int64]bool{}
		for _, bucket := range row.Buckets {
			if bucket.Second < 0 || bucket.Successes < 0 || bucket.Failures < 0 || seen[bucket.Second] {
				return nil, errors.New("health_state_invalid")
			}
			seen[bucket.Second] = true
			if bucket.Second > now-healthWindow && bucket.Second <= now {
				state.Buckets[bucket.Second%healthWindow] = bucket
			}
		}
		h.states[id] = state
	}
	return h, nil
}

func (h *Health) changedLocked() {
	h.version++
	if h.path == "" || h.pending {
		return
	}
	h.pending = true
	go h.persistLoop()
}

func (h *Health) savedLocked(now int64) savedHealth {
	saved := savedHealth{SchemaVersion: 1, Providers: make(map[string]savedHealthProvider, len(h.states))}
	for id, s := range h.states {
		row := savedHealthProvider{Epoch: s.Epoch, Level: s.Level, WindowStart: s.WindowStart, LastOutcome: s.LastOutcome, CooldownUntil: s.CooldownUntil}
		for _, bucket := range s.Buckets {
			if bucket.Second > now-healthWindow && bucket.Second <= now && bucket.Successes+bucket.Failures > 0 {
				row.Buckets = append(row.Buckets, bucket)
			}
		}
		saved.Providers[id] = row
	}
	return saved
}

func (h *Health) persistLoop() {
	for {
		// Coalesce high request rates without making a caller wait for disk I/O.
		time.Sleep(100 * time.Millisecond)
		h.mu.Lock()
		version, saved := h.version, h.savedLocked(h.clock().Unix())
		h.mu.Unlock()
		raw, err := json.Marshal(saved)
		if err == nil {
			err = h.persistWrite(h.path, raw)
		}
		h.mu.Lock()
		if err != nil {
			h.persistErr, h.failedVersion = "health_state_write_failed", version
		} else {
			h.persistErr, h.written = "", version
		}
		close(h.notify)
		h.notify = make(chan struct{})
		if err != nil || h.written == h.version {
			h.pending = false
			h.mu.Unlock()
			return
		}
		h.mu.Unlock()
	}
}

func writeHealthSnapshot(path string, raw []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	// This one dedicated staging file is replaced atomically; no directory or
	// historical file is deleted. A write failure preserves the previous journal.
	file, err := os.OpenFile(path+".next", os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	if _, err = file.Write(raw); err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(path+".next", path)
}
