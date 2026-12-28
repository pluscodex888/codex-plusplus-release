package auth

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	log "github.com/sirupsen/logrus"
	_ "modernc.org/sqlite"
)

type admissionDatabase struct {
	db        *sql.DB
	readDB    *sql.DB // Independent WAL reader; never queues behind the writer connection.
	mu        sync.Mutex
	readGate  chan struct{}
	readCache atomic.Pointer[admissionReadSnapshot]
	stop      chan struct{}
	closeOnce sync.Once
}

type admissionState struct {
	SchemaVersion int `json:"schema_version"`
	Events        []admissionEvent
	Policy        AdmissionConfig
	// Policies stores per-card-pool overrides. Policy remains the legacy/default
	// value so older readers can still open a migrated state safely.
	Policies              map[string]AdmissionConfig `json:"policies,omitempty"`
	Matching              bool
	AssignmentEpoch       uint64
	DisabledCards         map[string]bool
	Routing               *userRoutingState
	routingBaseline       []admissionEvent
	routingPolicyBaseline string
	// This immutable index is valid only before the transaction's first mutation.
	// Card clearing consumes it directly; it is never part of persistent JSON.
	sourceCardIndex  map[string][]int
	knowsCardSession func(AdmissionRequest) (bool, error)
}

func decodeAdmissionState(raw string) (admissionState, error) {
	var state admissionState
	err := json.Unmarshal([]byte(raw), &state)
	if err == nil && state.SchemaVersion > routingSchemaVersion {
		return state, errors.New("admission writer schema is newer than this binary")
	}
	if err == nil && state.Routing == nil {
		state.Routing = newUserRoutingState(time.Now())
	}
	if err == nil {
		state.Routing.Policy = normalizeUserRoutingPolicy(state.Routing.Policy)
	}
	if err == nil {
		err = state.Routing.initialize()
	}
	if state.Policies == nil {
		state.Policies = make(map[string]AdmissionConfig)
	}
	state.SchemaVersion = routingSchemaVersion
	return state, err
}

