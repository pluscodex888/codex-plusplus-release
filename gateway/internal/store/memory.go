package store

import (
	"context"
	"sync"
	"time"
)

type Memory struct {
	mu          sync.Mutex
	sessions    map[string]Session
	tickets     map[string]Ticket
	nonces      map[string]time.Time
	contexts    map[string]ContextState
	idempotency map[string]uint64
	counters    map[string][]time.Time
	leases      map[string]map[string]time.Time
	streams     map[string][]StreamRecord
	streamKeys  map[string]time.Time
	presence    map[string]trafficPresence
	trafficReq  map[int64]int64
}

type trafficPresence struct {
	accountHash  string
	accountEmail string
	terminalHash string
	expiresAt    time.Time
}

func NewMemory() *Memory {
	return &Memory{sessions: map[string]Session{}, tickets: map[string]Ticket{}, nonces: map[string]time.Time{}, contexts: map[string]ContextState{}, idempotency: map[string]uint64{}, counters: map[string][]time.Time{}, leases: map[string]map[string]time.Time{}, streams: map[string][]StreamRecord{}, streamKeys: map[string]time.Time{}, presence: map[string]trafficPresence{}, trafficReq: map[int64]int64{}}
}

func (m *Memory) Ping(context.Context) error { return nil }

func (m *Memory) PutSession(_ context.Context, session Session) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sessions[session.ID] = session
	return nil
}

func (m *Memory) GetSession(_ context.Context, id string) (Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	session, ok := m.sessions[id]
	if !ok || time.Now().After(session.ExpiresAt) {
		delete(m.sessions, id)
		return Session{}, ErrNotFound
	}
	return session, nil
}

func (m *Memory) DeleteSession(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.sessions, id)
	return nil
}

func (m *Memory) PutTicket(_ context.Context, token string, ticket Ticket) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.tickets[token] = ticket
	return nil
}

func (m *Memory) ConsumeTicket(_ context.Context, token string) (Ticket, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ticket, ok := m.tickets[token]
	delete(m.tickets, token)
	if !ok || time.Now().After(ticket.ExpiresAt) {
		return Ticket{}, ErrNotFound
	}
	return ticket, nil
}

func contextKey(sessionID, conversationID string) string { return sessionID + "\x00" + conversationID }

func (m *Memory) UseNonce(_ context.Context, key string, ttl time.Duration) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	if expires, ok := m.nonces[key]; ok && now.Before(expires) {
		return false, nil
	}
	m.nonces[key] = now.Add(ttl)
	return true, nil
}

func (m *Memory) Allow(_ context.Context, key string, limit int, window time.Duration) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	cutoff := now.Add(-window)
	items := m.counters[key][:0]
	for _, item := range m.counters[key] {
		if item.After(cutoff) {
			items = append(items, item)
		}
	}
	if len(items) >= limit {
		m.counters[key] = items
		return false, nil
	}
	m.counters[key] = append(items, now)
	return true, nil
}

func (m *Memory) AcquireLease(_ context.Context, key, leaseID string, limit int, ttl time.Duration) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	items := m.leases[key]
	if items == nil {
		items = map[string]time.Time{}
	}
	for id, expires := range items {
		if now.After(expires) {
			delete(items, id)
		}
	}
	if len(items) >= limit {
		return false, nil
	}
	items[leaseID] = now.Add(ttl)
	m.leases[key] = items
	return true, nil
}

func (m *Memory) RefreshLease(_ context.Context, key, leaseID string, ttl time.Duration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.leases[key][leaseID]; ok {
		m.leases[key][leaseID] = time.Now().Add(ttl)
	}
	return nil
}

func (m *Memory) ReleaseLease(_ context.Context, key, leaseID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.leases[key], leaseID)
	if len(m.leases[key]) == 0 {
		delete(m.leases, key)
	}
	return nil
}

func (m *Memory) UpsertTrafficPresence(_ context.Context, connectionID, userID, userEmail, deviceID string, ttl time.Duration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.presence[connectionID] = trafficPresence{accountHash: hashTrafficIdentity(userID), accountEmail: userEmail, terminalHash: hashTrafficIdentity(deviceID), expiresAt: time.Now().Add(ttl)}
	return nil
}

func (m *Memory) RefreshTrafficPresence(_ context.Context, connectionID string, ttl time.Duration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if item, ok := m.presence[connectionID]; ok {
		item.expiresAt = time.Now().Add(ttl)
		m.presence[connectionID] = item
	}
	return nil
}

