package runtimedrain

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
)

var ErrShuttingDown = errors.New("relay admission is shutting down")

// Process keeps the HTTP listener available for receipt/cancellation callbacks
// until admitted relay handlers finish. Server.Shutdown alone closes it first.
type Process struct {
	mu       sync.Mutex
	active   int
	draining bool
	stop     context.Context
	cancel   context.CancelFunc
	done     chan struct{}
}

func NewProcess() *Process {
	stop, cancel := context.WithCancel(context.Background())
	return &Process{stop: stop, cancel: cancel, done: make(chan struct{})}
}

var process = NewProcess()

func DefaultProcess() *Process { return process }

// Enter also counts callers queued behind the CLI publisher. Shutdown cancels
// only their admission wait, never an admitted handler's request context.
func (p *Process) Enter(ctx context.Context, gate *Gate) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p.mu.Lock()
	if p.draining {
		p.mu.Unlock()
		return nil, ErrShuttingDown
	}
	p.active++
	p.mu.Unlock()
	var once sync.Once
	release := func() {
		once.Do(func() {
			p.mu.Lock()
			defer p.mu.Unlock()
			p.active--
			if p.draining && p.active == 0 {
				close(p.done)
			}
		})
	}
	var unlock func()
	if gate != nil {
		waitCtx, cancel := context.WithCancel(ctx)
		stop := context.AfterFunc(p.stop, cancel)
		var err error
		unlock, err = gate.Enter(waitCtx)
		stop()
		cancel()
		if err != nil {
			release()
			if p.stop.Err() != nil {
				return nil, ErrShuttingDown
			}
			return nil, err
		}
	}
	p.mu.Lock()
	draining := p.draining
	p.mu.Unlock()
	if draining {
		if unlock != nil {
			unlock()
		}
		release()
		return nil, ErrShuttingDown
	}
	return func() {
		if unlock != nil {
			unlock()
		}
		release()
	}, nil
}

// BeginDrain fences new relay requests. Other HTTP routes remain reachable;
// in particular an active relay can still receive its signed billing receipt.
func (p *Process) BeginDrain() <-chan struct{} {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.draining {
		p.draining = true
		p.cancel()
		if p.active == 0 {
			close(p.done)
		}
	}
	return p.done
}

// Shutdown shares the caller's existing deadline across both drain phases.
// A timeout is reported explicitly; it does not cancel or replay model work.
func (p *Process) Shutdown(ctx context.Context, srv *http.Server) error {
	select {
	case <-p.BeginDrain():
	case <-ctx.Done():
		return fmt.Errorf("relay drain: %w", ctx.Err())
	}
	return srv.Shutdown(ctx)
}
