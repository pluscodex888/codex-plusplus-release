// Package runtimedrain coordinates a planned CLI restart with the New API
// requests that use it. It never resends a request or changes its identity.
package runtimedrain

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const Directory = "/data/runtime-handoff"

type Gate struct{ directory string }

// Open creates stable lock inodes. They must never be replaced or unlinked
// while either process is running. Non-Linux installations do not advertise
// this deployment capability.
func Open(directory string) (*Gate, error) {
	if err := os.MkdirAll(directory, 0700); err != nil {
		return nil, err
	}
	for _, name := range []string{"admission.lock", "active.lock"} {
		f, err := os.OpenFile(filepath.Join(directory, name), os.O_CREATE|os.O_RDWR, 0600)
		if err != nil {
			return nil, err
		}
		if err = f.Close(); err != nil {
			return nil, err
		}
	}
	return &Gate{directory: directory}, nil
}

func (g *Gate) lock(ctx context.Context, name string, exclusive bool) (func(), error) {
	f, err := os.OpenFile(filepath.Join(g.directory, name), os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	for {
		if err = ctx.Err(); err != nil {
			_ = f.Close()
			return nil, err
		}
		ok, lockErr := tryLock(f, exclusive)
		if lockErr != nil {
			_ = f.Close()
			return nil, lockErr
		}
		if ok {
			var once sync.Once
			return func() { once.Do(func() { _ = f.Close() }) }, nil
		}
		timer := time.NewTimer(25 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			_ = f.Close()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}

// Enter holds active.lock through the handler's final SSE/billing work. The
// short admission lock lets a publisher stop new entrants before waiting for
// existing requests, without cancelling either group or replaying tools.
func (g *Gate) Enter(ctx context.Context) (func(), error) {
	admission, err := g.lock(ctx, "admission.lock", false)
	if err != nil {
		return nil, err
	}
	defer admission()
	return g.lock(ctx, "active.lock", false)
}