func (m *Memory) RemoveTrafficPresence(_ context.Context, connectionID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.presence, connectionID)
	return nil
}

func (m *Memory) RecordTrafficRequest(_ context.Context, _ string, _ string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.trafficReq[at.UTC().Truncate(time.Minute).Unix()]++
	return nil
}

func (m *Memory) GetContext(_ context.Context, sessionID, conversationID string) (ContextState, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := contextKey(sessionID, conversationID)
	state, ok := m.contexts[key]
	if !ok || time.Now().After(state.ExpiresAt) {
		delete(m.contexts, key)
		return ContextState{}, ErrNotFound
	}
	return cloneContext(state), nil
}

func (m *Memory) AppendContext(_ context.Context, next ContextState, expected uint64, idempotencyKey string, maxBytes int) (ContextState, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := contextKey(next.SessionID, next.ConversationID)
	if revision, ok := m.idempotency[key+"\x00"+idempotencyKey]; ok {
		state := m.contexts[key]
		state.Revision = revision
		return cloneContext(state), true, nil
	}
	current := m.contexts[key]
	if current.Revision != expected {
		return ContextState{}, false, ErrRevisionConflict
	}
	if maxBytes > 0 && len(next.Ciphertext) > maxBytes {
		return ContextState{}, false, ErrContextTooLarge
	}
	next.Revision = expected + 1
	m.contexts[key] = cloneContext(next)
	if idempotencyKey != "" {
		m.idempotency[key+"\x00"+idempotencyKey] = next.Revision
	}
	return cloneContext(next), false, nil
}

func (m *Memory) DeleteContext(_ context.Context, sessionID, conversationID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.contexts, contextKey(sessionID, conversationID))
	return nil
}

func (m *Memory) BeginStream(_ context.Context, sessionID, streamID string, ttl time.Duration) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := contextKey(sessionID, streamID)
	if expires, ok := m.streamKeys[key]; ok && time.Now().Before(expires) {
		return false, nil
	}
	m.streamKeys[key] = time.Now().Add(ttl)
	return true, nil
}

func (m *Memory) StreamExists(_ context.Context, sessionID, streamID string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := contextKey(sessionID, streamID)
	expires, ok := m.streamKeys[key]
	if !ok || time.Now().After(expires) {
		delete(m.streamKeys, key)
		delete(m.streams, key)
		return false, nil
	}
	return true, nil
}

func (m *Memory) CompleteStream(_ context.Context, sessionID, streamID string, ttl time.Duration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.streamKeys[contextKey(sessionID, streamID)] = time.Now().Add(ttl)
	return nil
}

func (m *Memory) AppendStreamEvent(_ context.Context, sessionID, streamID string, record StreamRecord, maxCount, maxBytes int, ttl time.Duration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := contextKey(sessionID, streamID)
	record.ExpiresAt = time.Now().Add(ttl)
	items := append(m.streams[key], cloneStreamRecord(record))
	total := 0
	for _, item := range items {
		total += len(item.Payload)
	}
	for len(items) > maxCount || total > maxBytes {
		total -= len(items[0].Payload)
		items = items[1:]
	}
	m.streams[key] = items
	return nil
}

func (m *Memory) GetStreamEvents(_ context.Context, sessionID, streamID string, from uint64) ([]StreamRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := contextKey(sessionID, streamID)
	items := m.streams[key]
	if len(items) == 0 {
		if expires, ok := m.streamKeys[key]; ok && time.Now().Before(expires) {
			return []StreamRecord{}, nil
		}
		delete(m.streamKeys, key)
		return nil, ErrNotFound
	}
	if time.Now().After(items[len(items)-1].ExpiresAt) {
		delete(m.streams, key)
		delete(m.streamKeys, key)
		return nil, ErrNotFound
	}
	if from < items[0].EventIndex {
		return nil, ErrNotFound
	}
	result := make([]StreamRecord, 0, len(items))
	for _, item := range items {
		if item.EventIndex >= from {
			result = append(result, cloneStreamRecord(item))
		}
	}
	return result, nil
}

func cloneContext(state ContextState) ContextState {
	state.Ciphertext = append([]byte(nil), state.Ciphertext...)
	state.ContentHash = append([]byte(nil), state.ContentHash...)
	return state
}

func cloneStreamRecord(record StreamRecord) StreamRecord {
	record.Payload = append([]byte(nil), record.Payload...)
	return record
}
