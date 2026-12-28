package logging

import (
	"context"
	"sync"
)

type relayAuditKey struct{}

// RelayAuditState is request-owned, not Gin-pool-owned. It survives handler
// cancellation so an executor and the final downstream observation can join.
type RelayAuditState struct {
	AnswerUserID           string
	Ingress                *PrivateAuditBody
	IngressContentType     string
	IngressContentEncoding string
	mu                     sync.Mutex
	verified               bool
	email                  string
	session                string
	attempt                uint64
	UserID                 string
	UserIDSource           string
	AuthIndex              string
	AuthFile               string
	Account                string
}

// SetIdentity is called only after the existing routing assertion is verified.
func (s *RelayAuditState) SetIdentity(userID, answerID, email, session string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.UserID, s.UserIDSource, s.AnswerUserID = userID, "new_api", answerID
	s.email, s.session, s.verified = email, session, true
}

func (s *RelayAuditState) Identity() (userID, source, answerID, email, session string, verified bool) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.UserID, s.UserIDSource, s.AnswerUserID, s.email, s.session, s.verified
}

func (s *RelayAuditState) NextAttempt() uint64 {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.attempt++
	return s.attempt
}

func WithRelayAudit(ctx context.Context, state *RelayAuditState) context.Context {
	return context.WithValue(ctx, relayAuditKey{}, state)
}

func GetRelayAudit(ctx context.Context) *RelayAuditState {
	if ctx == nil {
		return nil
	}
	state, _ := ctx.Value(relayAuditKey{}).(*RelayAuditState)
	return state
}

func (s *RelayAuditState) SetCard(index, file, account string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.AuthIndex, s.AuthFile, s.Account = index, file, account
}

func (s *RelayAuditState) Snapshot() (userID, source, index, file, account string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.UserID, s.UserIDSource, s.AuthIndex, s.AuthFile, s.Account
}
