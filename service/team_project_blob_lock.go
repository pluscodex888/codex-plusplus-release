package service

import (
	"context"
	"errors"
	"sync"
)

// A scope can only be obtained while this process already owns the root OS
// lock. Its lifetime ends before that lock is released; escaped clones cannot
// suppress locking after the callback returns. The mutex also keeps the OS
// lock alive until any operation already entered through the scope finishes.
type teamBlobWriteScope struct {
	mu     sync.RWMutex
	active bool
	root   string
}

func (s *teamBlobWriteScope) enter(ctx context.Context, root string) (func(), error) {
	s.mu.RLock()
	if !s.active || s.root != root {
		s.mu.RUnlock()
		return nil, errors.New("team_blob_write_scope_expired")
	}
	if err := ctx.Err(); err != nil {
		s.mu.RUnlock()
		return nil, err
	}
	return s.mu.RUnlock, nil
}

// WithWriteLock establishes the only supported ordering for a transaction
// which also receives object bytes: root file lock first, then the database
// transaction inside fn. Use locked.WithDB(tx) to join that transaction.
func (s *TeamProjectBlobStore) WithWriteLock(ctx context.Context, fn func(*TeamProjectBlobStore) error) error {
	if s == nil || fn == nil {
		return errors.New("team_blob_write_scope_invalid")
	}
	unlock, err := s.lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	if s.writeScope != nil {
		return fn(s)
	}
	scope := &teamBlobWriteScope{active: true, root: s.config.Root}
	defer func() {
		scope.mu.Lock()
		scope.active = false
		scope.mu.Unlock()
	}()
	locked := *s
	locked.writeScope = scope
	return fn(&locked)
}
