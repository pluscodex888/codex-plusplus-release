package auth

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// hotAdmissionMeta tracks the generation of the small existing-binding table.
// baseMainRevision is the routing_admission revision whose state is reflected
// by the hot rows. A mismatch is never guessed through: callers fall back to
// the original full-state CAS path.
type hotAdmissionMeta struct {
	revision         int64
	baseMainRevision int64
}

func boolInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

func (d *admissionDatabase) readHotMeta(queryer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}) (hotAdmissionMeta, error) {
	var meta hotAdmissionMeta
	err := queryer.QueryRowContext(context.Background(),
		"SELECT revision,base_main_revision FROM routing_admission_hot_meta WHERE id=1").Scan(&meta.revision, &meta.baseMainRevision)
	return meta, err
}

func (d *admissionDatabase) hotRevision() int64 {
	var revision int64
	if err := d.db.QueryRow("SELECT revision FROM routing_admission_hot_meta WHERE id=1").Scan(&revision); err != nil {
		return 0
	}
	return revision
}

// syncHotLeasesTx rebuilds only the small mutable lease projection. It runs
// in the same transaction as a full routing_admission write, so a process
// crash cannot expose a hot view from a different main revision.
func syncHotLeasesTx(tx *sql.Tx, state *admissionState, mainRevision int64) error {
	if _, err := tx.Exec("DELETE FROM routing_admission_hot_leases"); err != nil {
		return err
	}
	for _, event := range state.Events {
		if !event.Active || strings.TrimSpace(event.Version) == "" {
			continue
		}
		raw, err := json.Marshal(event)
		if err != nil {
			return err
		}
		if _, err = tx.Exec(`INSERT INTO routing_admission_hot_leases
			(lease_version,pool,user_id,session_id,card_id,active,card_disabled,event_json,base_main_revision,updated_at)
			VALUES (?,?,?,?,?,?,?,?,?,?)`, event.Version, normalizeAdmissionPool(event.Pool), event.UserID,
			event.SessionID, event.CardID, 1, boolInt(state.DisabledCards[event.CardID]), string(raw), mainRevision, time.Now().UnixNano()); err != nil {
			return err
		}
	}
	if _, err := tx.Exec("UPDATE routing_admission_hot_meta SET revision=revision+1,base_main_revision=? WHERE id=1", mainRevision); err != nil {
		return err
	}
	return nil
}

