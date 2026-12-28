package auth

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"sort"
	"strings"
	"time"
)

// admissionReadData contains scheduling facts and the small immutable routing
// identity/revision view needed by read-only session status. It deliberately
// excludes the routing event journal, nonces, decisions and raw JSON.
type admissionReadData struct {
	SchemaVersion   int `json:"schema_version"`
	Events          []admissionEvent
	Policy          AdmissionConfig
	Policies        map[string]AdmissionConfig `json:"policies,omitempty"`
	Matching        bool
	AssignmentEpoch uint64
	DisabledCards   map[string]bool
	Routing         *admissionReadRouting
}

type admissionReadRouting struct {
	Managed              bool                           `json:"managed"`
	Policy               UserRoutingPolicy              `json:"policy"`
	HistoryCompleteSince time.Time                      `json:"history_complete_since"`
	PolicyVersion        string                         `json:"policy_version"`
	CatalogVersion       string                         `json:"catalog_version"`
	CapacityRevision     uint64                         `json:"capacity_revision"`
	CapacityInputDigest  string                         `json:"capacity_input_digest"`
	Sessions             map[string]routingRegistration `json:"sessions,omitempty"`
	SessionRevisions     map[string]uint64              `json:"session_revisions,omitempty"`
	UserRevisions        map[string]uint64              `json:"user_revisions,omitempty"`
}

// A published snapshot is immutable. Indices contain offsets into the same
// compact lease slice rather than additional serialized or mutable copies.
type admissionReadSnapshot struct {
	revision int64
	// hotRevision invalidates the read cache for an existing-binding mutation
	// that intentionally leaves the legacy routing JSON revision unchanged.
	hotRevision int64
	// Only full-state decoding/validation may establish this process-local
	// proof. Compact cold/cross-process loads deliberately leave it false.
	fullStateValidated bool
	data               admissionReadData
	byEmail            map[string]map[string][]int
	emailsByUser       map[string][]string
	byCard             map[string][]int
	byPool             map[string][]int
	byVersion          map[string]int
}

func snapshotFromState(revision int64, state *admissionState) *admissionReadSnapshot {
	data := admissionReadData{
		SchemaVersion: state.SchemaVersion, Events: copyAdmissionEvents(state.Events),
		Policy: state.Policy, Policies: maps.Clone(state.Policies), Matching: state.Matching,
		AssignmentEpoch: state.AssignmentEpoch, DisabledCards: maps.Clone(state.DisabledCards),
		Routing: &admissionReadRouting{},
	}
	if state.Routing != nil {
		data.Routing = &admissionReadRouting{Managed: state.Routing.Managed,
			Policy: normalizeUserRoutingPolicy(state.Routing.Policy), HistoryCompleteSince: state.Routing.HistoryCompleteSince,
			PolicyVersion: state.Routing.PolicyVersion, CatalogVersion: state.Routing.CatalogVersion,
			CapacityRevision: state.Routing.CapacityRevision, CapacityInputDigest: state.Routing.CapacityInputDigest,
			Sessions: maps.Clone(state.Routing.Sessions), SessionRevisions: maps.Clone(state.Routing.SessionRevisions),
			UserRevisions: maps.Clone(state.Routing.UserRevisions)}
	}
	snapshot := indexAdmissionSnapshot(revision, data)
	snapshot.fullStateValidated = true
	return snapshot
}

func indexAdmissionSnapshot(revision int64, data admissionReadData) *admissionReadSnapshot {
	snapshot := &admissionReadSnapshot{revision: revision, data: data,
		byEmail: map[string]map[string][]int{}, emailsByUser: map[string][]string{},
		byCard: indexAdmissionCards(data.Events), byPool: map[string][]int{}, byVersion: map[string]int{}}
	if snapshot.data.Routing == nil {
		snapshot.data.Routing = &admissionReadRouting{}
	} else {
		snapshot.data.Routing.Policy = normalizeUserRoutingPolicy(snapshot.data.Routing.Policy)
	}
	for i, event := range data.Events {
		if event.Version != "" {
			snapshot.byVersion[event.Version] = i
		}
		snapshot.byPool[normalizeAdmissionPool(event.Pool)] = append(snapshot.byPool[normalizeAdmissionPool(event.Pool)], i)
		email := strings.ToLower(strings.TrimSpace(event.UserEmail))
		if snapshot.byEmail[email] == nil {
			snapshot.byEmail[email] = map[string][]int{}
		}
		snapshot.byEmail[email][event.SessionID] = append(snapshot.byEmail[email][event.SessionID], i)
		known := false
		for _, existing := range snapshot.emailsByUser[event.UserID] {
			known = known || existing == email
		}
		if !known {
			snapshot.emailsByUser[event.UserID] = append(snapshot.emailsByUser[event.UserID], email)
		}
	}
	return snapshot
}

