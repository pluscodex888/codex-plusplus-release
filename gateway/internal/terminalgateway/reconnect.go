package terminalgateway

import (
	"context"
	"sync"
	"time"

	"answergata/internal/config"
	terminalcontrolv1 "answergata/proto/terminal/control/v1"
)

type Reconnecting struct {
	cfg       config.Config
	ctx       context.Context
	cancel    context.CancelFunc
	mu        sync.RWMutex
	current   *Client
	closeOnce sync.Once
	done      chan struct{}
}

func New(parent context.Context, cfg config.Config) (*Reconnecting, error) {
	if !cfg.TerminalControlEnabled {
		return nil, nil
	}
	if _, err := transportCredentials(cfg); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(parent)
	manager := &Reconnecting{
		cfg: cfg, ctx: ctx, cancel: cancel, done: make(chan struct{}),
	}
	go manager.run()
	return manager, nil
}

func (r *Reconnecting) run() {
	defer close(r.done)
	backoff := time.Second
	for {
		if r.ctx.Err() != nil {
			return
		}
		client, err := newClient(r.ctx, r.cfg)
		if err != nil {
			if !waitReconnect(r.ctx, backoff) {
				return
			}
			backoff = nextBackoff(backoff)
			continue
		}
		r.mu.Lock()
		r.current = client
		r.mu.Unlock()
		backoff = time.Second
		select {
		case <-r.ctx.Done():
		case <-client.done:
		}
		r.mu.Lock()
		if r.current == client {
			r.current = nil
		}
		r.mu.Unlock()
		_ = client.Close()
		if !waitReconnect(r.ctx, backoff) {
			return
		}
		backoff = nextBackoff(backoff)
	}
}

func (r *Reconnecting) OpenPeer(ctx context.Context, peerID string, kind terminalcontrolv1.PeerKind, edgeTicket string, handler PeerHandler) error {
	client := r.client()
	if client == nil {
		return ErrUnavailable
	}
	return client.OpenPeer(ctx, peerID, kind, edgeTicket, handler)
}

func (r *Reconnecting) Send(peerID string, payload []byte) error {
	client := r.client()
	if client == nil {
		return ErrUnavailable
	}
	return client.Send(peerID, payload)
}

func (r *Reconnecting) ClosePeer(peerID string, code uint32) {
	if client := r.client(); client != nil {
		client.ClosePeer(peerID, code)
	}
}

func (r *Reconnecting) CreateMobileEdgeTicket(ctx context.Context, ticket string) (*terminalcontrolv1.CreateMobileEdgeTicketResponse, error) {
	client := r.client()
	if client == nil {
		return nil, ErrUnavailable
	}
	return client.CreateMobileEdgeTicket(ctx, ticket)
}

func (r *Reconnecting) ConsumeMobileEdgeTicket(ctx context.Context, ticket string) (*terminalcontrolv1.ConsumeMobileEdgeTicketResponse, error) {
	client := r.client()
	if client == nil {
		return nil, ErrUnavailable
	}
	return client.ConsumeMobileEdgeTicket(ctx, ticket)
}

func (r *Reconnecting) Close() error {
	var err error
	r.closeOnce.Do(func() {
		r.cancel()
		if client := r.client(); client != nil {
			err = client.Close()
		}
		<-r.done
	})
	return err
}

func (r *Reconnecting) client() *Client {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.current
}

func waitReconnect(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func nextBackoff(current time.Duration) time.Duration {
	current *= 2
	if current > 30*time.Second {
		return 30 * time.Second
	}
	return current
}

var _ Gateway = (*Reconnecting)(nil)
