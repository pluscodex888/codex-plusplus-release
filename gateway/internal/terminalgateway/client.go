package terminalgateway

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"answergata/internal/config"
	terminalcontrolv1 "answergata/proto/terminal/control/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
)

var (
	ErrUnavailable = errors.New("terminal-control unavailable")
	ErrQueueFull   = errors.New("terminal-control peer queue full")
)

type PeerHandler func([]byte) error

type Gateway interface {
	OpenPeer(context.Context, string, terminalcontrolv1.PeerKind, string, PeerHandler) error
	Send(string, []byte) error
	ClosePeer(string, uint32)
	CreateMobileEdgeTicket(context.Context, string) (*terminalcontrolv1.CreateMobileEdgeTicketResponse, error)
	ConsumeMobileEdgeTicket(context.Context, string) (*terminalcontrolv1.ConsumeMobileEdgeTicketResponse, error)
	Close() error
}

type peer struct {
	kind     terminalcontrolv1.PeerKind
	handler  PeerHandler
	sequence uint64
}

type queuedFrame struct {
	frame *terminalcontrolv1.RawTunnelFrame
	bytes int64
}

type Client struct {
	cfg         config.Config
	connection  *grpc.ClientConn
	rpc         terminalcontrolv1.TerminalControlGatewayClient
	stream      grpc.BidiStreamingClient[terminalcontrolv1.RawTunnelFrame, terminalcontrolv1.RawTunnelFrame]
	generation  uint64
	sendQueue   chan queuedFrame
	queuedBytes atomic.Int64
	peersMu     sync.RWMutex
	peers       map[string]*peer
	closeOnce   sync.Once
	done        chan struct{}
}

func newClient(ctx context.Context, cfg config.Config) (*Client, error) {
	transport, err := transportCredentials(cfg)
	if err != nil {
		return nil, err
	}
	connection, err := grpc.NewClient(
		cfg.TerminalControlGRPCAddress,
		grpc.WithTransportCredentials(transport),
	)
	if err != nil {
		return nil, err
	}
	rpc := terminalcontrolv1.NewTerminalControlGatewayClient(connection)
	stream, err := rpc.Connect(ctx)
	if err != nil {
		_ = connection.Close()
		return nil, err
	}
	client := &Client{
		cfg:        cfg,
		connection: connection,
		rpc:        rpc,
		stream:     stream,
		generation: uint64(time.Now().UnixNano()),
		sendQueue:  make(chan queuedFrame, cfg.TerminalControlMaxQueueFrames),
		peers:      map[string]*peer{},
		done:       make(chan struct{}),
	}
	go client.sendLoop()
	go client.receiveLoop()
	return client, nil
}

func (c *Client) OpenPeer(
	ctx context.Context,
	peerID string,
	kind terminalcontrolv1.PeerKind,
	edgeTicket string,
	handler PeerHandler,
) error {
	if c == nil || peerID == "" || handler == nil {
		return ErrUnavailable
	}
	c.peersMu.Lock()
	if _, exists := c.peers[peerID]; exists {
		c.peersMu.Unlock()
		return errors.New("terminal-control peer already open")
	}
	c.peers[peerID] = &peer{kind: kind, handler: handler}
	c.peersMu.Unlock()
	frame := &terminalcontrolv1.RawTunnelFrame{
		GatewayInstanceId: c.cfg.TerminalControlGatewayID,
		TunnelGeneration:  c.generation,
		PeerId:            peerID,
		PeerKind:          kind,
		FrameKind:         terminalcontrolv1.FrameKind_FRAME_KIND_OPEN,
		EdgeTicket:        edgeTicket,
	}
	if err := c.enqueue(frame); err != nil {
		c.removePeer(peerID)
		return err
	}
	return nil
}

func (c *Client) Send(peerID string, payload []byte) error {
	if c == nil || len(payload) == 0 || len(payload) > c.cfg.TerminalControlMaxFrameBytes {
		return ErrUnavailable
	}
	c.peersMu.Lock()
	current := c.peers[peerID]
	if current == nil {
		c.peersMu.Unlock()
		return ErrUnavailable
	}
	current.sequence++
	sequence := current.sequence
	kind := current.kind
	c.peersMu.Unlock()
	frame := &terminalcontrolv1.RawTunnelFrame{
		GatewayInstanceId: c.cfg.TerminalControlGatewayID,
		TunnelGeneration:  c.generation,
		PeerId:            peerID,
		PeerKind:          kind,
		PeerSequence:      sequence,
		FrameKind:         terminalcontrolv1.FrameKind_FRAME_KIND_BYTES,
		OpaqueBytes:       append([]byte(nil), payload...),
	}
	if err := c.enqueue(frame); err != nil {
		c.ClosePeer(peerID, 1013)
		return err
	}
	return nil
}

func (c *Client) ClosePeer(peerID string, code uint32) {
	if c == nil {
		return
	}
	current := c.removePeer(peerID)
	if current == nil {
		return
	}
	_ = c.enqueue(&terminalcontrolv1.RawTunnelFrame{
		GatewayInstanceId: c.cfg.TerminalControlGatewayID,
		TunnelGeneration:  c.generation,
		PeerId:            peerID,
		PeerKind:          current.kind,
		FrameKind:         terminalcontrolv1.FrameKind_FRAME_KIND_CLOSE,
		CloseCode:         code,
	})
}