func indexAdmissionCards(events []admissionEvent) map[string][]int {
	index := map[string][]int{}
	for i, event := range events {
		index[event.CardID] = append(index[event.CardID], i)
	}
	return index
}

// Validate all reverse indices before publication, not on every cache hit.
// A lease may share an email/session with another user or pool, but each offset
// must still appear exactly once under its own email/session and card keys.
func (snapshot *admissionReadSnapshot) validate() error {
	emails, cards, pools := make([]int, len(snapshot.data.Events)), make([]int, len(snapshot.data.Events)), make([]int, len(snapshot.data.Events))
	versions := make(map[string]struct{}, len(snapshot.data.Events))
	for email, sessions := range snapshot.byEmail {
		for session, indices := range sessions {
			for _, index := range indices {
				if index < 0 || index >= len(emails) {
					return errors.New("admission snapshot email index out of bounds")
				}
				event := snapshot.data.Events[index]
				if email != strings.ToLower(strings.TrimSpace(event.UserEmail)) || session != event.SessionID {
					return errors.New("admission snapshot email/session index mismatch")
				}
				emails[index]++
			}
		}
	}
	for card, indices := range snapshot.byCard {
		for _, index := range indices {
			if index < 0 || index >= len(cards) || snapshot.data.Events[index].CardID != card {
				return errors.New("admission snapshot card index mismatch")
			}
			cards[index]++
		}
	}
	for pool, indices := range snapshot.byPool {
		for _, index := range indices {
			if index < 0 || index >= len(pools) || normalizeAdmissionPool(snapshot.data.Events[index].Pool) != pool {
				return errors.New("admission snapshot pool index mismatch")
			}
			pools[index]++
		}
	}
	for index, event := range snapshot.data.Events {
		if event.Version != "" {
			if _, exists := versions[event.Version]; exists {
				return errors.New("admission snapshot duplicate lease version")
			}
			versions[event.Version] = struct{}{}
		}
		if emails[index] != 1 || cards[index] != 1 || pools[index] != 1 {
			return errors.New("admission snapshot missing or duplicate lease index")
		}
		email, count := strings.ToLower(strings.TrimSpace(event.UserEmail)), 0
		for _, alias := range snapshot.emailsByUser[event.UserID] {
			if alias == email {
				count++
			}
		}
		if count != 1 {
			return errors.New("admission snapshot user/email index mismatch")
		}
	}
	return nil
}

// The transaction entry publishes only after its durable CAS commit. Readers
// also use this entry after a revision-checked cold/cross-process load.
func (d *admissionDatabase) publishReadSnapshot(snapshot *admissionReadSnapshot) {
	for {
		previous := d.readCache.Load()
		if previous != nil {
			if previous.revision > snapshot.revision {
				return
			}
			if previous.revision == snapshot.revision && previous.hotRevision > snapshot.hotRevision {
				return
			}
			if previous.revision == snapshot.revision && previous.hotRevision == snapshot.hotRevision && (previous.fullStateValidated || !snapshot.fullStateValidated) {
				return
			}
		}
		if d.readCache.CompareAndSwap(previous, snapshot) {
			return
		}
	}
}

// The stable user ID remains the authorization boundary, including legacy
// records with no email, changed emails and distinct users sharing an email.
func (snapshot *admissionReadSnapshot) userEvents(userID, sessionID string) []admissionEvent {
	var indices []int
	for _, email := range snapshot.emailsByUser[userID] {
		sessions := snapshot.byEmail[email]
		if sessionID != "" {
			indices = append(indices, sessions[sessionID]...)
		} else {
			for _, entries := range sessions {
				indices = append(indices, entries...)
			}
		}
	}
	sort.Ints(indices)
	events := make([]admissionEvent, 0, len(indices))
	for _, index := range indices {
		event := snapshot.data.Events[index]
		if event.UserID == userID {
			events = append(events, event)
		}
	}
	return events
}