// overlayHotState replaces the corresponding lease versions in a decoded
// legacy state. New leases are not created by the hot path, but accepting a
// missing main row would hide history, so such a row is treated as corruption.
func (d *admissionDatabase) overlayHotState(state *admissionState, mainRevision int64) error {
	meta, err := d.readHotMeta(d.db)
	if err != nil {
		return err
	}
	if meta.baseMainRevision != mainRevision {
		// A newer main revision is authoritative; the next full transaction
		// rebuilds the projection. Never overlay an older hot row onto it.
		if meta.baseMainRevision < mainRevision {
			return nil
		}
		var count int
		if err := d.db.QueryRow("SELECT COUNT(*) FROM routing_admission_hot_leases").Scan(&count); err != nil {
			return err
		}
		if count != 0 {
			return errors.New("admission hot lease generation mismatch")
		}
		return nil
	}
	// Include inactive tombstones written by a hot completion/release.  The
	// legacy state still carries the corresponding historical event; overlaying
	// its inactive form keeps read-only status and the next full CAS consistent
	// without rewriting the large JSON blob on every request.
	rows, err := d.db.Query(`SELECT lease_version,event_json FROM routing_admission_hot_leases WHERE base_main_revision=?`, mainRevision)
	if err != nil {
		return err
	}
	defer rows.Close()
	byVersion := make(map[string]admissionEvent)
	for rows.Next() {
		var version, raw string
		if err := rows.Scan(&version, &raw); err != nil {
			return err
		}
		var event admissionEvent
		if err := json.Unmarshal([]byte(raw), &event); err != nil || event.Version != version {
			return errors.New("admission hot lease is invalid")
		}
		byVersion[version] = event
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for i := range state.Events {
		if event, ok := byVersion[state.Events[i].Version]; ok {
			state.Events[i] = event
			delete(byVersion, event.Version)
		}
	}
	if len(byVersion) != 0 {
		return errors.New("admission hot lease missing from main state")
	}
	return nil
}

func (d *admissionDatabase) overlayHotReadData(data *admissionReadData, mainRevision int64) error {
	meta, err := d.readHotMeta(d.readDB)
	if err != nil {
		return err
	}
	if meta.baseMainRevision != mainRevision {
		if meta.baseMainRevision < mainRevision {
			return nil
		}
		var count int
		if err := d.readDB.QueryRow("SELECT COUNT(*) FROM routing_admission_hot_leases").Scan(&count); err != nil {
			return err
		}
		if count != 0 {
			return errors.New("admission hot lease generation mismatch")
		}
		return nil
	}
	rows, err := d.readDB.Query(`SELECT lease_version,event_json FROM routing_admission_hot_leases WHERE base_main_revision=?`, mainRevision)
	if err != nil {
		return err
	}
	defer rows.Close()
	byVersion := make(map[string]admissionEvent)
	for rows.Next() {
		var version, raw string
		if err := rows.Scan(&version, &raw); err != nil {
			return err
		}
		var event admissionEvent
		if err := json.Unmarshal([]byte(raw), &event); err != nil || event.Version != version {
			return errors.New("admission hot lease is invalid")
		}
		byVersion[version] = event
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for i := range data.Events {
		if event, ok := byVersion[data.Events[i].Version]; ok {
			data.Events[i] = event
			delete(byVersion, event.Version)
		}
	}
	if len(byVersion) != 0 {
		return errors.New("admission hot lease missing from main state")
	}
	return nil
}

// tryAdmitExistingHot handles only an already active binding. New sessions,
// stale generations, and requests needing policy/expiry evaluation return
// handled=false so the original full transaction remains authoritative.
func (s *MemoryAdmissionStore) tryAdmitExistingHot(req AdmissionRequest, cfg AdmissionConfig) (AdmissionResult, bool) {
	if s == nil || s.backend == nil || req.CardID == "" || req.UserID == "" || req.SessionID == "" || req.RequestID == "" {
		return AdmissionResult{}, false
	}
	channel := strings.ToLower(strings.TrimSpace(req.Channel))
	if channel == "vip1" && strings.EqualFold(strings.TrimSpace(req.UserLevel), "D") {
		return AdmissionResult{Reason: "LEVEL_NOT_ELIGIBLE"}, true
	}
	if channel != "short" && (!req.TrustedIdentity || !req.LevelSnapshotFresh) {
		return AdmissionResult{}, false
	}
	if req.Now.IsZero() {
		req.Now = time.Now()
	}
	pool := normalizeAdmissionPool(req.Pool)
	d := s.backend
	d.mu.Lock()
	defer d.mu.Unlock()
	tx, err := d.db.BeginTx(context.Background(), nil)
	if err != nil {
		return AdmissionResult{}, false
	}
	rollback := func() (AdmissionResult, bool) { _ = tx.Rollback(); return AdmissionResult{}, false }
	var mainRevision int64
	if err := tx.QueryRow("SELECT revision FROM routing_admission WHERE id=1").Scan(&mainRevision); err != nil {
		return rollback()
	}
	var meta hotAdmissionMeta
	if err := tx.QueryRow("SELECT revision,base_main_revision FROM routing_admission_hot_meta WHERE id=1").Scan(&meta.revision, &meta.baseMainRevision); err != nil || meta.baseMainRevision != mainRevision {
		return rollback()
	}
	rows, err := tx.Query(`SELECT lease_version,event_json,card_disabled FROM routing_admission_hot_leases
		WHERE user_id=? AND session_id=? AND pool=? AND active=1`, req.UserID, req.SessionID, pool)
	if err != nil {
		return rollback()
	}
	var event admissionEvent
	var version string
	var cardDisabled int
	count := 0
	for rows.Next() {
		count++
		var raw string
		if err := rows.Scan(&version, &raw, &cardDisabled); err != nil || json.Unmarshal([]byte(raw), &event) != nil || event.Version != version {
			rows.Close()
			return rollback()
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return rollback()
	}
	if count == 0 {
		return rollback()
	}
	if count != 1 {
		return rollback()
	}
	if event.CardID != req.CardID {
		// Compatibility-mode identities are message-hash affinities rather than
		// trusted session claims.  The full admission path deliberately lets a
		// fallback reassign one after the previous card has drained.  The hot
		// projection must defer to that path instead of turning the same safe
		// reassignment into a false capacity failure.  Managed/trusted bindings
		// remain fenced below and continue to return a conflict.
		// Defer every compatibility-mode cross-card case to admitLocal. It
		// rechecks the durable routing policy while holding the authoritative
		// state lock; this avoids making a stale in-memory s.routing snapshot a
		// reason to weaken the managed/trusted fence.
		compatibilityReassignment := req.CompatibilityMode
		if compatibilityReassignment {
			return rollback()
		}
		_ = tx.Rollback()
		return AdmissionResult{Reason: "SESSION_CARD_BIND_CONFLICT"}, true
	}
	if cardDisabled != 0 {
		_ = tx.Rollback()
		return AdmissionResult{Reason: "CARD_DISABLED"}, true
	}
	if !event.Active || event.Version == "" || len(event.Requests) == 0 && req.Now.Sub(event.LastRequestAt) >= admissionIdleTimeout(event.Channel) {
		return rollback()
	}
	previous := event
	emailChanged := false
	if event.UserEmail == "" && strings.TrimSpace(req.UserEmail) != "" {
		event.UserEmail = strings.TrimSpace(req.UserEmail)
		emailChanged = true
	}
	limit, concurrentLimit := requestCardLimits(req, cfg)
	if req.ReserveOnly {
		// A reservation against an existing binding is a read-only affinity
		// check in admitLocal; it must not create an in-flight request.
		if err := tx.Commit(); err != nil {
			return AdmissionResult{}, false
		}
		return AdmissionResult{Allowed: true, ReusedBinding: true, Kind: "reused", HourlyLimit: limit, ConcurrentLimit: concurrentLimit, LeaseVersion: event.Version, Channel: event.Channel}, true
	}
	if _, exists := event.Requests[req.RequestID]; exists {
		if emailChanged {
			// The legacy path fills a missing email before checking duplicate
			// request IDs. Preserve that identity update without touching the
			// request counters or last-request timestamp.
			if !s.writeHotEventTx(tx, mainRevision, previous, event) {
				return AdmissionResult{}, false
			}
			return AdmissionResult{Allowed: true, ReusedBinding: true, Kind: event.Kind, HourlyLimit: limit, ConcurrentLimit: concurrentLimit, LeaseVersion: event.Version, Channel: event.Channel}, true
		}
		if err := tx.Commit(); err != nil {
			return AdmissionResult{}, false
		}
		return AdmissionResult{Allowed: true, ReusedBinding: true, Kind: event.Kind, HourlyLimit: limit, ConcurrentLimit: concurrentLimit, LeaseVersion: event.Version, Channel: event.Channel}, true
	} else {
		if event.Requests == nil {
			event.Requests = make(map[string]admissionRequestState)
		}
		event.LastRequestAt = req.Now
		event.DecisionReason = req.DecisionReason
		event.RequestCount++
		event.UserLevel = strings.ToUpper(req.UserLevel)
		event.Requests[req.RequestID] = admissionRequestState{StartedAt: req.Now, HeartbeatAt: req.Now, Streaming: req.Streaming}
	}
	raw, err := json.Marshal(event)
	if err != nil {
		return rollback()
	}
	result, err := tx.Exec(`UPDATE routing_admission_hot_leases SET event_json=?,active=1,updated_at=?
		WHERE lease_version=? AND base_main_revision=? AND active=1`, string(raw), time.Now().UnixNano(), event.Version, mainRevision)
	if err != nil {
		return rollback()
	}
	changed, err := result.RowsAffected()
	if err != nil || changed != 1 {
		return rollback()
	}
	if _, err = tx.Exec("UPDATE routing_admission_hot_meta SET revision=revision+1 WHERE id=1"); err != nil {
		return rollback()
	}
	if err = tx.Commit(); err != nil {
		return AdmissionResult{}, false
	}
	_ = cfg // existing-binding reuse does not recalculate limits in admitLocal.
	return AdmissionResult{Allowed: true, ReusedBinding: true, Kind: event.Kind, HourlyLimit: limit, ConcurrentLimit: concurrentLimit, LeaseVersion: event.Version, Channel: event.Channel}, true
}

// routingIdentityNeedsAdoption is a read-only proof used by the scheduler to
// avoid a full JSON CAS for an already canonical thread identity. It requests
// the original transaction only when a legacy codex: alias still exists.
func (s *MemoryAdmissionStore) routingIdentityNeedsAdoption(ctx context.Context, userID, sessionID string) (bool, error) {
	if s == nil || strings.TrimSpace(userID) == "" || strings.TrimSpace(sessionID) == "" {
		return false, nil
	}
	snapshot, err := s.readSnapshot(ctx, time.Now(), false)
	if err != nil {
		return false, err
	}
	legacy := "codex:" + sessionID
	for _, event := range snapshot.data.Events {
		if event.UserID == userID && event.SessionID == legacy {
			return true, nil
		}
	}
	if snapshot.data.Routing != nil {
		if _, ok := snapshot.data.Routing.Sessions[routingSessionKey(userID, legacy)]; ok {
			return true, nil
		}
	}
	return false, nil
}