func (c *Client) CreateMobileEdgeTicket(ctx context.Context, controlTicket string) (*terminalcontrolv1.CreateMobileEdgeTicketResponse, error) {
	if c == nil || controlTicket == "" {
		return nil, ErrUnavailable
	}
	return c.rpc.CreateMobileEdgeTicket(ctx, &terminalcontrolv1.CreateMobileEdgeTicketRequest{AnswerControlTicket: controlTicket})
}

func (c *Client) ConsumeMobileEdgeTicket(ctx context.Context, edgeTicket string) (*terminalcontrolv1.ConsumeMobileEdgeTicketResponse, error) {
	if c == nil || edgeTicket == "" {
		return nil, ErrUnavailable
	}
	return c.rpc.ConsumeMobileEdgeTicket(ctx, &terminalcontrolv1.ConsumeMobileEdgeTicketRequest{EdgeTicket: edgeTicket})
}

func (c *Client) enqueue(frame *terminalcontrolv1.RawTunnelFrame) error {
	size := int64(len(frame.GetOpaqueBytes()))
	if c.queuedBytes.Add(size) > int64(c.cfg.TerminalControlMaxQueueBytes) {
		c.queuedBytes.Add(-size)
		return ErrQueueFull
	}
	select {
	case <-c.done:
		c.queuedBytes.Add(-size)
		return ErrUnavailable
	case c.sendQueue <- queuedFrame{frame: frame, bytes: size}:
		return nil
	default:
		c.queuedBytes.Add(-size)
		return ErrQueueFull
	}
}

func (c *Client) sendLoop() {
	for {
		select {
		case <-c.done:
			return
		case item := <-c.sendQueue:
			c.queuedBytes.Add(-item.bytes)
			if err := c.stream.Send(item.frame); err != nil {
				c.shutdownPeers()
				return
			}
		}
	}
}

func (c *Client) receiveLoop() {
	for {
		frame, err := c.stream.Recv()
		if err != nil {
			c.shutdownPeers()
			return
		}
		c.peersMu.RLock()
		current := c.peers[frame.GetPeerId()]
		c.peersMu.RUnlock()
		if current == nil {
			continue
		}
		switch frame.GetFrameKind() {
		case terminalcontrolv1.FrameKind_FRAME_KIND_BYTES:
			if len(frame.GetOpaqueBytes()) == 0 || len(frame.GetOpaqueBytes()) > c.cfg.TerminalControlMaxFrameBytes {
				c.ClosePeer(frame.GetPeerId(), 1011)
				continue
			}
			handlerErr := current.handler(append([]byte(nil), frame.GetOpaqueBytes()...))
			if handlerErr != nil {
				slog.Warn(
					"terminal-control outbound frame delivery failed",
					"peer_kind", current.kind.String(),
					"reason", handlerErr.Error(),
				)
				c.ClosePeer(frame.GetPeerId(), 1011)
				continue
			}
			if current.kind == terminalcontrolv1.PeerKind_PEER_KIND_DESKTOP_BRIDGE &&
				frame.GetPeerSequence() == 1 {
				slog.Info(
					"terminal-control first desktop outbound frame delivered",
					"peer_kind", current.kind.String(),
				)
			}
		case terminalcontrolv1.FrameKind_FRAME_KIND_CLOSE:
			c.removePeer(frame.GetPeerId())
		}
	}
}

func (c *Client) removePeer(peerID string) *peer {
	c.peersMu.Lock()
	defer c.peersMu.Unlock()
	current := c.peers[peerID]
	delete(c.peers, peerID)
	return current
}

func (c *Client) shutdownPeers() {
	c.closeOnce.Do(func() {
		close(c.done)
		c.peersMu.Lock()
		clear(c.peers)
		c.peersMu.Unlock()
	})
}

func (c *Client) Close() error {
	if c == nil {
		return nil
	}
	c.shutdownPeers()
	return c.connection.Close()
}

func transportCredentials(cfg config.Config) (credentials.TransportCredentials, error) {
	if cfg.TerminalControlAllowInsecure {
		return insecure.NewCredentials(), nil
	}
	certificate, err := tls.LoadX509KeyPair(cfg.TerminalControlMTLSCert, cfg.TerminalControlMTLSKey)
	if err != nil {
		return nil, fmt.Errorf("load terminal-control client certificate: %w", err)
	}
	caBytes, err := os.ReadFile(cfg.TerminalControlMTLSCA)
	if err != nil {
		return nil, fmt.Errorf("read terminal-control CA: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caBytes) {
		return nil, errors.New("terminal-control CA is invalid")
	}
	return credentials.NewTLS(&tls.Config{
		MinVersion:   tls.VersionTLS13,
		RootCAs:      pool,
		Certificates: []tls.Certificate{certificate},
		ServerName:   "terminal-control",
	}), nil
}

var _ Gateway = (*Client)(nil)