func (snapshot *admissionReadSnapshot) cardEvents(cardID string) []admissionEvent {
	events := make([]admissionEvent, 0, len(snapshot.byCard[cardID]))
	for _, index := range snapshot.byCard[cardID] {
		events = append(events, snapshot.data.Events[index])
	}
	return events
}

func (snapshot *admissionReadSnapshot) poolEvents(pool string) []admissionEvent {
	pool = normalizeAdmissionPool(pool)
	events := make([]admissionEvent, 0, len(snapshot.byPool[pool]))
	for _, index := range snapshot.byPool[pool] {
		events = append(events, snapshot.data.Events[index])
	}
	return events
}

func (snapshot *admissionReadSnapshot) readState(events []admissionEvent) *admissionState {
	routing := snapshot.data.Routing
	if routing == nil {
		routing = &admissionReadRouting{}
	}
	return &admissionState{Events: events, Policy: snapshot.data.Policy,
		Policies: snapshot.data.Policies, Matching: snapshot.data.Matching,
		AssignmentEpoch: snapshot.data.AssignmentEpoch, DisabledCards: snapshot.data.DisabledCards,
		Routing: &userRoutingState{Managed: routing.Managed, Policy: routing.Policy,
			HistoryCompleteSince: routing.HistoryCompleteSince, PolicyVersion: routing.PolicyVersion,
			CatalogVersion: routing.CatalogVersion, CapacityRevision: routing.CapacityRevision,
			CapacityInputDigest: routing.CapacityInputDigest, Sessions: maps.Clone(routing.Sessions),
			SessionRevisions: maps.Clone(routing.SessionRevisions), UserRevisions: maps.Clone(routing.UserRevisions)}}
}

// Ordinary reads do not acquire the full-state writer mutex or process JSON.
// A revision check fences cross-process writes. JSON is decoded only on cold
// load or after another process committed a new authoritative generation.
func (d *admissionDatabase) readSnapshot(ctx context.Context) (*admissionReadSnapshot, error) {
	var revision, hotRevision int64
	if err := d.readDB.QueryRowContext(ctx, "SELECT revision FROM routing_admission WHERE id=1").Scan(&revision); err != nil {
		return nil, err
	}
	if err := d.readDB.QueryRowContext(ctx, "SELECT revision FROM routing_admission_hot_meta WHERE id=1").Scan(&hotRevision); err != nil {
		return nil, err
	}
	if cached := d.readCache.Load(); cached != nil && cached.revision == revision {
		if cached.hotRevision == hotRevision {
			return cached, nil
		}
		// Existing-binding heartbeats and completions advance only the compact
		// hot projection. Reuse the already validated large snapshot instead of
		// decoding routing_admission.state again. The helper uses a read
		// transaction and verifies both generations before publication; any
		// inconsistency deliberately falls through to the full JSON path.
		if refreshed, ok, err := d.refreshHotReadSnapshot(ctx, cached, revision, hotRevision); err != nil {
			return nil, err
		} else if ok {
			return refreshed, nil
		}
	}
	select {
	case d.readGate <- struct{}{}:
		defer func() { <-d.readGate }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if err := d.readDB.QueryRowContext(ctx, "SELECT revision FROM routing_admission WHERE id=1").Scan(&revision); err != nil {
		return nil, err
	}
	if err := d.readDB.QueryRowContext(ctx, "SELECT revision FROM routing_admission_hot_meta WHERE id=1").Scan(&hotRevision); err != nil {
		return nil, err
	}
	if cached := d.readCache.Load(); cached != nil && cached.revision == revision {
		if cached.hotRevision == hotRevision {
			return cached, nil
		}
		if refreshed, ok, err := d.refreshHotReadSnapshot(ctx, cached, revision, hotRevision); err != nil {
			return nil, err
		} else if ok {
			return refreshed, nil
		}
	}
	var raw []byte
	if err := d.readDB.QueryRowContext(ctx, "SELECT revision,state FROM routing_admission WHERE id=1").Scan(&revision, &raw); err != nil {
		return nil, err
	}
	var data admissionReadData
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil, err
	}
	if data.SchemaVersion > routingSchemaVersion {
		return nil, errors.New("admission writer schema is newer than this binary")
	}
	if err := d.overlayHotReadData(&data, revision); err != nil {
		return nil, err
	}
	snapshot := indexAdmissionSnapshot(revision, data)
	snapshot.hotRevision = hotRevision
	if err := snapshot.validate(); err != nil {
		return nil, err
	}
	d.publishReadSnapshot(snapshot)
	return snapshot, nil
}

