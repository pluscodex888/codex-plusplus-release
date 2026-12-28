package nativewss

import (
	"encoding/binary"
	"fmt"
	"sync"
	"time"
)

// WebSocketConn adapts the message-level native connection to the small method
// surface used by the existing WebSocket executors. Chromium owns ping/pong,
// masking, fragmentation and compression; this wrapper never serializes raw
// WebSocket frames itself.
type WebSocketConn struct {
	conn Conn

	mu          sync.RWMutex
	pingHandler func(string) error
}

func WrapConn(conn Conn) *WebSocketConn {
	if conn == nil {
		return nil
	}
	return &WebSocketConn{conn: conn}
}

func (c *WebSocketConn) Underlying() Conn {
	if c == nil {
		return nil
	}
	return c.conn
}

func (c *WebSocketConn) WriteMessage(messageType int, payload []byte) error {
	if c == nil || c.conn == nil {
		return ErrUnavailable
	}
	var typ MessageType
	switch messageType {
	case 1:
		typ = MessageText
	case 2:
		typ = MessageBinary
	default:
		return fmt.Errorf("%w: websocket message type=%d", ErrInvalidMessage, messageType)
	}
	return c.conn.SendMessage(Message{Type: typ, Payload: append([]byte(nil), payload...)})
}

func (c *WebSocketConn) ReadMessage() (messageType int, payload []byte, err error) {
	if c == nil || c.conn == nil {
		return 0, nil, ErrUnavailable
	}
	message, err := c.conn.ReadMessage()
	if err != nil {
		return 0, nil, err
	}
	return int(message.Type), message.Payload, nil
}

// Close performs the graceful native close handshake and then releases the
// opaque native connection exactly once. The underlying Conn.Close method is
// intentionally separate for callers that need to keep the handle during a
// close-state observation.
func (c *WebSocketConn) Close() error {
	if c == nil || c.conn == nil {
		return nil
	}
	err := c.conn.Close(1000, nil)
	c.conn.Destroy()
	return err
}

func (c *WebSocketConn) SetReadDeadline(deadline time.Time) error {
	if c == nil || c.conn == nil {
		return ErrUnavailable
	}
	if setter, ok := c.conn.(interface{ SetReadDeadline(time.Time) error }); ok {
		return setter.SetReadDeadline(deadline)
	}
	return nil
}

// Native Chromium consumes protocol Ping frames and emits Pong frames inside
// the channel. The handler is retained for API compatibility; a future ABI can
// surface control callbacks without changing the executor-facing wrapper.
func (c *WebSocketConn) SetPingHandler(handler func(string) error) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.pingHandler = handler
	c.mu.Unlock()
}

func (c *WebSocketConn) WriteControl(messageType int, payload []byte, deadline time.Time) error {
	if c == nil || c.conn == nil {
		return ErrUnavailable
	}
	switch messageType {
	case 8: // CloseMessage
		code := uint16(1000)
		reason := payload
		if len(payload) >= 2 {
			code = binary.BigEndian.Uint16(payload[:2])
			reason = payload[2:]
		}
		return c.conn.Close(code, reason)
	case 10: // PongMessage: Chromium sends protocol Pong responses itself.
		return nil
	case 9: // PingMessage: control frames are intentionally native-owned.
		return nil
	default:
		return fmt.Errorf("%w: unsupported control message type=%d", ErrInvalidMessage, messageType)
	}
}

func (c *WebSocketConn) EnableWriteCompression(bool) {}
