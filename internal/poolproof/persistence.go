package poolproof

import (
	"errors"
	"sort"
	"strings"
	"time"
)

type FailureClass string

const (
	FailureUnknown   FailureClass = "unknown"
	FailureTransient FailureClass = "transient"
	FailureRevoked   FailureClass = "revoked"
)

type NegativeProof struct {
	Sequence   uint64       `json:"sequence"`
	ObservedAt time.Time    `json:"observed_at"`
	Class      FailureClass `json:"class"`
}

type SavedProof struct {
	Current      Proof          `json:"current"`
	Valid        bool           `json:"valid"`
	LastSuccess  *Proof         `json:"last_success,omitempty"`
	LastNegative *NegativeProof `json:"last_negative,omitempty"`
	LastBlocked  *NegativeProof `json:"last_blocked,omitempty"`
}

type Checkpoint struct {
	SchemaVersion int          `json:"schema_version"`
	Sequence      uint64       `json:"sequence"`
	Records       []SavedProof `json:"records"`
}

// RecordFailure is called only with the actual original transport status. A
// model name in a template list cannot undo permission revocation.
func (s *Store) RecordFailure(binding Binding, model string, sequence uint64, status int) {
	class := FailureUnknown
	switch {
	case status == 401 || status == 403 || status == 404 || status == 410:
		class = FailureRevoked
	case status == 0 || status == 408 || status == 429 || status >= 500 && status <= 599:
		class = FailureTransient
	}
	s.finishClassified(binding, model, sequence, nil, false, class)
}

func cloneProof(proof *Proof) *Proof {
	if proof == nil {
		return nil
	}
	copy := *proof
	copy.Capabilities = append([]string(nil), proof.Capabilities...)
	return &copy
}

// RecoveryCandidate never renews a proof or marks it available. It is an
// internal prerequisite for one authorized real-user request on an exact leaf;
// current price, accepted configuration, health and a single-flight grant are
// separate mandatory checks at the execution boundary.
func (s *Store) RecoveryCandidate(binding Binding, model string, now time.Time) (Proof, string) {
	if s == nil {
		return Proof{}, "completion_store_unavailable"
	}
	key := proofKey{Binding: binding, Model: model}
	slot := s.slot(key)
	slot.mu.Lock()
	defer slot.mu.Unlock()
	entry, ok := slot.records[key]
	if !ok || entry.lastSuccess == nil {
		return Proof{}, "no_previous_complete_success"
	}
	previous := entry.lastSuccess
	if previous.ObservedAt.IsZero() || previous.ObservedAt.After(now) {
		return Proof{}, "completion_time_invalid"
	}
	if blocked := entry.lastBlocked; blocked != nil && blocked.Sequence >= previous.Sequence {
		if blocked.Class == FailureRevoked {
			return Proof{}, "completion_permission_revoked"
		}
		return Proof{}, "completion_failure_unclassified"
	}
	if negative := entry.lastNegative; negative != nil && negative.Sequence >= previous.Sequence && negative.Class != FailureTransient {
		if negative.Class == FailureRevoked {
			return Proof{}, "completion_permission_revoked"
		}
		return Proof{}, "completion_failure_unclassified"
	}
	return *cloneProof(previous), ""
}

// Checkpoint takes short, independent shard snapshots. Disk I/O belongs to the
// background owner, never this method or an upstream request callback.
func (s *Store) Checkpoint() Checkpoint {
	result := Checkpoint{SchemaVersion: 1}
	if s == nil {
		return result
	}
	for i := range s.shards {
		slot := &s.shards[i]
		slot.mu.Lock()
		for _, entry := range slot.records {
			saved := SavedProof{Current: *cloneProof(&entry.proof), Valid: entry.valid, LastSuccess: cloneProof(entry.lastSuccess)}
			if entry.lastNegative != nil {
				n := *entry.lastNegative
				saved.LastNegative = &n
			}
			if entry.lastBlocked != nil {
				n := *entry.lastBlocked
				saved.LastBlocked = &n
			}
			result.Records = append(result.Records, saved)
			if saved.Current.Sequence > result.Sequence {
				result.Sequence = saved.Current.Sequence
			}
		}
		slot.mu.Unlock()
	}
	if sequence := s.sequence.Load(); sequence > result.Sequence {
		result.Sequence = sequence
	}
	sort.Slice(result.Records, func(i, j int) bool {
		a, b := result.Records[i].Current, result.Records[j].Current
		return proofIdentity(a) < proofIdentity(b)
	})
	return result
}

func proofIdentity(p Proof) string {
	return p.ProviderID + "\x00" + p.Fingerprint + "\x00" + p.CredentialID + "\x00" + p.Protocol + "\x00" + p.Model
}

func proofAtom(s string) bool {
	return s != "" && len(s) <= 1024 && !strings.ContainsAny(s, "\x00\r\n")
}

