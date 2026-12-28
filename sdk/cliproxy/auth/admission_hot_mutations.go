package auth

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"time"
)

// hotLeaseTx opens a small, version-fenced mutation transaction. It only
// succeeds when the hot projection describes the current legacy JSON revision;
// callers must fall back to the original full transaction otherwise.
func (s *MemoryAdmissionStore) hotLeaseTx() (*sql.Tx, int64, bool) {
	if s == nil || s.backend == nil {
		return nil, 0, false
	}
	d := s.backend
	d.mu.Lock()
	tx, err := d.db.BeginTx(context.Background(), nil)
	if err != nil {
		d.mu.Unlock()
		return nil, 0, false
	}
	var mainRevision, baseRevision int64
	if err = tx.QueryRow("SELECT revision FROM routing_admission WHERE id=1").Scan(&mainRevision); err != nil {
		_ = tx.Rollback()
		d.mu.Unlock()
		return nil, 0, false
	}
	if err = tx.QueryRow("SELECT base_main_revision FROM routing_admission_hot_meta WHERE id=1").Scan(&baseRevision); err != nil || baseRevision != mainRevision {
		_ = tx.Rollback()
		d.mu.Unlock()
		return nil, 0, false
	}
	return tx, mainRevision, true
}

func (s *MemoryAdmissionStore) finishHotLeaseTx(tx *sql.Tx, changed bool) bool {
	if tx == nil || s == nil || s.backend == nil {
		return false
	}
	if changed {
		if _, err := tx.Exec("UPDATE routing_admission_hot_meta SET revision=revision+1 WHERE id=1"); err != nil {
			_ = tx.Rollback()
			s.backend.mu.Unlock()
			return false
		}
	}
	if err := tx.Commit(); err != nil {
		s.backend.mu.Unlock()
		return false
	}
	s.backend.mu.Unlock()
	return true
}

func hotLeaseEventMatches(ref admissionReference, event admissionEvent) bool {
	if event.Version != ref.Version || event.UserID != ref.UserID || event.CardID != ref.CardID {
		return false
	}
	return event.SessionID == ref.SessionID || "codex:"+event.SessionID == ref.SessionID
}

// tryUpdateRequestHot updates a heartbeat or removes one completed request
// without rewriting the full routing journal. It returns handled=false when
// the hot generation is unavailable, so the caller uses the legacy CAS path.
func (s *MemoryAdmissionStore) tryUpdateRequestHot(ref admissionReference, finished bool, now time.Time) bool {
	tx, mainRevision, ok := s.hotLeaseTx()
	if !ok {
		return false
	}
	var version, raw string
	err := tx.QueryRow(`SELECT lease_version,event_json FROM routing_admission_hot_leases
		WHERE lease_version=? AND user_id=? AND card_id=? AND base_main_revision=?`,
		ref.Version, ref.UserID, ref.CardID, mainRevision).Scan(&version, &raw)
	if err == sql.ErrNoRows {
		_ = tx.Rollback()
		s.backend.mu.Unlock()
		return false
	}
	if err != nil {
		_ = tx.Rollback()
		s.backend.mu.Unlock()
		return false
	}
	var event admissionEvent
	if err = json.Unmarshal([]byte(raw), &event); err != nil || version != event.Version || !hotLeaseEventMatches(ref, event) {
		_ = tx.Rollback()
		s.backend.mu.Unlock()
		return false
	}
	if !event.Active {
		return s.finishHotLeaseTx(tx, false)
	}
	previous := event
	request, exists := event.Requests[ref.RequestID]
	if !exists {
		return s.finishHotLeaseTx(tx, false)
	}
	if finished {
		delete(event.Requests, ref.RequestID)
		if len(event.Requests) == 0 && s.hotCardDisabled(tx, event.Version) {
			event.Active, event.ReleaseReason, event.ReleasedAt = false, "card_disabled", now.UTC()
		} else if ref.Ephemeral && len(event.Requests) == 0 {
			event.Active, event.ReleaseReason, event.ReleasedAt = false, "request_completed", now.UTC()
		}
	} else {
		request.HeartbeatAt = now
		event.Requests[ref.RequestID] = request
	}
	return s.writeHotEventTx(tx, mainRevision, previous, event)
}

func (s *MemoryAdmissionStore) hotCardDisabled(tx *sql.Tx, version string) bool {
	var disabled int
	if err := tx.QueryRow("SELECT card_disabled FROM routing_admission_hot_leases WHERE lease_version=?", version).Scan(&disabled); err != nil {
		return false
	}
	return disabled != 0
}

func (s *MemoryAdmissionStore) writeHotEventTx(tx *sql.Tx, mainRevision int64, previous, event admissionEvent) bool {
	if previous.Active && !event.Active {
		if err := appendAdmissionAudit(tx, []admissionEvent{previous}, []admissionEvent{event}); err != nil {
			_ = tx.Rollback()
			s.backend.mu.Unlock()
			return false
		}
	}
	raw, err := json.Marshal(event)
	if err != nil {
		_ = tx.Rollback()
		s.backend.mu.Unlock()
		return false
	}
	active := 0
	if event.Active {
		active = 1
	}
	result, err := tx.Exec(`UPDATE routing_admission_hot_leases SET event_json=?,active=?,updated_at=?
		WHERE lease_version=? AND base_main_revision=?`, string(raw), active, time.Now().UnixNano(), event.Version, mainRevision)
	if err != nil {
		_ = tx.Rollback()
		s.backend.mu.Unlock()
		return false
	}
	changed, err := result.RowsAffected()
	if err != nil || changed != 1 {
		_ = tx.Rollback()
		s.backend.mu.Unlock()
		return false
	}
	return s.finishHotLeaseTx(tx, true)
}