// refreshHotReadSnapshot applies the small lease projection to an already
// validated snapshot. It never reads or unmarshals routing_admission.state.
// A false result means the main/hot generations cannot be proven coherent;
// callers must use the complete JSON path, preserving the old fail-closed
// behavior for cross-process writers and migration races.
func (d *admissionDatabase) refreshHotReadSnapshot(ctx context.Context, cached *admissionReadSnapshot, revision, expectedHotRevision int64) (*admissionReadSnapshot, bool, error) {
	if cached == nil || !cached.fullStateValidated || cached.revision != revision {
		return nil, false, nil
	}
	tx, err := d.readDB.BeginTx(ctx, nil)
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback()
	var mainRevision, hotRevision, baseRevision int64
	if err = tx.QueryRowContext(ctx, "SELECT revision FROM routing_admission WHERE id=1").Scan(&mainRevision); err != nil {
		return nil, false, err
	}
	if err = tx.QueryRowContext(ctx, "SELECT revision,base_main_revision FROM routing_admission_hot_meta WHERE id=1").Scan(&hotRevision, &baseRevision); err != nil {
		return nil, false, err
	}
	if mainRevision != revision || hotRevision != expectedHotRevision || baseRevision != revision {
		return nil, false, nil
	}
	rows, err := tx.QueryContext(ctx, `SELECT lease_version,event_json FROM routing_admission_hot_leases
		WHERE base_main_revision=?`, revision)
	if err != nil {
		return nil, false, err
	}
	type hotEvent struct {
		version string
		event   admissionEvent
	}
	var updates []hotEvent
	for rows.Next() {
		var version, raw string
		if err = rows.Scan(&version, &raw); err != nil {
			rows.Close()
			return nil, false, err
		}
		var event admissionEvent
		if err = json.Unmarshal([]byte(raw), &event); err != nil || event.Version != version {
			rows.Close()
			// Do not trust a malformed compact row. The caller will reload and
			// validate the complete authoritative JSON state, preserving the
			// established fail-closed behavior.
			return nil, false, nil
		}
		updates = append(updates, hotEvent{version: version, event: event})
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return nil, false, err
	}
	if err = rows.Close(); err != nil {
		return nil, false, err
	}
	// A writer could commit while rows were being read only when the read
	// transaction was not established correctly. Check the generation again
	// before publishing to make that failure explicit.
	var finalHotRevision int64
	if err = tx.QueryRowContext(ctx, "SELECT revision FROM routing_admission_hot_meta WHERE id=1").Scan(&finalHotRevision); err != nil {
		return nil, false, err
	}
	if finalHotRevision != expectedHotRevision {
		return nil, false, nil
	}

	indices := cached.byVersion
	if indices == nil {
		return nil, false, nil
	}
	data := cached.data
	data.Events = append([]admissionEvent(nil), cached.data.Events...)
	var byEmail map[string]map[string][]int
	var emailsByUser map[string][]string
	cloneEmailIndices := func() {
		if byEmail != nil {
			return
		}
		byEmail = make(map[string]map[string][]int, len(cached.byEmail))
		for email, sessions := range cached.byEmail {
			copied := make(map[string][]int, len(sessions))
			for session, indices := range sessions {
				copied[session] = append([]int(nil), indices...)
			}
			byEmail[email] = copied
		}
		emailsByUser = make(map[string][]string, len(cached.emailsByUser))
		for user, emails := range cached.emailsByUser {
			emailsByUser[user] = append([]string(nil), emails...)
		}
	}
	for _, update := range updates {
		index, exists := indices[update.version]
		if !exists {
			// Hot rows are a projection of existing events. A new row without a
			// main-state counterpart is corruption; force a complete reload.
			return nil, false, nil
		}
		before := data.Events[index]
		// Reverse-index keys and the user/session authorization boundary are
		// immutable on the hot path. If an unexpected writer changed one,
		// rebuild from the authoritative JSON instead of guessing.
		if before.UserID != update.event.UserID || before.SessionID != update.event.SessionID ||
			before.CardID != update.event.CardID || normalizeAdmissionPool(before.Pool) != normalizeAdmissionPool(update.event.Pool) {
			return nil, false, nil
		}
		data.Events[index] = update.event
		oldEmail, newEmail := strings.ToLower(strings.TrimSpace(before.UserEmail)), strings.ToLower(strings.TrimSpace(update.event.UserEmail))
		if oldEmail != newEmail {
			cloneEmailIndices()
			if sessions := byEmail[oldEmail]; sessions != nil {
				indices := sessions[before.SessionID]
				filtered := indices[:0]
				for _, candidate := range indices {
					if candidate != index {
						filtered = append(filtered, candidate)
					}
				}
				if len(filtered) == 0 {
					delete(sessions, before.SessionID)
				} else {
					sessions[before.SessionID] = filtered
				}
				if len(sessions) == 0 {
					delete(byEmail, oldEmail)
				}
			}
			if byEmail[newEmail] == nil {
				byEmail[newEmail] = map[string][]int{}
			}
			byEmail[newEmail][update.event.SessionID] = append(byEmail[newEmail][update.event.SessionID], index)
			removeEmail := func(user, email string) {
				for i, candidate := range emailsByUser[user] {
					if candidate == email {
						emailsByUser[user] = append(emailsByUser[user][:i], emailsByUser[user][i+1:]...)
						return
					}
				}
			}
			stillOld := false
			for _, event := range data.Events {
				if event.UserID == before.UserID && strings.ToLower(strings.TrimSpace(event.UserEmail)) == oldEmail {
					stillOld = true
					break
				}
			}
			if !stillOld {
				removeEmail(before.UserID, oldEmail)
			}
			knownNew := false
			for _, email := range emailsByUser[update.event.UserID] {
				if email == newEmail {
					knownNew = true
					break
				}
			}
			if !knownNew {
				emailsByUser[update.event.UserID] = append(emailsByUser[update.event.UserID], newEmail)
			}
		}
	}
	// Index maps remain valid because the hot projection may change request,
	// active, release and heartbeat fields only. Keep their backing arrays and
	// avoid rebuilding 20k journal offsets on every heartbeat.
	if byEmail == nil {
		byEmail, emailsByUser = cached.byEmail, cached.emailsByUser
	}
	refreshed := &admissionReadSnapshot{revision: revision, hotRevision: expectedHotRevision,
		fullStateValidated: true, data: data, byEmail: byEmail, emailsByUser: emailsByUser,
		byCard: cached.byCard, byPool: cached.byPool, byVersion: cached.byVersion}
	if err = tx.Commit(); err != nil {
		return nil, false, err
	}
	d.publishReadSnapshot(refreshed)
	return refreshed, true, nil
}

