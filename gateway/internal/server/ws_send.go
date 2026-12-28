package server

import (
	"errors"
	"time"

	"answergata/internal/bridgecrypto"
	"answergata/internal/relayclient"
	"answergata/internal/terminalgateway"
	bridgev2 "answergata/proto/bridge/v2"
	terminalcontrolv1 "answergata/proto/terminal/control/v1"
	"github.com/gorilla/websocket"
	"google.golang.org/protobuf/proto"
)

var errIdentityMismatch = errors.New("connection identity mismatch")

const imageDeliveryCapability = "image-delivery-v1"

// A zero configured context limit means unlimited inside the gateway. Older
// deployed sidecars interpret a zero ServerHello field as "chunking disabled",
// so advertise the largest value the wire contract can represent while keeping
// the authoritative server-side limit unlimited.
const unlimitedContextBytesAdvertisement = ^uint32(0)

func (c *wsClient) send(requestID string, method bridgev2.Method, payload proto.Message, final bool) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	c.lastWrite++
	frame, err := sealFrame(c.session, c.connectionID, requestID, method, c.lastWrite, c.lastRead, payload, "s2c", final)
	if err != nil {
		return err
	}
	raw, err := proto.Marshal(frame)
	if err != nil {
		return err
	}
	_ = c.conn.SetWriteDeadline(time.Now().Add(15 * time.Second))
	return c.conn.WriteMessage(websocket.BinaryMessage, raw)
}

func (c *wsClient) handleHello(frame *bridgev2.EncryptedFrame, payload []byte) error {
	hello := &bridgev2.ClientHello{}
	if err := proto.Unmarshal(payload, hello); err != nil {
		return err
	}
	if hello.GetDeviceId() != c.session.DeviceID || hello.GetPlatform() != c.session.Platform {
		return errIdentityMismatch
	}
	c.imageDeliveryNegotiated = hasCapability(hello.GetCapabilities(), imageDeliveryCapability)
	c.teamReadNegotiated = c.server.cfg.TeamReadEnabled && hasCapability(hello.GetCapabilities(), teamReadCapability)
	c.stateMu.Lock()
	// Keep the completed negotiation for observation cancellation and business
	// stop until disconnect, even if a later Hello arrives after disabling work.
	c.teamContextNegotiated = c.teamContextNegotiated || (c.server.cfg.TeamContextEnabled && hasCapability(hello.GetCapabilities(), relayclient.TeamContextCapability))
	c.teamProjectMetadataNegotiated = c.teamProjectMetadataNegotiated || (c.server.cfg.TeamContextEnabled && hasCapability(hello.GetCapabilities(), relayclient.TeamProjectMetadataCapability))
	c.stateMu.Unlock()
	if c.conn != nil {
		limit := c.server.cfg.MaxFrameBytes
		if c.teamControlWasNegotiated() && limit < maxTeamControlCiphertextBytes {
			limit = maxTeamControlCiphertextBytes
		}
		c.conn.SetReadLimit(websocketReadLimit(limit))
	}
	terminalRequested := hello.GetTerminalRouteWireVersion() == 1 &&
		hasCapability(hello.GetCapabilities(), "terminal-opaque-tunnel/v1")
	c.terminalNegotiated = c.server.cfg.TerminalControlEnabled &&
		c.server.terminalGateway != nil &&
		terminalRequested
	terminalResult := "not_requested"
	if terminalRequested && !c.server.cfg.TerminalControlEnabled {
		terminalResult = "feature_disabled"
	} else if terminalRequested && c.server.terminalGateway == nil {
		terminalResult = "gateway_missing"
	}
	if c.terminalNegotiated {
		err := c.server.terminalGateway.OpenPeer(
			contextWithoutCancel(),
			c.connectionID,
			terminalcontrolv1.PeerKind_PEER_KIND_DESKTOP_BRIDGE,
			"",
			c.sendTerminalRoute,
		)
		if err != nil && !errors.Is(err, terminalgateway.ErrUnavailable) {
			c.server.log.Warn(
				"terminal-control desktop bridge negotiation",
				"requested", true,
				"result", "open_failed",
				"platform", terminalLogPlatform(c.session.Platform),
			)
			return err
		}
		if err != nil {
			c.terminalNegotiated = false
			terminalResult = "gateway_unavailable"
		} else {
			terminalResult = "negotiated"
		}
	}
	c.server.log.Info(
		"terminal-control desktop bridge negotiation",
		"requested", terminalRequested,
		"result", terminalResult,
		"platform", terminalLogPlatform(c.session.Platform),
	)
	return c.send(frame.GetRequestId(), bridgev2.Method_SYSTEM_HELLO, c.serverHello(), true)
}