func (s *MemoryAdmissionStore) tryRejectRequestHot(ref admissionReference, now time.Time) bool {
	tx, mainRevision, ok := s.hotLeaseTx()
	if !ok {
		return false
	}
	var version, raw string
	err := tx.QueryRow(`SELECT lease_version,event_json FROM routing_admission_hot_leases
		WHERE lease_version=? AND user_id=? AND card_id=? AND base_main_revision=?`,
		ref.Version, ref.UserID, ref.CardID, mainRevision).Scan(&version, &raw)
	if err == sql.ErrNoRows {
		_ = tx.Rollback()
		s.backend.mu.Unlock()
		return false
	}
	if err != nil {
		_ = tx.Rollback()
		s.backend.mu.Unlock()
		return false
	}
	var event admissionEvent
	if err = json.Unmarshal([]byte(raw), &event); err != nil || version != event.Version || !hotLeaseEventMatches(ref, event) {
		_ = tx.Rollback()
		s.backend.mu.Unlock()
		return false
	}
	if !event.Active {
		return s.finishHotLeaseTx(tx, false)
	}
	previous := event
	if _, exists := event.Requests[ref.RequestID]; !exists {
		return s.finishHotLeaseTx(tx, false)
	}
	delete(event.Requests, ref.RequestID)
	event.RequestCount--
	if event.RequestCount < 0 {
		event.RequestCount = 0
	}
	if len(event.Requests) == 0 && s.hotCardDisabled(tx, event.Version) {
		event.Active, event.ReleaseReason, event.ReleasedAt = false, "card_disabled", now.UTC()
	} else if event.RequestCount == 0 && !event.Reserved {
		event.Active, event.Counted, event.ReleaseReason, event.ReleasedAt = false, false, "admission_rejected", now.UTC()
	}
	return s.writeHotEventTx(tx, mainRevision, previous, event)
}

func (s *MemoryAdmissionStore) tryReleaseForPoolHot(cardID, userID, sessionID, channel, pool, reason string, now time.Time) (bool, error) {
	tx, mainRevision, ok := s.hotLeaseTx()
	if !ok {
		return false, nil
	}
	query := `SELECT lease_version,event_json FROM routing_admission_hot_leases
		WHERE user_id=? AND session_id=? AND active=1 AND base_main_revision=?`
	args := []any{userID, sessionID, mainRevision}
	if pool != "" {
		query += " AND pool=?"
		args = append(args, normalizeAdmissionPool(pool))
	}
	rows, err := tx.Query(query, args...)
	if err != nil {
		_ = tx.Rollback()
		s.backend.mu.Unlock()
		return false, nil
	}
	type hotRow struct {
		version string
		event   admissionEvent
	}
	var matches []hotRow
	for rows.Next() {
		var version, raw string
		if err = rows.Scan(&version, &raw); err != nil {
			rows.Close()
			_ = tx.Rollback()
			s.backend.mu.Unlock()
			return false, nil
		}
		var event admissionEvent
		if json.Unmarshal([]byte(raw), &event) != nil || event.Version != version {
			rows.Close()
			_ = tx.Rollback()
			s.backend.mu.Unlock()
			return false, nil
		}
		if event.CardID == cardID && strings.EqualFold(event.Channel, channel) && (pool == "" || normalizeAdmissionPool(event.Pool) == normalizeAdmissionPool(pool)) {
			matches = append(matches, hotRow{version: version, event: event})
		}
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		_ = tx.Rollback()
		s.backend.mu.Unlock()
		return false, nil
	}
	rows.Close()
	// The legacy releaseLocalForPool/releaseLocal mutates the first matching
	// event only. Multiple active rows indicate a duplicate/corrupt binding;
	// fall back to the full CAS path instead of silently releasing all rows.
	if len(matches) != 1 {
		_ = tx.Rollback()
		s.backend.mu.Unlock()
		return false, nil
	}
	// releaseLocalForPool changes only the first matching event. Multiple
	// active rows are an invariant violation; let the full state path resolve
	// it rather than releasing several leases under the hot shortcut.
	if len(matches) > 1 {
		_ = tx.Rollback()
		s.backend.mu.Unlock()
		return false, nil
	}
	for _, match := range matches {
		previous := match.event
		event := previous
		event.Active, event.ReleaseReason, event.ReleasedAt = false, strings.ToLower(strings.TrimSpace(reason)), now.UTC()
		raw, marshalErr := json.Marshal(event)
		if marshalErr != nil {
			_ = tx.Rollback()
			s.backend.mu.Unlock()
			return false, nil
		}
		if err = appendAdmissionAudit(tx, []admissionEvent{previous}, []admissionEvent{event}); err != nil {
			_ = tx.Rollback()
			s.backend.mu.Unlock()
			return false, nil
		}
		if _, err = tx.Exec(`UPDATE routing_admission_hot_leases SET event_json=?,active=0,updated_at=?
			WHERE lease_version=? AND base_main_revision=? AND active=1`, string(raw), time.Now().UnixNano(), match.version, mainRevision); err != nil {
			_ = tx.Rollback()
			s.backend.mu.Unlock()
			return false, nil
		}
	}
	if !s.finishHotLeaseTx(tx, true) {
		return false, nil
	}
	return true, nil
}