// ValidateCheckpoint accepts metadata only, including expired history and
// negative tombstones. It does not interpret validation as present availability.
func ValidateCheckpoint(saved Checkpoint) error {
	invalid := errors.New("pool_proof_checkpoint_invalid")
	if saved.SchemaVersion != 1 || len(saved.Records) > 4096 || saved.Sequence == ^uint64(0) {
		return invalid
	}
	seen := map[string]bool{}
	checkProof := func(p Proof, valid bool) bool {
		if !proofAtom(p.ProviderID) || !proofAtom(p.Fingerprint) || !proofAtom(p.CredentialID) || !proofAtom(p.Protocol) || !proofAtom(p.Model) || p.Sequence == 0 || p.Sequence > saved.Sequence || p.ObservedAt.IsZero() || !p.ExpiresAt.After(p.ObservedAt) || p.ExpiresAt.Sub(p.ObservedAt) > Lifetime || len(p.Capabilities) > 16 {
			return false
		}
		if valid && len(p.Capabilities) == 0 {
			return false
		}
		for _, capability := range p.Capabilities {
			switch capability {
			case "text", "tools", "image_generation", "video_generation", "audio_generation":
			default:
				return false
			}
		}
		return true
	}
	for _, row := range saved.Records {
		id := proofIdentity(row.Current)
		if seen[id] || !checkProof(row.Current, row.Valid) {
			return invalid
		}
		seen[id] = true
		if p := row.LastSuccess; p != nil {
			if !checkProof(*p, true) || proofIdentity(*p) != id || p.Sequence > row.Current.Sequence || p.ObservedAt.After(row.Current.ObservedAt) {
				return invalid
			}
		}
		if row.Valid && (row.LastSuccess == nil || row.LastSuccess.Sequence != row.Current.Sequence) {
			return invalid
		}
		if n := row.LastNegative; n != nil {
			if n.Sequence == 0 || n.Sequence > row.Current.Sequence || n.ObservedAt.IsZero() || n.ObservedAt.After(row.Current.ObservedAt) {
				return invalid
			}
			switch n.Class {
			case FailureUnknown, FailureTransient, FailureRevoked:
			default:
				return invalid
			}
		}
		if !row.Valid && (row.LastNegative == nil || row.LastNegative.Sequence != row.Current.Sequence) {
			return invalid
		}
		if n := row.LastBlocked; n != nil {
			if n.Sequence == 0 || n.Sequence > row.Current.Sequence || n.ObservedAt.IsZero() || n.ObservedAt.After(row.Current.ObservedAt) || n.Class != FailureUnknown && n.Class != FailureRevoked {
				return invalid
			}
		}
		if n := row.LastNegative; n != nil && n.Class != FailureTransient && (row.LastBlocked == nil || row.LastBlocked.Sequence < n.Sequence) {
			return invalid
		}
	}
	return nil
}

// RestoreCheckpoint runs before accepting requests. Later in-process outcomes
// always win, and the global sequence advances beyond the restored journal.
// Original observation and expiry timestamps are copied verbatim.
func (s *Store) RestoreCheckpoint(saved Checkpoint) error {
	if s == nil {
		return errors.New("pool_proof_store_unavailable")
	}
	if err := ValidateCheckpoint(saved); err != nil {
		return err
	}
	// Startup restoration is atomic to observers. Validate every shard's final
	// capacity before mutating any record, so rejected files have no side effects.
	for i := range s.shards {
		s.shards[i].mu.Lock()
	}
	defer func() {
		for i := len(s.shards) - 1; i >= 0; i-- {
			s.shards[i].mu.Unlock()
		}
	}()
	additions := map[*shard]int{}
	for _, row := range saved.Records {
		key := proofKey{Binding: row.Current.Binding, Model: row.Current.Model}
		slot := s.slot(key)
		if _, exists := slot.records[key]; !exists {
			additions[slot]++
		}
	}
	for slot, count := range additions {
		if len(slot.records)+count > 256 {
			return errors.New("pool_proof_checkpoint_shard_capacity")
		}
	}
	for _, row := range saved.Records {
		key := proofKey{Binding: row.Current.Binding, Model: row.Current.Model}
		slot := s.slot(key)
		old, exists := slot.records[key]
		if !exists || old.proof.Sequence < row.Current.Sequence {
			entry := record{proof: *cloneProof(&row.Current), valid: row.Valid, lastSuccess: cloneProof(row.LastSuccess)}
			if row.LastNegative != nil {
				n := *row.LastNegative
				entry.lastNegative = &n
			}
			if row.LastBlocked != nil {
				n := *row.LastBlocked
				entry.lastBlocked = &n
			}
			slot.records[key] = entry
		}
	}
	for current := s.sequence.Load(); current < saved.Sequence; current = s.sequence.Load() {
		if s.sequence.CompareAndSwap(current, saved.Sequence) {
			break
		}
	}
	return nil
}
