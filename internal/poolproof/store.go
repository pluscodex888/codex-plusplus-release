// Package poolproof records bounded, in-memory proof from original upstream
// HTTP bodies. It never stores prompts, response bodies, URLs, or credentials.
package poolproof

import (
	"hash/fnv"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

const Lifetime = 10 * time.Minute

type Binding struct {
	ProviderID, Fingerprint, CredentialID, Protocol string
}

type Proof struct {
	Binding
	Model                 string
	Capabilities          []string
	ObservedAt, ExpiresAt time.Time
	Sequence              uint64
}

type proofKey struct {
	Binding
	Model string
}
type record struct {
	proof        Proof
	valid        bool
	lastSuccess  *Proof
	lastNegative *NegativeProof
	lastBlocked  *NegativeProof
}
type shard struct {
	mu      sync.Mutex
	records map[proofKey]record
}
type Store struct {
	sequence atomic.Uint64
	shards   [16]shard
}

var Default = NewStore()

func NewStore() *Store {
	s := &Store{}
	for i := range s.shards {
		s.shards[i].records = make(map[proofKey]record)
	}
	return s
}

func (s *Store) slot(key proofKey) *shard {
	h := fnv.New32a()
	_, _ = h.Write([]byte(key.ProviderID + "\x00" + key.CredentialID + "\x00" + key.Model))
	return &s.shards[h.Sum32()%uint32(len(s.shards))]
}

func (s *Store) finish(binding Binding, model string, sequence uint64, caps []string, success bool) {
	s.finishClassified(binding, model, sequence, caps, success, FailureUnknown)
}

func (s *Store) finishClassified(binding Binding, model string, sequence uint64, caps []string, success bool, failure FailureClass) {
	key := proofKey{Binding: binding, Model: model}
	slot := s.slot(key)
	now := time.Now().UTC()
	slot.mu.Lock()
	defer slot.mu.Unlock()
	if old, ok := slot.records[key]; ok && old.proof.Sequence > sequence {
		return
	}
	if _, exists := slot.records[key]; !exists && len(slot.records) >= 256 {
		var oldest proofKey
		var oldestAt time.Time
		for key, entry := range slot.records {
			if !entry.proof.ExpiresAt.After(now) {
				delete(slot.records, key)
				continue
			}
			if oldestAt.IsZero() || entry.proof.ObservedAt.Before(oldestAt) {
				oldest, oldestAt = key, entry.proof.ObservedAt
			}
		}
		if len(slot.records) >= 256 {
			delete(slot.records, oldest)
		}
	}
	caps = append([]string(nil), caps...)
	sort.Strings(caps)
	entry := slot.records[key]
	observed, expires := now, now.Add(Lifetime)
	// A completed text-only turn is not evidence that a recently demonstrated
	// tool capability disappeared. Keep missing capabilities only within their
	// original lease; ordinary traffic must never renew a tool proof forever.
	if success && len(caps) > 0 && entry.valid && entry.proof.ExpiresAt.After(now) && !entry.proof.ObservedAt.After(now) {
		for _, capability := range entry.proof.Capabilities {
			if !containsCapability(caps, capability) {
				caps = append(caps, capability)
				observed, expires = entry.proof.ObservedAt, entry.proof.ExpiresAt
			}
		}
		sort.Strings(caps)
	}
	entry.proof = Proof{Binding: binding, Model: model, Capabilities: caps, ObservedAt: observed, ExpiresAt: expires, Sequence: sequence}
	entry.valid = success && len(caps) > 0
	if entry.valid {
		proof := entry.proof
		entry.lastSuccess = &proof
	} else {
		entry.lastNegative = &NegativeProof{Sequence: sequence, ObservedAt: now, Class: failure}
		if failure != FailureTransient {
			blocked := *entry.lastNegative
			entry.lastBlocked = &blocked
		}
	}
	slot.records[key] = entry
}

func containsCapability(caps []string, wanted string) bool {
	for _, capability := range caps {
		if capability == wanted {
			return true
		}
	}
	return false
}

func (s *Store) Lookup(binding Binding, model string, now time.Time) (Proof, bool) {
	key := proofKey{Binding: binding, Model: model}
	slot := s.slot(key)
	slot.mu.Lock()
	entry, ok := slot.records[key]
	slot.mu.Unlock()
	if !ok || !entry.valid || !entry.proof.ExpiresAt.After(now) || entry.proof.ObservedAt.After(now) {
		return Proof{}, false
	}
	entry.proof.Capabilities = append([]string(nil), entry.proof.Capabilities...)
	return entry.proof, true
}