// Match expireAndPruneLocked exactly, including the strict heartbeat boundary.
// Expiry remains a durable mutation so event cursors and capacity stay coherent.
func (snapshot *admissionReadSnapshot) needsSweep(now time.Time) bool {
	for _, event := range snapshot.data.Events {
		if event.Active {
			for _, request := range event.Requests {
				if now.Sub(request.HeartbeatAt) > 2*time.Minute {
					return true
				}
			}
			if len(event.Requests) == 0 && (snapshot.data.DisabledCards[event.CardID] || now.Sub(event.LastRequestAt) >= admissionIdleTimeout(event.Channel)) {
				return true
			}
		} else if !event.ReleasedAt.After(now.Add(-24*time.Hour)) && !(event.Counted && event.At.After(now.Add(-time.Hour))) {
			return true
		}
	}
	return false
}

func (s *MemoryAdmissionStore) readSnapshot(ctx context.Context, now time.Time, sweep bool) (*admissionReadSnapshot, error) {
	if s.backend != nil {
		snapshot, err := s.backend.readSnapshot(ctx)
		if err != nil || !sweep || !snapshot.needsSweep(now) {
			return snapshot, err
		}
		if _, err = s.backend.transact(func(state *admissionState) error {
			sweepRoutingState(state, now)
			return nil
		}); err != nil {
			return nil, err
		}
		return s.backend.readSnapshot(ctx)
	}
	s.mu.Lock()
	snapshot := snapshotFromState(0, &admissionState{Events: s.events, Policy: s.policy, Policies: s.policies,
		Matching: s.matching, AssignmentEpoch: s.assignmentEpoch, DisabledCards: s.disabledCards, Routing: s.routing})
	s.mu.Unlock()
	if sweep && snapshot.needsSweep(now) {
		if err := s.routingTransaction(now, AdmissionConfig{}, func(state *admissionState) error {
			sweepRoutingState(state, now)
			return nil
		}); err != nil {
			return nil, err
		}
		return s.readSnapshot(ctx, now, false)
	}
	return snapshot, nil
}
