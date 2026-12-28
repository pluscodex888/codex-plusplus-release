package server

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"answergata/internal/bridgecrypto"
	"answergata/internal/store"
	bridgev2 "answergata/proto/bridge/v2"
	"github.com/gorilla/websocket"
	"google.golang.org/protobuf/proto"
)

type wsClient struct {
	server                        *Server
	conn                          *websocket.Conn
	session                       store.Session
	connectionID                  string
	writeMu                       sync.Mutex
	stateMu                       sync.Mutex
	lastRead                      uint64
	lastWrite                     uint64
	cancels                       map[string]context.CancelFunc
	leaseKey                      string
	leaseID                       string
	done                          chan struct{}
	terminalNegotiated            bool
	imageDeliveryNegotiated       bool
	teamReadNegotiated            bool
	teamReadCancels               map[string]context.CancelFunc
	teamContextNegotiated         bool
	teamProjectMetadataNegotiated bool
	teamControlCancels            map[string]context.CancelFunc
	teamControlActions            map[string]string
	terminalInboundObserved       bool
	terminalOutboundLogOnce       sync.Once
}

const websocketLeaseTTL = 90 * time.Second

// MaxFrameBytes limits the encrypted payload. A websocket message also carries
// the protobuf EncryptedFrame envelope (identity, nonce and signature). Keep a
// bounded envelope allowance so a valid payload at the configured limit is not
// rejected by Gorilla before openFrame can enforce the ciphertext limit.
const websocketFrameEnvelopeReserve = 64 << 10

func websocketReadLimit(maxFrameBytes int) int64 {
	if maxFrameBytes <= 0 {
		return int64(websocketFrameEnvelopeReserve)
	}
	max := int64(maxFrameBytes)
	reserve := int64(websocketFrameEnvelopeReserve)
	if max > int64(^uint64(0)>>1)-reserve {
		return int64(^uint64(0) >> 1)
	}
	return max + reserve
}

func (s *Server) websocket(w http.ResponseWriter, r *http.Request) {
	ticket, err := s.store.ConsumeTicket(r.Context(), r.URL.Query().Get("t"))
	if err != nil {
		fakeNotFound(w)
		return
	}
	session, err := s.store.GetSession(r.Context(), ticket.SessionID)
	if err != nil || session.DeviceID != ticket.DeviceID {
		fakeNotFound(w)
		return
	}
	connectionID, err := bridgecrypto.RandomToken(16)
	if err != nil {
		fakeNotFound(w)
		return
	}
	leaseKey := "ws:" + session.ID
	acquired, err := s.store.AcquireLease(r.Context(), leaseKey, connectionID, s.cfg.MaxConnectionsPerSession, websocketLeaseTTL)
	if err != nil || !acquired {
		fakeNotFound(w)
		return
	}
	defer func() {
		if releaseErr := s.store.ReleaseLease(contextWithoutCancel(), leaseKey, connectionID); releaseErr != nil {
			s.log.Warn("release websocket lease failed", "error", releaseErr)
		}
	}()
	conn, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	client := &wsClient{server: s, conn: conn, session: session, connectionID: connectionID, cancels: map[string]context.CancelFunc{}, leaseKey: leaseKey, leaseID: connectionID, done: make(chan struct{})}
	trafficStore, hasTrafficStore := s.store.(store.TrafficStore)
	if hasTrafficStore {
		if err := trafficStore.UpsertTrafficPresence(contextWithoutCancel(), connectionID, session.UserID, session.UserEmail, session.DeviceID, websocketLeaseTTL); err != nil {
			s.log.Warn("record websocket traffic presence failed", "error", err)
		} else {
			defer func() {
				if err := trafficStore.RemoveTrafficPresence(contextWithoutCancel(), connectionID); err != nil {
					s.log.Warn("remove websocket traffic presence failed", "error", err)
				}
			}()
		}
	}
	client.run()
}

func (c *wsClient) run() {
	defer c.conn.Close()
	defer c.cancelAll()
	defer c.cancelTeamReads()
	defer c.cancelTeamControls()
	defer func() {
		if c.terminalNegotiated && c.server.terminalGateway != nil {
			c.server.terminalGateway.ClosePeer(c.connectionID, 1000)
		}
	}()
	defer close(c.done)
	c.conn.SetReadLimit(websocketReadLimit(c.server.cfg.MaxFrameBytes))
	_ = c.conn.SetReadDeadline(time.Now().Add(75 * time.Second))
	c.conn.SetPongHandler(func(string) error { return c.conn.SetReadDeadline(time.Now().Add(75 * time.Second)) })
	go c.pingLoop(c.done)
	for {
		kind, raw, err := c.conn.ReadMessage()
		if err != nil {
			if errors.Is(err, websocket.ErrReadLimit) {
				c.server.log.Warn("ws frame rejected", "reason", "message-too-big", "max_frame_bytes", c.server.cfg.MaxFrameBytes)
			} else {
				c.logIngressRejection("read")
			}
			return
		}
		if kind != websocket.BinaryMessage {
			c.logIngressRejection("binary")
			_ = c.conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseUnsupportedData, "binary only"), time.Now().Add(time.Second))
			return
		}
		frame := &bridgev2.EncryptedFrame{}
		if proto.Unmarshal(raw, frame) != nil || frame.GetSequence() != c.lastRead+1 {
			c.logIngressRejection("protobuf_or_sequence")
			return
		}
		if c.lastRead == 0 {
			if frame.GetMethod() != bridgev2.Method_SYSTEM_HELLO || frame.GetConnectionId() != "" {
				c.logIngressRejection("initial_hello")
				return
			}
		} else if frame.GetConnectionId() != c.connectionID {
			c.logIngressRejection("connection_identity")
			return
		}
		payload, err := c.server.openFrameWithLimit(c.session, frame, "c2s", false, c.inboundFrameLimit(frame.GetMethod()))
		if err != nil {
			c.logIngressRejection("frame_crypto")
			return
		}
		c.lastRead = frame.GetSequence()
		if err := c.handle(frame, payload); err != nil {
			c.server.log.Warn("ws request failed", "request_id", frame.GetRequestId(), "error", err)
			return
		}
	}
}

