package auth

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"time"
)

func (s *MemoryAdmissionStore) runCleanup() {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-s.backend.stop:
			return
		case now := <-ticker.C:
			s.Sweep(now)
		}
	}
}

// Sweep uses the same CAS as renewals; a concurrent heartbeat wins or cleanup
// rereads the new generation. A dead process stops heartbeating after two minutes.
func (s *MemoryAdmissionStore) Sweep(now time.Time) {
	s.mutateEvents(func(local *MemoryAdmissionStore) {
		local.mu.Lock()
		defer local.mu.Unlock()
		local.expireAndPruneLocked(now)
	})
}
func appendAdmissionAudit(tx *sql.Tx, previous, next []admissionEvent) error {
	old := map[string]admissionEvent{}
	for _, event := range previous {
		old[event.Version] = event
	}
	for _, event := range next {
		prior, exists := old[event.Version]
		delete(old, event.Version)
		action := ""
		if !exists {
			action = "admitted"
		} else if prior.Active && !event.Active {
			action = "released"
		}
		if action == "" {
			continue
		}
		if err := rememberCardSessionTx(tx, event); err != nil {
			return err
		}
		digest := sha256.Sum256([]byte(event.SessionID))
		reason := event.Kind
		if action == "released" {
			reason = event.ReleaseReason
		}
		if _, err := tx.Exec("INSERT INTO routing_admission_audit (occurred_at,event,card_id,user_id,session_digest,session_id,channel,last_message_at,lease_version,reason) VALUES (?,?,?,?,?,?,?,?,?,?)", time.Now().Unix(), action, event.CardID, event.UserID, hex.EncodeToString(digest[:]), event.SessionID, event.Channel, event.LastRequestAt.Unix(), event.Version, reason); err != nil {
			return err
		}
	}
	for _, event := range old {
		if err := rememberCardSessionTx(tx, event); err != nil {
			return err
		}
		if event.Active {
			event.Active = false
			event.ReleaseReason = "idle_timeout"
			if err := appendAdmissionAudit(tx, []admissionEvent{old[event.Version]}, []admissionEvent{event}); err != nil {
				return err
			}
		}
	}
	return nil
}