// terminalLogPlatform deliberately keeps the observability value to a small,
// non-identifying enum even if a malformed or future session reaches this
// code. Do not log the raw client-supplied platform value.
func terminalLogPlatform(platform string) string {
	switch platform {
	case "windows", "macos", "linux":
		return platform
	default:
		return "unknown"
	}
}

func (c *wsClient) serverHello() *bridgev2.ServerHello {
	hello := &bridgev2.ServerHello{
		ConnectionId:         c.connectionID,
		ServerTimeMs:         time.Now().UnixMilli(),
		HeartbeatSeconds:     60,
		MaxConcurrentStreams: uint32(c.server.cfg.MaxConcurrentStreams),
		MaxFrameBytes:        uint32(c.server.cfg.MaxFrameBytes),
		MaxContextBytes:      advertisedMaxContextBytes(c.server.cfg.MaxContextBytes),
	}
	if c.imageDeliveryNegotiated {
		hello.Capabilities = append(hello.Capabilities, imageDeliveryCapability)
	}
	if c.teamReadNegotiated {
		hello.Capabilities = append(hello.Capabilities, teamReadCapability)
	}
	if c.teamContextReady() {
		hello.Capabilities = append(hello.Capabilities, relayclient.TeamContextCapability)
	}
	if c.teamProjectMetadataReady() {
		hello.Capabilities = append(hello.Capabilities, relayclient.TeamProjectMetadataCapability)
	}
	if c.terminalNegotiated {
		hello.Capabilities = append(hello.Capabilities, "terminal-opaque-tunnel/v1")
		hello.TerminalRouteWireVersion = 1
	}
	return hello
}

func advertisedMaxContextBytes(configured int) uint32 {
	if configured <= 0 || uint64(configured) > uint64(unlimitedContextBytesAdvertisement) {
		return unlimitedContextBytesAdvertisement
	}
	return uint32(configured)
}

func (c *wsClient) handleHeartbeat(frame *bridgev2.EncryptedFrame) error {
	return c.send(frame.GetRequestId(), bridgev2.Method_SYSTEM_ACK, c.serverHello(), true)
}

func (c *wsClient) sendTerminalRoute(payload []byte) error {
	requestID, err := bridgecrypto.RandomToken(12)
	if err != nil {
		return err
	}
	if err := c.send(requestID, bridgev2.Method_TERMINAL_ROUTE, &bridgev2.TerminalControlOpaquePayload{
		OpaqueBytes: append([]byte(nil), payload...),
	}, true); err != nil {
		return err
	}
	c.logFirstTerminalOutbound()
	return nil
}

func (c *wsClient) logFirstTerminalOutbound() {
	c.terminalOutboundLogOnce.Do(func() {
		if c.server == nil || c.server.log == nil {
			return
		}
		c.server.log.Info(
			"terminal-control first desktop outbound frame delivered",
			"platform", terminalLogPlatform(c.session.Platform),
		)
	})
}

func hasCapability(capabilities []string, target string) bool {
	for _, capability := range capabilities {
		if capability == target {
			return true
		}
	}
	return false
}
