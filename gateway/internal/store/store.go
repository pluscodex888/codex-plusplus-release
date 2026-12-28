package store

import (
	"context"
	"errors"
	"time"

	"answergata/internal/bridgecrypto"
)

var (
	ErrNotFound         = errors.New("not found")
	ErrRevisionConflict = errors.New("context revision conflict")
	ErrContextTooLarge  = errors.New("context too large")
)

type Session struct {
	ID              string
	UserID          string
	UserEmail       string
	DeviceID        string
	ClientVersion   string
	Platform        string
	ClientIP        string
	RelayAPIBaseURL string
	RelayAPIKey     string
	Keys            bridgecrypto.Keys
	ExpiresAt       time.Time
}

type Ticket struct {
	SessionID        string
	DeviceID         string
	Scope            string
	NodeID           int64
	NodeType         string
	TokenHash        string
	TokenVersion     int64
	SessionExpiresAt time.Time
	ExpiresAt        time.Time
}

type ContextState struct {
	SessionID      string
	ConversationID string
	Revision       uint64
	Ciphertext     []byte
	ContentHash    []byte
	ExpiresAt      time.Time
}

type StreamRecord struct {
	EventIndex uint64
	Payload    []byte
	Final      bool
	ExpiresAt  time.Time
}

// TrafficStore is the optional gateway-side traffic index. It deliberately
// stores only short-lived, hashed identity markers so the relay can sample
// account and terminal cardinalities without reading encrypted sessions.
type TrafficStore interface {
	UpsertTrafficPresence(context.Context, string, string, string, string, time.Duration) error
	RefreshTrafficPresence(context.Context, string, time.Duration) error
	RemoveTrafficPresence(context.Context, string) error
	RecordTrafficRequest(context.Context, string, string, time.Time) error
}

type Store interface {
	Ping(context.Context) error
	PutSession(context.Context, Session) error
	GetSession(context.Context, string) (Session, error)
	DeleteSession(context.Context, string) error
	PutTicket(context.Context, string, Ticket) error
	ConsumeTicket(context.Context, string) (Ticket, error)
	UseNonce(context.Context, string, time.Duration) (bool, error)
	Allow(context.Context, string, int, time.Duration) (bool, error)
	AcquireLease(context.Context, string, string, int, time.Duration) (bool, error)
	RefreshLease(context.Context, string, string, time.Duration) error
	ReleaseLease(context.Context, string, string) error
	GetContext(context.Context, string, string) (ContextState, error)
	AppendContext(context.Context, ContextState, uint64, string, int) (ContextState, bool, error)
	DeleteContext(context.Context, string, string) error
	BeginStream(context.Context, string, string, time.Duration) (bool, error)
	StreamExists(context.Context, string, string) (bool, error)
	CompleteStream(context.Context, string, string, time.Duration) error
	AppendStreamEvent(context.Context, string, string, StreamRecord, int, int, time.Duration) error
	GetStreamEvents(context.Context, string, string, uint64) ([]StreamRecord, error)
}