// logIngressRejection intentionally records only a fixed stage code. It must
// never include frame bytes, identifiers, signatures, account data or tokens.
func (c *wsClient) logIngressRejection(stage string) {
	if c.server.log != nil {
		c.server.log.Warn("ws ingress rejected", "stage", stage)
	}
}

func (c *wsClient) pingLoop(done <-chan struct{}) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-done:
			return
		case <-ticker.C:
			if err := c.server.store.RefreshLease(contextWithoutCancel(), c.leaseKey, c.leaseID, websocketLeaseTTL); err != nil {
				c.server.log.Warn("refresh websocket lease failed", "error", err)
				_ = c.conn.Close()
				return
			}
			if trafficStore, ok := c.server.store.(store.TrafficStore); ok {
				if err := trafficStore.RefreshTrafficPresence(contextWithoutCancel(), c.connectionID, websocketLeaseTTL); err != nil {
					c.server.log.Warn("refresh websocket traffic presence failed", "error", err)
				}
			}
			c.writeMu.Lock()
			err := c.conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(5*time.Second))
			c.writeMu.Unlock()
			if err != nil {
				return
			}
		}
	}
}

func (c *wsClient) handle(frame *bridgev2.EncryptedFrame, payload []byte) error {
	switch frame.GetMethod() {
	case bridgev2.Method_SYSTEM_HELLO:
		return c.handleHello(frame, payload)
	case bridgev2.Method_SYSTEM_HEARTBEAT:
		return c.handleHeartbeat(frame)
	case bridgev2.Method_CONTEXT_OPEN:
		return c.handleContextOpen(frame, payload)
	case bridgev2.Method_CONTEXT_APPEND:
		return c.handleContextAppend(frame, payload)
	case bridgev2.Method_CONTEXT_CLOSE:
		return c.handleContextClose(frame, payload)
	case bridgev2.Method_MODEL_LIST:
		go c.handleModelList(frame)
		return nil
	case bridgev2.Method_MODEL_RESPONSES, bridgev2.Method_MODEL_CHAT_COMPLETIONS, bridgev2.Method_MODEL_RESPONSES_COMPACT:
		go c.handleModelStream(frame, payload)
		return nil
	case bridgev2.Method_MODEL_CANCEL:
		return c.handleModelCancel(frame, payload)
	case bridgev2.Method_TEAM_READ:
		return c.handleTeamRead(frame, payload)
	case bridgev2.Method_TEAM_READ_CANCEL:
		return c.handleTeamReadCancel(frame, payload)
	case bridgev2.Method_TEAM_CONTROL:
		return c.handleTeamControl(frame, payload)
	case bridgev2.Method_TEAM_CONTROL_CANCEL:
		return c.handleTeamControlCancel(frame, payload)
	case bridgev2.Method_USER_ROUTING_CAPABILITIES, bridgev2.Method_USER_ROUTING_LEVEL, bridgev2.Method_USER_ROUTING_CHANNELS, bridgev2.Method_USER_ROUTING_REGISTER, bridgev2.Method_USER_ROUTING_OPTIONS, bridgev2.Method_USER_ROUTING_ADMISSIONS, bridgev2.Method_USER_ROUTING_RESTORE, bridgev2.Method_USER_ROUTING_EVENTS,
		bridgev2.Method_IMAGE_GENERATIONS, bridgev2.Method_IMAGE_QUEUE_GET, bridgev2.Method_IMAGE_DELIVERY_PROFILE, bridgev2.Method_NOTICE_SUBSCRIBE, bridgev2.Method_DEVICE_REWARD_CLAIM:
		go c.handleBusinessJSON(frame, payload)
		return nil
	case bridgev2.Method_TERMINAL_ROUTE:
		return c.handleTerminalRoute(payload)
	default:
		return errors.New("method not allowed")
	}
}

func (c *wsClient) handleTerminalRoute(payload []byte) error {
	if !c.terminalNegotiated || c.server.terminalGateway == nil {
		return errors.New("terminal route not negotiated")
	}
	message := &bridgev2.TerminalControlOpaquePayload{}
	if err := proto.Unmarshal(payload, message); err != nil {
		return err
	}
	opaque := message.GetOpaqueBytes()
	if len(opaque) == 0 || len(opaque) > c.server.cfg.TerminalControlMaxFrameBytes {
		return errors.New("invalid terminal route frame")
	}
	firstInbound := !c.terminalInboundObserved
	c.terminalInboundObserved = true
	if err := c.server.terminalGateway.Send(c.connectionID, opaque); err != nil {
		if c.server.log != nil {
			c.server.log.Warn(
				"terminal-control desktop inbound frame forwarding failed",
				"first_frame", firstInbound,
				"platform", terminalLogPlatform(c.session.Platform),
				"reason", err.Error(),
			)
		}
		return err
	}
	if firstInbound && c.server.log != nil {
		c.server.log.Info(
			"terminal-control first desktop inbound frame forwarded",
			"platform", terminalLogPlatform(c.session.Platform),
		)
	}
	return nil
}

func (c *wsClient) cancelAll() {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	for _, cancel := range c.cancels {
		cancel()
	}
	clear(c.cancels)
}
