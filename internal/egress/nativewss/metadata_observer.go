package nativewss

import "time"

// MessageMetadata is the only data exposed by the optional WSS observation
// wrapper. It deliberately carries message direction, type and size, but
// never a message payload, header value or credential. The timestamp is
// captured after the native operation succeeds so a risk collector can reason
// about overlap without becoming part of the transport's success path.
type MessageMetadata struct {
	Direction   string
	Type        MessageType
	PayloadSize int
	ObservedAt  time.Time
}

// MessageMetadataObserver receives metadata for successful native WSS message
// operations. It must be non-blocking; panics are recovered by the wrapper so
// an observation failure cannot alter the upstream transport result.
type MessageMetadataObserver func(MessageMetadata)

// ObservedWebSocketConn is an opt-in wrapper for isolated risk observation.
// WrapConn remains the production default and performs no observation.
type ObservedWebSocketConn struct {
	*WebSocketConn
	observer MessageMetadataObserver
}

// WrapConnWithMetadataObserver wraps a native connection with a metadata-only
// observer. A nil observer is equivalent to WrapConn.
func WrapConnWithMetadataObserver(conn Conn, observer MessageMetadataObserver) *ObservedWebSocketConn {
	return &ObservedWebSocketConn{WebSocketConn: WrapConn(conn), observer: observer}
}

func (c *ObservedWebSocketConn) emit(metadata MessageMetadata) {
	if c == nil || c.observer == nil {
		return
	}
	if metadata.ObservedAt.IsZero() {
		metadata.ObservedAt = time.Now().UTC()
	}
	func() {
		defer func() { _ = recover() }()
		c.observer(metadata)
	}()
}

func (c *ObservedWebSocketConn) WriteMessage(messageType int, payload []byte) error {
	if c == nil || c.WebSocketConn == nil {
		return ErrUnavailable
	}
	err := c.WebSocketConn.WriteMessage(messageType, payload)
	if err == nil {
		c.emit(MessageMetadata{
			Direction:   "outbound",
			Type:        MessageType(messageType),
			PayloadSize: len(payload),
		})
	}
	return err
}

func (c *ObservedWebSocketConn) ReadMessage() (messageType int, payload []byte, err error) {
	if c == nil || c.WebSocketConn == nil {
		return 0, nil, ErrUnavailable
	}
	messageType, payload, err = c.WebSocketConn.ReadMessage()
	if err == nil {
		c.emit(MessageMetadata{
			Direction:   "inbound",
			Type:        MessageType(messageType),
			PayloadSize: len(payload),
		})
	}
	return messageType, payload, err
}