// NewPersistentAdmissionStore shares a durable admission authority across processes
// using the same database path. Compare-and-swap fences every lease and counter update.
func NewPersistentAdmissionStore(path string, policy AdmissionConfig, matching bool) (*MemoryAdmissionStore, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("admission database path is required")
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	uriPath := filepath.ToSlash(path)
	if !strings.HasPrefix(uriPath, "/") {
		uriPath = "/" + uriPath
	}
	uri := (&url.URL{Scheme: "file", Path: uriPath}).String()
	db, err := sql.Open("sqlite", uri+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	backend := &admissionDatabase{db: db, readGate: make(chan struct{}, 1), stop: make(chan struct{})}
	if _, err = db.Exec("CREATE TABLE IF NOT EXISTS routing_card_sessions (identity TEXT PRIMARY KEY)"); err != nil {
		db.Close()
		return nil, err
	}
	if _, err = db.Exec("CREATE TABLE IF NOT EXISTS routing_admission (id INTEGER PRIMARY KEY, revision BIGINT NOT NULL, state TEXT NOT NULL)"); err != nil {
		db.Close()
		return nil, err
	}
	if _, err = db.Exec("CREATE TABLE IF NOT EXISTS routing_admission_audit (id INTEGER PRIMARY KEY AUTOINCREMENT, occurred_at BIGINT NOT NULL, event TEXT NOT NULL, card_id TEXT NOT NULL, user_id TEXT NOT NULL, session_digest TEXT NOT NULL, session_id TEXT NOT NULL, channel TEXT NOT NULL, last_message_at BIGINT NOT NULL, lease_version TEXT NOT NULL, reason TEXT NOT NULL)"); err != nil {
		db.Close()
		return nil, err
	}
	if _, err = db.Exec("CREATE TABLE IF NOT EXISTS routing_level_nonces (nonce TEXT PRIMARY KEY, expires_at BIGINT NOT NULL)"); err != nil {
		db.Close()
		return nil, err
	}
	// Existing bindings are updated on every model request. Keep their hot
	// mutable state in a small row so a large routing journal does not have to
	// be decoded and rewritten for the common reuse path. The authoritative
	// routing_admission JSON remains the durable history and full-state source;
	// hot rows are synchronized in the same SQLite transaction by transact.
	if _, err = db.Exec(`CREATE TABLE IF NOT EXISTS routing_admission_hot_meta (
		id INTEGER PRIMARY KEY CHECK (id=1),
		revision BIGINT NOT NULL,
		base_main_revision BIGINT NOT NULL
	)`); err != nil {
		db.Close()
		return nil, err
	}
	if _, err = db.Exec(`CREATE TABLE IF NOT EXISTS routing_admission_hot_leases (
		lease_version TEXT PRIMARY KEY,
		pool TEXT NOT NULL,
		user_id TEXT NOT NULL,
		session_id TEXT NOT NULL,
		card_id TEXT NOT NULL,
		active INTEGER NOT NULL,
		card_disabled INTEGER NOT NULL DEFAULT 0,
		event_json TEXT NOT NULL,
		base_main_revision BIGINT NOT NULL,
		updated_at BIGINT NOT NULL
	)`); err != nil {
		db.Close()
		return nil, err
	}
	if _, err = db.Exec("ALTER TABLE routing_admission_hot_leases ADD COLUMN card_disabled INTEGER NOT NULL DEFAULT 0"); err != nil && !strings.Contains(strings.ToLower(err.Error()), "duplicate column") {
		db.Close()
		return nil, err
	}
	if _, err = db.Exec(`CREATE INDEX IF NOT EXISTS routing_admission_hot_session
		ON routing_admission_hot_leases(user_id, session_id, pool)`); err != nil {
		db.Close()
		return nil, err
	}
	if _, err = db.Exec("INSERT OR IGNORE INTO routing_admission_hot_meta (id,revision,base_main_revision) VALUES (1,0,0)"); err != nil {
		db.Close()
		return nil, err
	}
	// Old binaries drop unknown JSON fields. Enforce the writer floor in SQLite,
	// not only in code that those binaries never execute.
	if _, err = db.Exec(`CREATE TRIGGER IF NOT EXISTS routing_admission_writer_floor BEFORE UPDATE ON routing_admission
		WHEN COALESCE(json_extract(OLD.state, '$.schema_version'), 0) >= 2
		AND COALESCE(json_extract(NEW.state, '$.schema_version'), 0) < json_extract(OLD.state, '$.schema_version')
		BEGIN SELECT RAISE(ABORT, 'admission writer schema downgrade'); END`); err != nil {
		db.Close()
		return nil, err
	}
	initial, err := json.Marshal(admissionState{SchemaVersion: routingSchemaVersion, Policy: policy.normalized(), Policies: map[string]AdmissionConfig{}, Matching: matching, Routing: newUserRoutingState(time.Now())})
	if err != nil {
		db.Close()
		return nil, err
	}
	if _, err = db.Exec("INSERT OR IGNORE INTO routing_admission (id,revision,state) VALUES (1,0,?)", string(initial)); err != nil {
		db.Close()
		return nil, err
	}
	store := &MemoryAdmissionStore{backend: backend}
	if _, err = backend.transact(func(state *admissionState) error { return nil }); err != nil {
		db.Close()
		return nil, err
	}
	backend.readDB, err = sql.Open("sqlite", uri+"?mode=ro&_pragma=busy_timeout(5000)&_pragma=query_only(1)")
	if err == nil {
		backend.readDB.SetMaxOpenConns(1)
		err = backend.readDB.Ping()
	}
	if err != nil {
		if backend.readDB != nil {
			backend.readDB.Close()
		}
		db.Close()
		return nil, err
	}
	go store.runCleanup()
	return store, nil
}

func (s *MemoryAdmissionStore) Close() error {
	if s.backend != nil {
		s.backend.closeOnce.Do(func() { close(s.backend.stop) })
		return errors.Join(s.backend.readDB.Close(), s.backend.db.Close())
	}
	return nil
}

// transact retries only a conflicting revision. No process-local snapshot can
// overwrite another instance's successful lease or clear its rolling history.
func (d *admissionDatabase) transact(change func(*admissionState) error) (int64, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for attempt := 0; attempt < 32; attempt++ {
		var revision int64
		var raw string
		if err := d.db.QueryRowContext(context.Background(), "SELECT revision,state FROM routing_admission WHERE id=1").Scan(&revision, &raw); err != nil {
			return 0, err
		}
		state, err := decodeAdmissionState(raw)
		if err != nil {
			return 0, fmt.Errorf("admission state is invalid: %w", err)
		}
		if err := d.overlayHotState(&state, revision); err != nil {
			return 0, fmt.Errorf("admission hot state is invalid: %w", err)
		}
		if cached := d.readCache.Load(); cached != nil && cached.revision == revision {
			state.sourceCardIndex = cached.byCard
		}
		previous := copyAdmissionEvents(state.Events)
		state.knowsCardSession = d.knowsCardSession
		state.beginRoutingChanges()
		if err := change(&state); err != nil {
			return revision, err
		}
		state.flushRoutingChanges(time.Now())
		next, err := json.Marshal(state)
		if err != nil {
			return revision, err
		}
		snapshot := snapshotFromState(revision, &state)
		if err := snapshot.validate(); err != nil {
			return revision, err
		}
		if string(next) == raw {
			// An upgraded process may open a legacy database before the hot
			// projection has been seeded. Synchronize that projection without
			// manufacturing a main-state revision or dropping history.
			var hotBase int64
			if err := d.db.QueryRow("SELECT base_main_revision FROM routing_admission_hot_meta WHERE id=1").Scan(&hotBase); err != nil {
				return revision, err
			}
			if hotBase != revision {
				tx, err := d.db.BeginTx(context.Background(), nil)
				if err != nil {
					return revision, err
				}
				if err = syncHotLeasesTx(tx, &state, revision); err != nil {
					tx.Rollback()
					return revision, err
				}
				if err = tx.Commit(); err != nil {
					return revision, err
				}
			}
			snapshot.hotRevision = d.hotRevision()
			d.publishReadSnapshot(snapshot)
			return revision, nil
		}
		tx, err := d.db.BeginTx(context.Background(), nil)
		if err != nil {
			return revision, err
		}
		result, err := tx.Exec("UPDATE routing_admission SET state=?,revision=revision+1 WHERE id=1 AND revision=?", string(next), revision)
		if err != nil {
			tx.Rollback()
			return revision, err
		}
		count, err := result.RowsAffected()
		if err != nil {
			tx.Rollback()
			return revision, err
		}
		if count == 0 {
			tx.Rollback()
			continue
		}
		if err = appendAdmissionAudit(tx, previous, state.Events); err != nil {
			tx.Rollback()
			return revision, err
		}
		if err = syncHotLeasesTx(tx, &state, revision+1); err != nil {
			tx.Rollback()
			return revision, err
		}
		if err = tx.Commit(); err != nil {
			return revision, err
		}
		snapshot.revision = revision + 1
		snapshot.hotRevision = d.hotRevision()
		d.publishReadSnapshot(snapshot)
		return revision + 1, nil
	}
	return 0, errors.New("admission state contention")
}

func (s *MemoryAdmissionStore) Admit(req AdmissionRequest, cfg AdmissionConfig) AdmissionResult {
	if req.Now.IsZero() {
		req.Now = time.Now()
	}
	if result, handled := s.tryAdmitExistingHot(req, cfg); handled {
		if !result.Allowed {
			log.WithFields(log.Fields{"event": "routing_admission_rejected", "card_id": req.CardID, "user_id": req.UserID, "reason": result.Reason}).Info("routing admission rejected")
		}
		return result
	}
	var result AdmissionResult
	err := s.routingTransaction(req.Now, cfg, func(state *admissionState) error {
		if state.DisabledCards[req.CardID] {
			result = AdmissionResult{Reason: "CARD_DISABLED"}
			return nil
		}
		local := &MemoryAdmissionStore{events: state.Events, routing: state.Routing, disabledCards: state.DisabledCards}
		if state.knowsCardSession != nil {
			var err error
			req.knownCardSession, err = state.knowsCardSession(req)
			if err != nil {
				return err
			}
		}
		effective := state.Policy
		if pool := normalizeAdmissionPool(req.Pool); pool != "default" {
			if override, ok := state.Policies[pool]; ok {
				effective = override
			}
		}
		result = local.admitLocal(req, effective)
		state.Events = local.events
		if req.TrustedIdentity && validRoutingID(req.UserID) && validRoutingID(req.SessionID) {
			key := routingSessionKey(req.UserID, req.SessionID)
			if _, exists := state.Routing.Sessions[key]; !exists {
				state.Routing.Sessions[key] = routingRegistration{SourceID: "managed-relay"}
			}
		}
		return nil
	})
	if err != nil {
		log.WithError(err).Error("admission_store_unavailable")
		return AdmissionResult{Reason: "ADMISSION_STORE_UNAVAILABLE"}
	}
	if !result.Allowed {
		log.WithFields(log.Fields{"event": "routing_admission_rejected", "card_id": req.CardID, "user_id": req.UserID, "reason": result.Reason}).Info("routing admission rejected")
	}
	return result
}

func (s *MemoryAdmissionStore) Release(cardID, userID, sessionID, channel, reason string, now time.Time) {
	if handled, _ := s.tryReleaseForPoolHot(cardID, userID, sessionID, channel, "", reason, now); handled {
		return
	}
	s.mutateEvents(func(local *MemoryAdmissionStore) { local.releaseLocal(cardID, userID, sessionID, channel, reason, now) })
}

// ReleaseForPool leaves other pools' bindings intact, even when a credential
// belongs to several pools and the user keeps the same conversation ID.
func (s *MemoryAdmissionStore) ReleaseForPool(cardID, userID, sessionID, channel, pool, reason string, now time.Time) {
	if handled, _ := s.tryReleaseForPoolHot(cardID, userID, sessionID, channel, pool, reason, now); handled {
		return
	}
	s.mutateEvents(func(local *MemoryAdmissionStore) {
		local.releaseLocalForPool(cardID, userID, sessionID, channel, normalizeAdmissionPool(pool), reason, now)
	})
}

// ReleaseCardBindings releases every active user/session lease currently bound
// to one card. In-flight requests keep their old lease version and therefore
// cannot mutate a replacement binding after the operator clears the card.
func (s *MemoryAdmissionStore) ReleaseCardBindings(cardID, reason string, now time.Time) (int, error) {
	cardID = strings.TrimSpace(cardID)
	if s == nil || cardID == "" {
		return 0, nil
	}
	if strings.TrimSpace(reason) == "" {
		reason = "manual_card_binding_clear"
	}
	released := 0
	err := s.routingTransaction(now, AdmissionConfig{}, func(state *admissionState) error {
		released = 0 // A conflicting CAS retries against a fresh authoritative state.
		index := state.sourceCardIndex
		if index == nil {
			index = indexAdmissionCards(state.Events)
		}
		for _, i := range index[cardID] {
			event := &state.Events[i]
			if !event.Active || event.CardID != cardID {
				continue
			}
			event.Active = false
			event.ReleaseReason = reason
			event.ReleasedAt = now.UTC()
			released++
		}
		return nil
	})
	return released, err
}

func (s *MemoryAdmissionStore) ReleaseAll(reason string, now time.Time) {
	s.mutateEvents(func(local *MemoryAdmissionStore) {
		local.mu.Lock()
		defer local.mu.Unlock()
		for i := range local.events {
			if local.events[i].Active {
				local.events[i].Active = false
				local.events[i].ReleaseReason = reason
				local.events[i].ReleasedAt = now
			}
		}
	})
}

func (s *MemoryAdmissionStore) mutateEvents(change func(*MemoryAdmissionStore)) {
	err := s.routingTransaction(time.Now(), AdmissionConfig{}, func(state *admissionState) error {
		local := &MemoryAdmissionStore{events: state.Events, routing: state.Routing, disabledCards: state.DisabledCards}
		change(local)
		state.Events = local.events
		return nil
	})
	if err != nil {
		log.WithError(err).Error("admission_state_update_failed")
	}
}

func (s *MemoryAdmissionStore) CardStatus(cardID, channel string, now time.Time, cfg AdmissionConfig) CardAdmissionStatus {
	return s.CardStatusForPool(cardID, channel, "", now, cfg)
}

// CardStatusForPool reports admission state using the policy assigned to a
// credential pool. An empty pool preserves the legacy/default policy.
func (s *MemoryAdmissionStore) CardStatusForPool(cardID, channel, pool string, now time.Time, cfg AdmissionConfig) CardAdmissionStatus {
	pool = normalizeAdmissionPool(pool)
	snapshot, err := s.readSnapshot(context.Background(), now, true)
	if err != nil {
		log.WithError(err).Error("admission_query_failed")
		return CardAdmissionStatus{Error: "ADMISSION_STORE_UNAVAILABLE"}
	}
	effective := snapshot.data.Policy
	if s.backend == nil && (cfg != (AdmissionConfig{}) || effective == (AdmissionConfig{})) {
		effective = cfg
	}
	if pool != "default" {
		if override, ok := snapshot.data.Policies[pool]; ok {
			effective = override
		}
	}
	local := &MemoryAdmissionStore{events: copyAdmissionEvents(snapshot.cardEvents(cardID)), disabledCards: snapshot.data.DisabledCards}
	result := local.cardStatusLocal(cardID, channel, now, effective)
	result.PolicyVersion = AdmissionPolicyVersion(effective, snapshot.data.Matching)
	result.Version = snapshot.revision
	return result
}

func AdmissionPolicyVersion(cfg AdmissionConfig, matching bool) string {
	values := cfg.normalized()
	digest := sha256.Sum256([]byte(fmt.Sprintf("idle60-20-return24h-1-d-no-vip1/%d/%d/%d/%d/%t", values.Vip2NewSessionsPerHour, values.Vip1NewSessionsPerHour, values.Vip2MaxConcurrent, values.Vip1MaxConcurrent, matching)))
	return hex.EncodeToString(digest[:8])
}

func (s *MemoryAdmissionStore) SetPolicy(cfg AdmissionConfig, matching bool, previousMatching ...bool) error {
	if err := cfg.Validate(); err != nil {
		return err
	}
	return s.routingTransaction(time.Now(), cfg, func(state *admissionState) error {
		if s.backend == nil && len(previousMatching) > 0 {
			state.Matching = previousMatching[0]
		}
		if state.Routing.Managed && matching != state.Routing.Policy.Enabled {
			return errors.New("ROUTING_POLICY_MANAGED")
		}
		if state.Matching != matching {
			state.resetAssignments(time.Now())
		}
		state.Policy = cfg
		state.Matching = matching
		return nil
	})
}

// resetAssignments releases affinity leases but retains accounting/history and
// request generations. Running executions are not cancelled by a mode change.
func (state *admissionState) resetAssignments(now time.Time) {
	state.AssignmentEpoch++
	for i := range state.Events {
		event := &state.Events[i]
		if event.Active {
			event.Active = false
			event.ReleaseReason = "routing_mode_changed"
			event.ReleasedAt = now
		}
	}
	clear(state.Routing.Decisions)
}
