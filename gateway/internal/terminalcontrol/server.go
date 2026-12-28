package terminalcontrol

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"math"
	"regexp"
	"strconv"
	"sync"
	"time"

	terminalcontrolv1 "answergata/proto/terminal/control/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

type gatewayConnection struct {
	id         string
	generation uint64
	stream     grpc.BidiStreamingServer[terminalcontrolv1.RawTunnelFrame, terminalcontrolv1.RawTunnelFrame]
	sendMu     sync.Mutex
}

type tunnelSendError struct {
	err error
}

func (e *tunnelSendError) Error() string {
	return "tunnel send failed: " + e.err.Error()
}

func (e *tunnelSendError) Unwrap() error {
	return e.err
}

type routeFrameError struct {
	err error
}

func (e *routeFrameError) Error() string {
	return e.err.Error()
}

func (e *routeFrameError) Unwrap() error {
	return e.err
}

func (e *routeFrameError) GRPCStatus() *status.Status {
	return status.Convert(e.err)
}

func nonFatalRouteError(err error) error {
	if err == nil {
		return nil
	}
	return &routeFrameError{err: err}
}

func (g *gatewayConnection) send(frame *terminalcontrolv1.RawTunnelFrame) error {
	g.sendMu.Lock()
	defer g.sendMu.Unlock()
	return g.stream.Send(frame)
}

type edgeTicket struct {
	principal           *Principal
	expiresAt           time.Time
	consumed            bool
	policyRevision      string
	hostGenerationID    string
	resourceFingerprint string
	observationSequence uint64
	connectionEpoch     uint64
	desktopBindID       string
}

type peerState struct {
	key                    string
	id                     string
	kind                   terminalcontrolv1.PeerKind
	gateway                *gatewayConnection
	principal              *Principal
	deviceID               string
	controlRouteID         string
	epoch                  uint64
	lastSequence           uint64
	outSequence            uint64
	lastSeen               time.Time
	authorizedUntil        time.Time
	bindID                 string
	controlProtocolVersion uint32
	controlState           *terminalcontrolv1.DesktopControlStateV1
	controlStatus          *terminalcontrolv1.AuthoritativeControlStatusV1
	firstHeartbeatAccepted bool
}

type routeState struct {
	id                  string
	connectionID        string
	deviceID            string
	mobilePeerKey       string
	desktopPeerKey      string
	mobileClientID      string
	ownershipRevision   string
	credentialVersion   string
	authorizedUntil     time.Time
	authorization       string
	connectionEpoch     uint64
	desktopBindID       string
	policyRevision      string
	hostGenerationID    string
	resourceFingerprint string
	observationSequence uint64
}

type PresenceState struct {
	Online                     bool   `json:"online"`
	BridgeOnline               bool   `json:"bridge_online"`
	ConnectionEpoch            string `json:"connection_epoch"`
	LastSeenAtMS               string `json:"last_seen_at_ms"`
	ControlChannelUp           bool   `json:"control_channel_online"`
	AuthorizationEnds          string `json:"authorization_expires_at_ms"`
	AcceptsMobileControl       bool   `json:"accepts_mobile_control"`
	HostReady                  bool   `json:"host_ready"`
	RuntimeReady               bool   `json:"runtime_ready"`
	RemotelyControllable       bool   `json:"remotely_controllable"`
	LocalControlPolicyRevision string `json:"local_control_policy_revision"`
	ControlStateSequence       string `json:"control_state_sequence"`
	HostGenerationID           string `json:"host_generation_id"`
	ObservationSequence        string `json:"observation_sequence"`
	ObservedAtMS               string `json:"observed_at_ms"`
	ValidUntilMS               string `json:"valid_until_ms"`
}

type revokeFenceKey struct {
	ownerUserID string
	deviceID    string
}

type Server struct {
	terminalcontrolv1.UnimplementedTerminalControlGatewayServer
	cfg               Config
	answer            *AnswerClient
	now               func() time.Time
	mu                sync.Mutex
	gateways          map[string]*gatewayConnection
	peers             map[string]*peerState
	desktop           map[string]string
	routes            map[string]*routeState
	edgeTickets       map[string]*edgeTicket
	deviceEpoch       map[string]uint64
	deviceObservation map[string]uint64
	revokeFence       map[revokeFenceKey]uint64
}

var (
	localPolicyRevisionPattern = regexp.MustCompile(`^[1-9][0-9]{0,19}$`)
	hostGenerationPattern      = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[1-8][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	resourceFingerprintPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

const maxControlObservationTTL = 65 * time.Second

const mobileRouteSupersededPayloadV1 = `{"v":1,"type":"route_closed","reason":"terminal_connection_superseded"}`

func NewServer(cfg Config, answer *AnswerClient) *Server {
	return &Server{
		cfg:               cfg,
		answer:            answer,
		now:               time.Now,
		gateways:          map[string]*gatewayConnection{},
		peers:             map[string]*peerState{},
		desktop:           map[string]string{},
		routes:            map[string]*routeState{},
		edgeTickets:       map[string]*edgeTicket{},
		deviceEpoch:       map[string]uint64{},
		deviceObservation: map[string]uint64{},
		revokeFence:       map[revokeFenceKey]uint64{},
	}
}

func (s *Server) Presence(deviceIDs []string) map[string]*PresenceState {
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cleanupLocked(now)
	result := make(map[string]*PresenceState, len(deviceIDs))
	for _, deviceID := range deviceIDs {
		state := &PresenceState{
			ConnectionEpoch:      "0",
			LastSeenAtMS:         "0",
			AuthorizationEnds:    "0",
			ControlStateSequence: "0",
			ObservationSequence:  "0",
			ObservedAtMS:         "0",
			ValidUntilMS:         "0",
		}
		if key := s.desktop[deviceID]; key != "" {
			if peer := s.peers[key]; peer != nil {
				statusSnapshot := s.authoritativeControlStatusLocked(peer, now)
				state.Online = statusSnapshot.GetBridgeOnline()
				state.BridgeOnline = statusSnapshot.GetBridgeOnline()
				state.ControlChannelUp = statusSnapshot.GetControlChannelOnline()
				state.ConnectionEpoch = strconv.FormatUint(peer.epoch, 10)
				state.LastSeenAtMS = strconv.FormatInt(peer.lastSeen.UnixMilli(), 10)
				if !peer.authorizedUntil.IsZero() {
					state.AuthorizationEnds = strconv.FormatInt(peer.authorizedUntil.UnixMilli(), 10)
				}
				state.AcceptsMobileControl = statusSnapshot.GetAcceptsMobileControl()
				state.HostReady = statusSnapshot.GetHostReady()
				state.RuntimeReady = statusSnapshot.GetRuntimeReady()
				state.RemotelyControllable = statusSnapshot.GetRemotelyControllable()
				state.LocalControlPolicyRevision = statusSnapshot.GetLocalControlPolicyRevision()
				state.ControlStateSequence = strconv.FormatUint(statusSnapshot.GetControlStateSequence(), 10)
				state.HostGenerationID = statusSnapshot.GetHostGenerationId()
				state.ObservationSequence = strconv.FormatUint(statusSnapshot.GetObservationSequence(), 10)
				state.ObservedAtMS = strconv.FormatInt(statusSnapshot.GetObservedAtMs(), 10)
				state.ValidUntilMS = strconv.FormatInt(statusSnapshot.GetValidUntilMs(), 10)
			}
		}
		result[deviceID] = state
	}
	return result
}

func (s *Server) RevokeDevice(
	ownerUserID string,
	deviceID string,
	ownershipRevision string,
) {
	revokeRevision, ok := parsePositiveRevision(ownershipRevision)
	if !ok {
		return
	}
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	fenceKey := revokeFenceKey{ownerUserID: ownerUserID, deviceID: deviceID}
	if revokeRevision > s.revokeFence[fenceKey] {
		s.revokeFence[fenceKey] = revokeRevision
	}
	revokeRevision = s.revokeFence[fenceKey]
	s.cleanupLocked(now)

	if desktop := s.peers[s.desktop[deviceID]]; desktop != nil &&
		desktop.principal != nil &&
		desktop.principal.OwnerUserID == ownerUserID &&
		revisionPrecedes(desktop.principal.OwnershipRevision, revokeRevision) {
		s.closePeerLocked(desktop.key)
	}
	for routeID, route := range s.routes {
		mobile := s.peers[route.mobilePeerKey]
		if route.deviceID == deviceID &&
			revisionPrecedes(route.ownershipRevision, revokeRevision) &&
			mobile != nil &&
			mobile.principal != nil &&
			mobile.principal.OwnerUserID == ownerUserID {
			delete(s.routes, routeID)
		}
	}
	for key, peer := range s.peers {
		if peer.kind == terminalcontrolv1.PeerKind_PEER_KIND_MOBILE_WS &&
			peer.principal != nil &&
			peer.principal.OwnerUserID == ownerUserID &&
			peer.principal.DeviceID == deviceID &&
			revisionPrecedes(peer.principal.OwnershipRevision, revokeRevision) {
			s.closePeerLocked(key)
		}
	}
	for tokenHash, ticket := range s.edgeTickets {
		if ticket.principal != nil &&
			ticket.principal.OwnerUserID == ownerUserID &&
			ticket.principal.DeviceID == deviceID &&
			revisionPrecedes(ticket.principal.OwnershipRevision, revokeRevision) {
			delete(s.edgeTickets, tokenHash)
		}
	}
}

func (s *Server) CreateMobileEdgeTicket(ctx context.Context, request *terminalcontrolv1.CreateMobileEdgeTicketRequest) (*terminalcontrolv1.CreateMobileEdgeTicketResponse, error) {
	if request == nil || len(request.GetAnswerControlTicket()) < 32 {
		return nil, status.Error(codes.NotFound, "not found")
	}
	principal, err := s.answer.ConsumeTicket(ctx, request.GetAnswerControlTicket())
	if err != nil || principal == nil || principal.ClientRole != "mobile" {
		return nil, status.Error(codes.NotFound, "not found")
	}
	token, err := randomEdgeTicket()
	if err != nil {
		return nil, status.Error(codes.Unavailable, "unavailable")
	}
	now := s.now()
	expiresAt := now.Add(s.cfg.EdgeTicketTTL)
	if authorizationMS, parseErr := strconv.ParseInt(principal.AuthorizationExpiresAtMS, 10, 64); parseErr == nil {
		authorizationExpiry := time.UnixMilli(authorizationMS)
		if authorizationExpiry.Before(expiresAt) {
			expiresAt = authorizationExpiry
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cleanupLocked(now)
	controlPeer, controlStatus, ok := s.controlSnapshotLocked(principal.DeviceID, principal, now)
	if !ok {
		return nil, status.Error(codes.FailedPrecondition, "remote control unavailable")
	}
	statusExpiry := time.UnixMilli(controlStatus.GetValidUntilMs())
	if statusExpiry.Before(expiresAt) {
		expiresAt = statusExpiry
	}
	if !expiresAt.After(now) {
		return nil, status.Error(codes.FailedPrecondition, "remote control unavailable")
	}
	s.edgeTickets[hashToken(token)] = &edgeTicket{
		principal:           principal,
		expiresAt:           expiresAt,
		policyRevision:      controlStatus.GetLocalControlPolicyRevision(),
		hostGenerationID:    controlStatus.GetHostGenerationId(),
		resourceFingerprint: controlPeer.controlState.GetResourceFingerprint(),
		observationSequence: controlStatus.GetObservationSequence(),
		connectionEpoch:     controlPeer.epoch,
		desktopBindID:       controlPeer.bindID,
	}
	return &terminalcontrolv1.CreateMobileEdgeTicketResponse{
		EdgeTicket:  token,
		ExpiresAtMs: expiresAt.UnixMilli(),
	}, nil
}

func (s *Server) ConsumeMobileEdgeTicket(_ context.Context, request *terminalcontrolv1.ConsumeMobileEdgeTicketRequest) (*terminalcontrolv1.ConsumeMobileEdgeTicketResponse, error) {
	if request == nil || len(request.GetEdgeTicket()) < 32 {
		return nil, status.Error(codes.NotFound, "not found")
	}
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cleanupLocked(now)
	item := s.edgeTickets[hashToken(request.GetEdgeTicket())]
	if item == nil || item.consumed || !item.expiresAt.After(now) {
		return nil, status.Error(codes.NotFound, "not found")
	}
	controlPeer, controlStatus, ok := s.controlSnapshotLocked(item.principal.DeviceID, item.principal, now)
	if !ok ||
		controlStatus.GetLocalControlPolicyRevision() != item.policyRevision ||
		controlStatus.GetHostGenerationId() != item.hostGenerationID ||
		controlPeer.controlState.GetResourceFingerprint() != item.resourceFingerprint ||
		controlStatus.GetObservationSequence() < item.observationSequence ||
		controlPeer.epoch != item.connectionEpoch ||
		controlPeer.bindID != item.desktopBindID {
		delete(s.edgeTickets, hashToken(request.GetEdgeTicket()))
		return nil, status.Error(codes.FailedPrecondition, "remote control unavailable")
	}
	item.consumed = true
	authorizationExpiry, _ := strconv.ParseInt(item.principal.AuthorizationExpiresAtMS, 10, 64)
	return &terminalcontrolv1.ConsumeMobileEdgeTicketResponse{
		OwnerUserId:              item.principal.OwnerUserID,
		DeviceId:                 item.principal.DeviceID,
		OwnershipRevision:        item.principal.OwnershipRevision,
		AuthorizationExpiresAtMs: authorizationExpiry,
	}, nil
}

func (s *Server) Connect(stream grpc.BidiStreamingServer[terminalcontrolv1.RawTunnelFrame, terminalcontrolv1.RawTunnelFrame]) error {
	var connection *gatewayConnection
	defer func() {
		if connection != nil {
			s.removeGateway(connection)
		}
	}()
	for {
		frame, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if frame.GetGatewayInstanceId() == "" || frame.GetTunnelGeneration() == 0 ||
			frame.GetPeerId() == "" {
			return status.Error(codes.InvalidArgument, "invalid transport frame")
		}
		if connection == nil {
			connection = &gatewayConnection{
				id: frame.GetGatewayInstanceId(), generation: frame.GetTunnelGeneration(), stream: stream,
			}
			if !s.installGateway(connection) {
				return status.Error(codes.Aborted, "stale tunnel generation")
			}
		}
		if connection.id != frame.GetGatewayInstanceId() ||
			connection.generation != frame.GetTunnelGeneration() ||
			!s.isCurrentGateway(connection) {
			return status.Error(codes.Aborted, "stale tunnel generation")
		}
		switch frame.GetFrameKind() {
		case terminalcontrolv1.FrameKind_FRAME_KIND_OPEN:
			if err = s.openPeer(connection, frame); err != nil {
				return err
			}
		case terminalcontrolv1.FrameKind_FRAME_KIND_BYTES:
			if err = s.handlePeerBytes(connection, frame); err != nil {
				slog.Warn(
					"terminal-control peer frame rejected",
					"peer_kind", frame.GetPeerKind().String(),
					"code", status.Code(err).String(),
					"reason", status.Convert(err).Message(),
				)
				if peerFailureRequiresClose(err) {
					s.closePeer(peerKey(connection, frame.GetPeerId()))
					// Cleanup may have already removed this peer. The gateway still
					// needs a close notification so it stops accepting its frames.
					if closeErr := connection.send(&terminalcontrolv1.RawTunnelFrame{
						GatewayInstanceId: connection.id,
						TunnelGeneration:  connection.generation,
						PeerId:            frame.GetPeerId(),
						PeerKind:          frame.GetPeerKind(),
						FrameKind:         terminalcontrolv1.FrameKind_FRAME_KIND_CLOSE,
						CloseCode:         1008,
					}); closeErr != nil {
						return closeErr
					}
				}
			}
		case terminalcontrolv1.FrameKind_FRAME_KIND_CLOSE:
			s.closePeer(peerKey(connection, frame.GetPeerId()))
		default:
			return status.Error(codes.InvalidArgument, "invalid frame kind")
		}
	}
}

func peerFailureRequiresClose(err error) bool {
	var sendErr *tunnelSendError
	var routeErr *routeFrameError
	return !errors.As(err, &sendErr) && !errors.As(err, &routeErr)
}

func (s *Server) installGateway(connection *gatewayConnection) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	current := s.gateways[connection.id]
	if current != nil && current.generation >= connection.generation {
		return false
	}
	if current != nil {
		s.removeGatewayLocked(current)
	}
	s.gateways[connection.id] = connection
	return true
}

func (s *Server) isCurrentGateway(connection *gatewayConnection) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.gateways[connection.id] == connection
}

func (s *Server) removeGateway(connection *gatewayConnection) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.gateways[connection.id] == connection {
		delete(s.gateways, connection.id)
	}
	s.removeGatewayLocked(connection)
}

func (s *Server) removeGatewayLocked(connection *gatewayConnection) {
	for key, peer := range s.peers {
		if peer.gateway == connection {
			s.closePeerLocked(key)
		}
	}
}

func (s *Server) openPeer(connection *gatewayConnection, frame *terminalcontrolv1.RawTunnelFrame) error {
	if frame.GetPeerKind() != terminalcontrolv1.PeerKind_PEER_KIND_DESKTOP_BRIDGE &&
		frame.GetPeerKind() != terminalcontrolv1.PeerKind_PEER_KIND_MOBILE_WS {
		return status.Error(codes.InvalidArgument, "invalid peer kind")
	}
	now := s.now()
	peer := &peerState{
		key: peerKey(connection, frame.GetPeerId()), id: frame.GetPeerId(),
		kind: frame.GetPeerKind(), gateway: connection, lastSeen: now,
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cleanupLocked(now)
	if _, exists := s.peers[peer.key]; exists {
		return status.Error(codes.AlreadyExists, "peer exists")
	}
	if peer.kind == terminalcontrolv1.PeerKind_PEER_KIND_MOBILE_WS {
		edge := s.edgeTickets[hashToken(frame.GetEdgeTicket())]
		if edge == nil || !edge.consumed || !edge.expiresAt.After(now) {
			return status.Error(codes.NotFound, "edge ticket not found")
		}
		controlPeer, controlStatus, ok := s.controlSnapshotLocked(edge.principal.DeviceID, edge.principal, now)
		if !ok ||
			controlStatus.GetLocalControlPolicyRevision() != edge.policyRevision ||
			controlStatus.GetHostGenerationId() != edge.hostGenerationID ||
			controlPeer.controlState.GetResourceFingerprint() != edge.resourceFingerprint ||
			controlStatus.GetObservationSequence() < edge.observationSequence ||
			controlPeer.epoch != edge.connectionEpoch ||
			controlPeer.bindID != edge.desktopBindID {
			delete(s.edgeTickets, hashToken(frame.GetEdgeTicket()))
			return status.Error(codes.FailedPrecondition, "remote control unavailable")
		}
		peer.principal = edge.principal
		peer.deviceID = edge.principal.DeviceID
		peer.authorizedUntil = principalExpiry(edge.principal)
		delete(s.edgeTickets, hashToken(frame.GetEdgeTicket()))
	} else {
		peer.bindID = randomUUID()
	}
	s.peers[peer.key] = peer
	return nil
}

func (s *Server) handlePeerBytes(connection *gatewayConnection, frame *terminalcontrolv1.RawTunnelFrame) error {
	if len(frame.GetOpaqueBytes()) == 0 || len(frame.GetOpaqueBytes()) > s.cfg.MaxOpaqueFrameBytes {
		return status.Error(codes.ResourceExhausted, "opaque frame too large")
	}
	envelope := &terminalcontrolv1.RouteEnvelopeV1{}
	if proto.Unmarshal(frame.GetOpaqueBytes(), envelope) != nil || envelope.GetSchemaVersion() != 1 {
		return status.Error(codes.InvalidArgument, "invalid route envelope")
	}
	if len(envelope.ProtoReflect().GetUnknown()) != 0 {
		return status.Error(codes.InvalidArgument, "unknown route envelope fields")
	}
	key := peerKey(connection, frame.GetPeerId())
	s.mu.Lock()
	peer := s.peers[key]
	authenticatedDesktopBootstrap := peer == nil &&
		frame.GetPeerKind() == terminalcontrolv1.PeerKind_PEER_KIND_DESKTOP_BRIDGE &&
		envelope.GetKind() == terminalcontrolv1.RouteKind_ROUTE_KIND_ATTACH &&
		envelope.GetAnswerControlTicket() != "" &&
		frame.GetPeerSequence() > 0
	if authenticatedDesktopBootstrap {
		// OPEN is transport bookkeeping, not authorization. A tunnel/server
		// restart can leave a long-lived public desktop socket alive long enough
		// for its unauthenticated OPEN placeholder to expire before the Host sends
		// a fresh, ticket-authenticated ATTACH. Recreate only that desktop
		// placeholder here; attachDesktop still consumes and validates the ticket
		// before the peer can become authoritative.
		peer = &peerState{
			key:      key,
			id:       frame.GetPeerId(),
			kind:     terminalcontrolv1.PeerKind_PEER_KIND_DESKTOP_BRIDGE,
			gateway:  connection,
			lastSeen: s.now(),
			bindID:   randomUUID(),
		}
		s.peers[key] = peer
	}
	desktopReattach := peer != nil &&
		peer.kind == terminalcontrolv1.PeerKind_PEER_KIND_DESKTOP_BRIDGE &&
		peer.deviceID != "" &&
		envelope.GetKind() == terminalcontrolv1.RouteKind_ROUTE_KIND_ATTACH &&
		envelope.GetAnswerControlTicket() != "" &&
		frame.GetPeerSequence() > 0
	expired := peer != nil && !peer.authorizedUntil.IsZero() && !peer.authorizedUntil.After(s.now())
	canRenew := peer != nil &&
		peer.kind == terminalcontrolv1.PeerKind_PEER_KIND_DESKTOP_BRIDGE &&
		envelope.GetKind() == terminalcontrolv1.RouteKind_ROUTE_KIND_HEARTBEAT &&
		envelope.GetAnswerControlTicket() != ""
	if peer == nil ||
		(!desktopReattach && !authenticatedDesktopBootstrap && frame.GetPeerSequence() != peer.lastSequence+1) ||
		(expired && !canRenew && !desktopReattach) {
		s.mu.Unlock()
		return status.Error(codes.Aborted, "peer sequence mismatch")
	}
	peer.lastSequence = frame.GetPeerSequence()
	peer.lastSeen = s.now()
	kind := peer.kind
	s.mu.Unlock()

	if envelope.GetAuthoritativeControlStatus() != nil {
		return status.Error(codes.InvalidArgument, "authoritative status is server-owned")
	}
	if kind == terminalcontrolv1.PeerKind_PEER_KIND_DESKTOP_BRIDGE &&
		(envelope.GetKind() == terminalcontrolv1.RouteKind_ROUTE_KIND_ATTACH ||
			envelope.GetKind() == terminalcontrolv1.RouteKind_ROUTE_KIND_HEARTBEAT) {
		if len(envelope.GetOpaquePayload()) != 0 {
			return status.Error(codes.InvalidArgument, "invalid desktop control evidence")
		}
		if envelope.GetDesktopControlState() != nil &&
			validateDesktopControlState(envelope.GetDesktopControlState()) != nil {
			return status.Error(codes.InvalidArgument, "invalid desktop control evidence")
		}
	} else if envelope.GetDesktopControlState() != nil {
		return status.Error(codes.InvalidArgument, "desktop control evidence direction invalid")
	}

	if kind == terminalcontrolv1.PeerKind_PEER_KIND_DESKTOP_BRIDGE &&
		envelope.GetKind() == terminalcontrolv1.RouteKind_ROUTE_KIND_ATTACH {
		err := s.attachDesktop(peer, envelope)
		if err == nil {
			slog.Info(
				"terminal-control desktop attach accepted",
				"control_protocol", controlProtocolLabel(envelope),
			)
		}
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	peer = s.peers[key]
	if peer == nil || peer.deviceID == "" {
		return status.Error(codes.FailedPrecondition, "peer not attached")
	}
	if envelope.GetDeviceId() != "" && envelope.GetDeviceId() != peer.deviceID {
		return status.Error(codes.PermissionDenied, "device mismatch")
	}
	switch envelope.GetKind() {
	case terminalcontrolv1.RouteKind_ROUTE_KIND_ATTACH:
		if kind != terminalcontrolv1.PeerKind_PEER_KIND_MOBILE_WS {
			return status.Error(codes.PermissionDenied, "attach direction invalid")
		}
		return s.attachMobileLocked(peer, envelope)
	case terminalcontrolv1.RouteKind_ROUTE_KIND_HEARTBEAT:
		if kind != terminalcontrolv1.PeerKind_PEER_KIND_DESKTOP_BRIDGE {
			return status.Error(codes.PermissionDenied, "heartbeat direction invalid")
		}
		if err := s.validateDesktopHeartbeatLocked(key, peer, envelope); err != nil {
			return err
		}
		if envelope.GetAnswerControlTicket() != "" {
			s.mu.Unlock()
			err := s.renewDesktop(peer, envelope.GetAnswerControlTicket())
			s.mu.Lock()
			if err != nil {
				return err
			}
			peer = s.peers[key]
			if err := s.validateDesktopHeartbeatLocked(key, peer, envelope); err != nil {
				return err
			}
		}
		var controlStatus *terminalcontrolv1.AuthoritativeControlStatusV1
		if peer.controlProtocolVersion == 1 {
			var recordErr error
			controlStatus, recordErr = s.recordDesktopControlStateLocked(
				peer,
				envelope.GetDesktopControlState(),
			)
			if recordErr != nil {
				return recordErr
			}
		}
		ackEnvelope := &terminalcontrolv1.RouteEnvelopeV1{
			SchemaVersion:              1,
			Kind:                       terminalcontrolv1.RouteKind_ROUTE_KIND_ACK,
			RouteId:                    peer.controlRouteID,
			DeviceId:                   peer.deviceID,
			ConnectionEpoch:            peer.epoch,
			Sequence:                   envelope.GetSequence(),
			AuthoritativeControlStatus: controlStatus,
		}
		ackBytes, err := proto.Marshal(ackEnvelope)
		if err != nil {
			return err
		}
		if err := s.sendToPeerLocked(peer, ackBytes); err != nil {
			return err
		}
		if !peer.firstHeartbeatAccepted {
			peer.firstHeartbeatAccepted = true
			slog.Info(
				"terminal-control first desktop heartbeat accepted",
				"control_protocol", controlProtocolLabel(envelope),
			)
		}
		return nil
	case terminalcontrolv1.RouteKind_ROUTE_KIND_DATA:
		if envelope.GetRouteId() == "" {
			return status.Error(codes.InvalidArgument, "route id required")
		}
		route := s.routes[envelope.GetRouteId()]
		if route == nil || route.deviceID != peer.deviceID {
			return nonFatalRouteError(status.Error(codes.FailedPrecondition, "route not attached"))
		}
		if err := s.validateRouteControlLocked(route, key, kind, s.now()); err != nil {
			delete(s.routes, route.id)
			return nonFatalRouteError(err)
		}
		if kind == terminalcontrolv1.PeerKind_PEER_KIND_MOBILE_WS {
			if route.mobilePeerKey != key {
				return nonFatalRouteError(status.Error(codes.PermissionDenied, "route owner mismatch"))
			}
			return nonFatalRouteError(s.forwardRouteLocked(route.desktopPeerKey, route, envelope))
		}
		if route.desktopPeerKey != key {
			return nonFatalRouteError(status.Error(codes.PermissionDenied, "route desktop mismatch"))
		}
		return nonFatalRouteError(s.forwardRouteLocked(route.mobilePeerKey, route, envelope))
	case terminalcontrolv1.RouteKind_ROUTE_KIND_ACK:
		route := s.routes[envelope.GetRouteId()]
		if route == nil || route.desktopPeerKey != key {
			return nonFatalRouteError(status.Error(codes.PermissionDenied, "route owner mismatch"))
		}
		return nonFatalRouteError(s.forwardRouteLocked(route.mobilePeerKey, route, envelope))
	case terminalcontrolv1.RouteKind_ROUTE_KIND_CLOSE:
		route := s.routes[envelope.GetRouteId()]
		if route == nil || (route.mobilePeerKey != key && route.desktopPeerKey != key) {
			return nonFatalRouteError(status.Error(codes.PermissionDenied, "route owner mismatch"))
		}
		target := route.mobilePeerKey
		if target == key {
			target = route.desktopPeerKey
		}
		delete(s.routes, envelope.GetRouteId())
		return nonFatalRouteError(s.forwardRouteLocked(target, route, envelope))
	default:
		return status.Error(codes.InvalidArgument, "route kind invalid")
	}
}

func controlProtocolLabel(envelope *terminalcontrolv1.RouteEnvelopeV1) string {
	if envelope != nil && envelope.GetDesktopControlState() != nil {
		return "evidence-v1"
	}
	return "legacy-v1"
}

func (s *Server) attachMobileLocked(peer *peerState, envelope *terminalcontrolv1.RouteEnvelopeV1) error {
	if envelope.GetRouteId() == "" || envelope.GetDeviceId() != peer.deviceID ||
		envelope.GetMobileClientInstanceId() == "" || len(envelope.GetOpaquePayload()) == 0 {
		return status.Error(codes.InvalidArgument, "invalid mobile route attach")
	}
	desktopKey := s.desktop[peer.deviceID]
	desktop := s.peers[desktopKey]
	if desktop == nil || desktop.epoch == 0 {
		return status.Error(codes.Unavailable, "desktop offline")
	}
	_, controlStatus, ok := s.controlSnapshotLocked(peer.deviceID, peer.principal, s.now())
	if !ok {
		return status.Error(codes.FailedPrecondition, "remote control unavailable")
	}
	if existing := s.routes[envelope.GetRouteId()]; existing != nil {
		if existing.mobilePeerKey != peer.key {
			return status.Error(codes.AlreadyExists, "route exists")
		}
		return nil
	}
	expiry := peer.authorizedUntil
	if desktop.authorizedUntil.Before(expiry) {
		expiry = desktop.authorizedUntil
	}
	route := &routeState{
		id:                  envelope.GetRouteId(),
		connectionID:        randomUUID(),
		deviceID:            peer.deviceID,
		mobilePeerKey:       peer.key,
		desktopPeerKey:      desktop.key,
		mobileClientID:      envelope.GetMobileClientInstanceId(),
		ownershipRevision:   peer.principal.OwnershipRevision,
		credentialVersion:   peer.principal.CredentialVersion,
		authorizedUntil:     expiry,
		authorization:       "read_write",
		connectionEpoch:     desktop.epoch,
		desktopBindID:       desktop.bindID,
		policyRevision:      controlStatus.GetLocalControlPolicyRevision(),
		hostGenerationID:    controlStatus.GetHostGenerationId(),
		resourceFingerprint: desktop.controlState.GetResourceFingerprint(),
		observationSequence: controlStatus.GetObservationSequence(),
	}
	if err := s.forwardRouteLocked(desktop.key, route, envelope); err != nil {
		return err
	}
	ack := &terminalcontrolv1.RouteEnvelopeV1{
		SchemaVersion: 1,
		Kind:          terminalcontrolv1.RouteKind_ROUTE_KIND_ACK,
		RouteId:       route.id,
		DeviceId:      route.deviceID,
		Sequence:      envelope.GetSequence(),
	}
	raw, err := s.trustedRouteBytes(route, ack)
	if err != nil {
		return err
	}
	if err := s.sendToPeerLocked(peer, raw); err != nil {
		// The new client never received a usable route. Keep the previous owner
		// authoritative and ask the desktop to discard only this failed attempt.
		closeDesktop := &terminalcontrolv1.RouteEnvelopeV1{
			SchemaVersion: 1,
			Kind:          terminalcontrolv1.RouteKind_ROUTE_KIND_CLOSE,
			RouteId:       route.id,
			DeviceId:      route.deviceID,
		}
		_ = s.forwardRouteLocked(route.desktopPeerKey, route, closeDesktop)
		return err
	}
	// A desktop has exactly one controlling mobile client. Installing the new
	// route and retiring every previous route happens while the server mutex is
	// held, so two concurrent ATTACH requests cannot both remain authoritative.
	// A reconnect from the same mobile instance is silent; a different mobile
	// receives an explicit terminal_connection_superseded close before its route
	// is removed. The desktop also receives CLOSE so it can release old E2E state.
	s.supersedeMobileRoutesLocked(route)
	s.routes[route.id] = route
	return nil
}

func (s *Server) supersedeMobileRoutesLocked(replacement *routeState) {
	for routeID, existing := range s.routes {
		if routeID == replacement.id || existing.deviceID != replacement.deviceID {
			continue
		}
		delete(s.routes, routeID)

		closeDesktop := &terminalcontrolv1.RouteEnvelopeV1{
			SchemaVersion: 1,
			Kind:          terminalcontrolv1.RouteKind_ROUTE_KIND_CLOSE,
			RouteId:       existing.id,
			DeviceId:      existing.deviceID,
		}
		_ = s.forwardRouteLocked(existing.desktopPeerKey, existing, closeDesktop)

		if existing.mobileClientID == replacement.mobileClientID {
			continue
		}
		closeMobile := &terminalcontrolv1.RouteEnvelopeV1{
			SchemaVersion: 1,
			Kind:          terminalcontrolv1.RouteKind_ROUTE_KIND_CLOSE,
			RouteId:       existing.id,
			DeviceId:      existing.deviceID,
			OpaquePayload: []byte(mobileRouteSupersededPayloadV1),
		}
		_ = s.forwardRouteLocked(existing.mobilePeerKey, existing, closeMobile)
	}
}

func (s *Server) renewDesktop(peer *peerState, ticket string) error {
	principal, err := s.answer.ConsumeTicket(context.Background(), ticket)
	if err != nil || principal == nil ||
		principal.ClientRole != "desktop" ||
		principal.DeviceID != peer.deviceID {
		return status.Error(codes.NotFound, "ticket not found")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	current := s.peers[peer.key]
	if current == nil || current.deviceID != principal.DeviceID {
		return status.Error(codes.Aborted, "peer changed")
	}
	if !s.principalMeetsRevokeFenceLocked(principal) {
		return status.Error(codes.NotFound, "ticket not found")
	}
	newExpiry := principalExpiry(principal)
	if !newExpiry.After(s.now()) {
		return status.Error(codes.NotFound, "ticket not found")
	}
	if current.principal == nil ||
		current.principal.OwnerUserID != principal.OwnerUserID ||
		current.principal.OwnershipRevision != principal.OwnershipRevision ||
		current.principal.CredentialVersion != principal.CredentialVersion {
		s.closeDeviceRoutesLocked(current.deviceID)
		for tokenHash, ticket := range s.edgeTickets {
			if ticket.principal != nil && ticket.principal.DeviceID == current.deviceID {
				delete(s.edgeTickets, tokenHash)
			}
		}
	}
	current.principal = principal
	current.authorizedUntil = newExpiry
	current.lastSeen = s.now()
	return nil
}

func (s *Server) validateDesktopHeartbeatLocked(
	key string,
	peer *peerState,
	envelope *terminalcontrolv1.RouteEnvelopeV1,
) error {
	if peer == nil || peer.principal == nil ||
		peer.principal.ClientRole != "desktop" || peer.deviceID == "" {
		return status.Error(codes.FailedPrecondition, "desktop peer not authenticated")
	}
	if s.desktop[peer.deviceID] != key ||
		peer.controlRouteID == "" ||
		envelope.GetRouteId() != peer.controlRouteID {
		return status.Error(codes.PermissionDenied, "heartbeat owner mismatch")
	}
	if peer.epoch == 0 ||
		s.deviceEpoch[peer.deviceID] != peer.epoch ||
		envelope.GetConnectionEpoch() != peer.epoch {
		return status.Error(codes.Aborted, "heartbeat connection epoch mismatch")
	}
	if envelope.GetDeviceId() != peer.deviceID {
		return status.Error(codes.PermissionDenied, "device mismatch")
	}
	if envelope.GetSequence() == 0 {
		return status.Error(codes.InvalidArgument, "heartbeat sequence required")
	}
	if peer.controlProtocolVersion == 1 {
		if envelope.GetDesktopControlState() == nil ||
			peer.controlState == nil {
			return status.Error(codes.InvalidArgument, "desktop control evidence required")
		}
		if envelope.GetDesktopControlState().GetControlStateSequence() <=
			peer.controlState.GetControlStateSequence() {
			return status.Error(codes.Aborted, "desktop control evidence sequence mismatch")
		}
	} else if envelope.GetDesktopControlState() != nil {
		return status.Error(codes.InvalidArgument, "legacy desktop control protocol changed")
	}
	return nil
}

func validateDesktopControlState(state *terminalcontrolv1.DesktopControlStateV1) error {
	_, validPolicyRevision := parsePositiveRevision(state.GetLocalControlPolicyRevision())
	if state == nil ||
		state.GetSchemaVersion() != 1 ||
		len(state.ProtoReflect().GetUnknown()) != 0 ||
		!validPolicyRevision ||
		state.GetControlStateSequence() == 0 ||
		!hostGenerationPattern.MatchString(state.GetHostGenerationId()) ||
		!resourceFingerprintPattern.MatchString(state.GetResourceFingerprint()) {
		return errors.New("desktop control evidence invalid")
	}
	return nil
}

func parsePositiveRevision(value string) (uint64, bool) {
	if !localPolicyRevisionPattern.MatchString(value) {
		return 0, false
	}
	revision, err := strconv.ParseUint(value, 10, 64)
	return revision, err == nil && revision > 0
}

func revisionPrecedes(value string, fence uint64) bool {
	revision, ok := parsePositiveRevision(value)
	return ok && revision < fence
}

func (s *Server) principalMeetsRevokeFenceLocked(principal *Principal) bool {
	if principal == nil || principal.OwnerUserID == "" || principal.DeviceID == "" {
		return false
	}
	revision, ok := parsePositiveRevision(principal.OwnershipRevision)
	if !ok {
		return false
	}
	return revision >= s.revokeFence[revokeFenceKey{
		ownerUserID: principal.OwnerUserID,
		deviceID:    principal.DeviceID,
	}]
}

func (s *Server) recordDesktopControlStateLocked(
	peer *peerState,
	state *terminalcontrolv1.DesktopControlStateV1,
) (*terminalcontrolv1.AuthoritativeControlStatusV1, error) {
	if peer == nil || validateDesktopControlState(state) != nil {
		return nil, status.Error(codes.InvalidArgument, "invalid desktop control evidence")
	}
	peer.controlProtocolVersion = 1
	previous := peer.controlState
	if previous != nil && state.GetControlStateSequence() <= previous.GetControlStateSequence() {
		return nil, status.Error(codes.Aborted, "desktop control evidence sequence mismatch")
	}
	identityChanged := previous != nil &&
		(previous.GetLocalControlPolicyRevision() != state.GetLocalControlPolicyRevision() ||
			previous.GetHostGenerationId() != state.GetHostGenerationId() ||
			previous.GetResourceFingerprint() != state.GetResourceFingerprint())
	if identityChanged {
		s.closeDeviceRoutesLocked(peer.deviceID)
		s.invalidateDeviceEdgeTicketsLocked(
			peer.deviceID,
			state.GetLocalControlPolicyRevision(),
			state.GetHostGenerationId(),
			state.GetResourceFingerprint(),
		)
	}
	if s.deviceObservation[peer.deviceID] == math.MaxUint64 {
		return nil, status.Error(codes.ResourceExhausted, "control observation sequence exhausted")
	}
	s.deviceObservation[peer.deviceID]++
	now := s.now()
	if peer.lastSeen.After(now) {
		now = peer.lastSeen
	}
	observationTTL := s.cfg.PresenceTTL
	if observationTTL > maxControlObservationTTL {
		observationTTL = maxControlObservationTTL
	}
	validUntil := now.Add(observationTTL)
	if peer.authorizedUntil.Before(validUntil) {
		validUntil = peer.authorizedUntil
	}
	peer.controlState = proto.Clone(state).(*terminalcontrolv1.DesktopControlStateV1)
	controlStatus := &terminalcontrolv1.AuthoritativeControlStatusV1{
		SchemaVersion:              1,
		BridgeOnline:               true,
		ControlChannelOnline:       true,
		AcceptsMobileControl:       state.GetAcceptsMobileControl(),
		HostReady:                  state.GetHostReady(),
		RuntimeReady:               state.GetRuntimeReady(),
		LastSeenAtMs:               peer.lastSeen.UnixMilli(),
		LocalControlPolicyRevision: state.GetLocalControlPolicyRevision(),
		ControlStateSequence:       state.GetControlStateSequence(),
		ObservationSequence:        s.deviceObservation[peer.deviceID],
		ObservedAtMs:               now.UnixMilli(),
		ValidUntilMs:               validUntil.UnixMilli(),
		HostGenerationId:           state.GetHostGenerationId(),
	}
	peer.controlStatus = controlStatus
	controlStatus.RemotelyControllable = s.isPeerRemotelyControllableLocked(peer, now)
	if !controlStatus.GetRemotelyControllable() {
		s.closeDeviceRoutesLocked(peer.deviceID)
		s.deleteDeviceEdgeTicketsLocked(peer.deviceID)
	}
	return proto.Clone(controlStatus).(*terminalcontrolv1.AuthoritativeControlStatusV1), nil
}

func (s *Server) authoritativeControlStatusLocked(
	peer *peerState,
	now time.Time,
) *terminalcontrolv1.AuthoritativeControlStatusV1 {
	snapshot := &terminalcontrolv1.AuthoritativeControlStatusV1{SchemaVersion: 1}
	if peer == nil {
		return snapshot
	}
	if peer.controlStatus != nil {
		snapshot = proto.Clone(peer.controlStatus).(*terminalcontrolv1.AuthoritativeControlStatusV1)
	}
	current := peer.deviceID != "" &&
		s.desktop[peer.deviceID] == peer.key &&
		s.peers[peer.key] == peer
	snapshot.BridgeOnline = current
	snapshot.ControlChannelOnline = current && peer.controlRouteID != ""
	if !peer.lastSeen.IsZero() {
		snapshot.LastSeenAtMs = peer.lastSeen.UnixMilli()
	}
	snapshot.RemotelyControllable = s.isPeerRemotelyControllableLocked(peer, now)
	return snapshot
}

func (s *Server) isPeerRemotelyControllableLocked(peer *peerState, now time.Time) bool {
	if !s.cfg.RemoteControlEnabled ||
		peer == nil ||
		peer.kind != terminalcontrolv1.PeerKind_PEER_KIND_DESKTOP_BRIDGE ||
		peer.controlProtocolVersion != 1 ||
		peer.principal == nil ||
		peer.principal.ClientRole != "desktop" ||
		peer.principal.OwnerUserID == "" ||
		!s.principalMeetsRevokeFenceLocked(peer.principal) ||
		peer.principal.CredentialVersion == "" ||
		peer.deviceID == "" ||
		s.desktop[peer.deviceID] != peer.key ||
		s.peers[peer.key] != peer ||
		peer.epoch == 0 ||
		s.deviceEpoch[peer.deviceID] != peer.epoch ||
		peer.controlRouteID == "" ||
		peer.bindID == "" ||
		!peer.authorizedUntil.After(now) ||
		peer.lastSeen.IsZero() ||
		!peer.lastSeen.Add(s.cfg.PresenceTTL).After(now) ||
		peer.controlState == nil ||
		peer.controlStatus == nil ||
		peer.controlStatus.GetValidUntilMs() <= now.UnixMilli() {
		return false
	}
	state := peer.controlState
	return state.GetAcceptsMobileControl() &&
		state.GetHostReady() &&
		state.GetRuntimeReady() &&
		state.GetAuditReady()
}

func (s *Server) controlSnapshotLocked(
	deviceID string,
	principal *Principal,
	now time.Time,
) (*peerState, *terminalcontrolv1.AuthoritativeControlStatusV1, bool) {
	peer := s.peers[s.desktop[deviceID]]
	if peer == nil || principal == nil || peer.principal == nil ||
		principal.ClientRole != "mobile" ||
		principal.DeviceID != deviceID ||
		principal.OwnerUserID == "" ||
		!s.principalMeetsRevokeFenceLocked(principal) ||
		!s.principalMeetsRevokeFenceLocked(peer.principal) ||
		principal.CredentialVersion == "" ||
		!principalExpiry(principal).After(now) ||
		peer.principal.OwnerUserID != principal.OwnerUserID ||
		peer.principal.OwnershipRevision != principal.OwnershipRevision ||
		peer.principal.CredentialVersion != principal.CredentialVersion {
		return nil, nil, false
	}
	controlStatus := s.authoritativeControlStatusLocked(peer, now)
	if !controlStatus.GetRemotelyControllable() {
		return peer, controlStatus, false
	}
	return peer, controlStatus, true
}

func (s *Server) validateRouteControlLocked(
	route *routeState,
	sourceKey string,
	sourceKind terminalcontrolv1.PeerKind,
	now time.Time,
) error {
	if route == nil || !route.authorizedUntil.After(now) {
		return status.Error(codes.FailedPrecondition, "route authorization expired")
	}
	mobile := s.peers[route.mobilePeerKey]
	desktop := s.peers[route.desktopPeerKey]
	if mobile == nil || desktop == nil ||
		!s.principalMeetsRevokeFenceLocked(mobile.principal) ||
		!s.principalMeetsRevokeFenceLocked(desktop.principal) ||
		!mobile.authorizedUntil.After(now) ||
		!desktop.authorizedUntil.After(now) ||
		!desktop.lastSeen.Add(s.cfg.PresenceTTL).After(now) {
		return status.Error(codes.FailedPrecondition, "route peer authorization expired")
	}
	if (sourceKind == terminalcontrolv1.PeerKind_PEER_KIND_MOBILE_WS &&
		sourceKey != route.mobilePeerKey) ||
		(sourceKind == terminalcontrolv1.PeerKind_PEER_KIND_DESKTOP_BRIDGE &&
			sourceKey != route.desktopPeerKey) {
		return status.Error(codes.PermissionDenied, "route owner mismatch")
	}
	controlStatus := s.authoritativeControlStatusLocked(desktop, now)
	if !controlStatus.GetRemotelyControllable() ||
		controlStatus.GetValidUntilMs() <= now.UnixMilli() ||
		controlStatus.GetLocalControlPolicyRevision() != route.policyRevision ||
		controlStatus.GetHostGenerationId() != route.hostGenerationID ||
		desktop.controlState.GetResourceFingerprint() != route.resourceFingerprint ||
		controlStatus.GetObservationSequence() < route.observationSequence ||
		desktop.epoch != route.connectionEpoch ||
		desktop.bindID != route.desktopBindID ||
		s.desktop[route.deviceID] != desktop.key {
		return status.Error(codes.FailedPrecondition, "route control state changed")
	}
	if mobile.principal == nil ||
		mobile.principal.OwnershipRevision != route.ownershipRevision ||
		mobile.principal.CredentialVersion != route.credentialVersion {
		return status.Error(codes.PermissionDenied, "route authorization changed")
	}
	return nil
}

func (s *Server) closeDeviceRoutesLocked(deviceID string) {
	for routeID, route := range s.routes {
		if route.deviceID == deviceID {
			delete(s.routes, routeID)
		}
	}
}

func (s *Server) invalidateDeviceEdgeTicketsLocked(
	deviceID string,
	policyRevision string,
	hostGenerationID string,
	resourceFingerprint string,
) {
	for tokenHash, ticket := range s.edgeTickets {
		if ticket.principal != nil &&
			ticket.principal.DeviceID == deviceID &&
			(ticket.policyRevision != policyRevision ||
				ticket.hostGenerationID != hostGenerationID ||
				ticket.resourceFingerprint != resourceFingerprint) {
			delete(s.edgeTickets, tokenHash)
		}
	}
}

func (s *Server) deleteDeviceEdgeTicketsLocked(deviceID string) {
	for tokenHash, ticket := range s.edgeTickets {
		if ticket.principal != nil && ticket.principal.DeviceID == deviceID {
			delete(s.edgeTickets, tokenHash)
		}
	}
}

func (s *Server) attachDesktop(peer *peerState, envelope *terminalcontrolv1.RouteEnvelopeV1) error {
	if envelope.GetAnswerControlTicket() == "" ||
		envelope.GetRouteId() == "" ||
		envelope.GetSequence() == 0 {
		return status.Error(codes.NotFound, "ticket not found")
	}
	principal, err := s.answer.ConsumeTicket(context.Background(), envelope.GetAnswerControlTicket())
	if err != nil || principal == nil || principal.ClientRole != "desktop" ||
		(envelope.GetDeviceId() != "" && envelope.GetDeviceId() != principal.DeviceID) {
		return status.Error(codes.NotFound, "ticket not found")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.installDesktopPrincipalLocked(peer, envelope, principal)
}

func (s *Server) installDesktopPrincipalLocked(
	peer *peerState,
	envelope *terminalcontrolv1.RouteEnvelopeV1,
	principal *Principal,
) error {
	if peer == nil || envelope == nil ||
		envelope.GetRouteId() == "" ||
		envelope.GetSequence() == 0 {
		return status.Error(codes.InvalidArgument, "invalid desktop attach")
	}
	current := s.peers[peer.key]
	if current == nil || current != peer {
		return status.Error(codes.Aborted, "peer changed")
	}
	if principal == nil ||
		principal.ClientRole != "desktop" ||
		(envelope.GetDeviceId() != "" && envelope.GetDeviceId() != principal.DeviceID) ||
		!s.principalMeetsRevokeFenceLocked(principal) {
		return status.Error(codes.NotFound, "ticket not found")
	}
	authorizedUntil := principalExpiry(principal)
	if !authorizedUntil.After(s.now()) {
		return status.Error(codes.NotFound, "ticket not found")
	}
	if envelope.GetDesktopControlState() != nil &&
		validateDesktopControlState(envelope.GetDesktopControlState()) != nil {
		return status.Error(codes.InvalidArgument, "invalid desktop control evidence")
	}
	if current.deviceID != "" {
		oldDeviceID := current.deviceID
		if s.desktop[oldDeviceID] == current.key {
			delete(s.desktop, oldDeviceID)
		}
		s.closeDeviceRoutesLocked(oldDeviceID)
		s.deleteDeviceEdgeTicketsLocked(oldDeviceID)
		current.principal = nil
		current.deviceID = ""
		current.controlRouteID = ""
		current.epoch = 0
		current.authorizedUntil = time.Time{}
		current.bindID = randomUUID()
		current.controlProtocolVersion = 0
		current.controlState = nil
		current.controlStatus = nil
	}
	if oldKey := s.desktop[principal.DeviceID]; oldKey != "" && oldKey != peer.key {
		s.closePeerLocked(oldKey)
	}
	s.deviceEpoch[principal.DeviceID]++
	current.principal = principal
	current.deviceID = principal.DeviceID
	current.controlRouteID = envelope.GetRouteId()
	current.authorizedUntil = authorizedUntil
	current.epoch = s.deviceEpoch[principal.DeviceID]
	current.firstHeartbeatAccepted = false
	if envelope.GetDesktopControlState() != nil {
		current.controlProtocolVersion = 1
	}
	s.desktop[principal.DeviceID] = current.key
	var controlStatus *terminalcontrolv1.AuthoritativeControlStatusV1
	if current.controlProtocolVersion == 1 {
		var controlErr error
		controlStatus, controlErr = s.recordDesktopControlStateLocked(
			current,
			envelope.GetDesktopControlState(),
		)
		if controlErr != nil {
			s.closePeerLocked(current.key)
			return controlErr
		}
	}
	ackBytes, marshalErr := proto.Marshal(&terminalcontrolv1.RouteEnvelopeV1{
		SchemaVersion:              1,
		Kind:                       terminalcontrolv1.RouteKind_ROUTE_KIND_ACK,
		RouteId:                    envelope.GetRouteId(),
		DeviceId:                   principal.DeviceID,
		ConnectionEpoch:            current.epoch,
		Sequence:                   envelope.GetSequence(),
		AuthoritativeControlStatus: controlStatus,
	})
	if marshalErr != nil {
		return marshalErr
	}
	return s.sendToPeerLocked(current, ackBytes)
}

func (s *Server) forwardRouteLocked(targetKey string, route *routeState, envelope *terminalcontrolv1.RouteEnvelopeV1) error {
	raw, err := s.trustedRouteBytes(route, envelope)
	if err != nil {
		return err
	}
	return s.forwardLocked(targetKey, raw)
}

func (s *Server) trustedRouteBytes(route *routeState, source *terminalcontrolv1.RouteEnvelopeV1) ([]byte, error) {
	return proto.Marshal(&terminalcontrolv1.RouteEnvelopeV1{
		SchemaVersion:            1,
		Kind:                     source.GetKind(),
		RouteId:                  route.id,
		DeviceId:                 route.deviceID,
		ConnectionEpoch:          route.connectionEpoch,
		Sequence:                 source.GetSequence(),
		OpaquePayload:            append([]byte(nil), source.GetOpaquePayload()...),
		OwnershipRevision:        route.ownershipRevision,
		CredentialVersion:        route.credentialVersion,
		AuthorizationExpiresAtMs: route.authorizedUntil.UnixMilli(),
		MobileClientInstanceId:   route.mobileClientID,
		RouteConnectionId:        route.connectionID,
		AuthorizationProfile:     route.authorization,
		DesktopBindId:            route.desktopBindID,
	})
}

func (s *Server) forwardLocked(targetKey string, raw []byte) error {
	if targetKey == "" {
		return status.Error(codes.Unavailable, "route target offline")
	}
	target := s.peers[targetKey]
	if target == nil {
		return status.Error(codes.Unavailable, "route target offline")
	}
	return s.sendToPeerLocked(target, raw)
}

func (s *Server) sendToPeerLocked(peer *peerState, raw []byte) error {
	peer.outSequence++
	if err := peer.gateway.send(&terminalcontrolv1.RawTunnelFrame{
		GatewayInstanceId: peer.gateway.id,
		TunnelGeneration:  peer.gateway.generation,
		PeerId:            peer.id,
		PeerKind:          peer.kind,
		PeerSequence:      peer.outSequence,
		ConnectionEpoch:   peer.epoch,
		FrameKind:         terminalcontrolv1.FrameKind_FRAME_KIND_BYTES,
		OpaqueBytes:       append([]byte(nil), raw...),
	}); err != nil {
		return &tunnelSendError{err: err}
	}
	return nil
}

func (s *Server) closePeer(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closePeerLocked(key)
}

func (s *Server) closePeerLocked(key string) {
	peer := s.peers[key]
	if peer == nil {
		return
	}
	delete(s.peers, key)
	if peer.deviceID != "" && s.desktop[peer.deviceID] == key {
		delete(s.desktop, peer.deviceID)
	}
	for routeID, route := range s.routes {
		if route.mobilePeerKey == key || route.desktopPeerKey == key {
			delete(s.routes, routeID)
		}
	}
}

func randomUUID() string {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return ""
	}
	raw[6] = (raw[6] & 0x0f) | 0x40
	raw[8] = (raw[8] & 0x3f) | 0x80
	encoded := hex.EncodeToString(raw)
	return encoded[:8] + "-" + encoded[8:12] + "-" + encoded[12:16] + "-" +
		encoded[16:20] + "-" + encoded[20:]
}

func (s *Server) cleanupLocked(now time.Time) {
	for hash, ticket := range s.edgeTickets {
		if !ticket.expiresAt.After(now) {
			delete(s.edgeTickets, hash)
		}
	}
	for key, peer := range s.peers {
		if (!peer.authorizedUntil.IsZero() && !peer.authorizedUntil.After(now)) ||
			(peer.kind == terminalcontrolv1.PeerKind_PEER_KIND_DESKTOP_BRIDGE &&
				now.Sub(peer.lastSeen) > s.cfg.PresenceTTL) {
			s.closePeerLocked(key)
		}
	}
	for deviceID, key := range s.desktop {
		if peer := s.peers[key]; peer == nil ||
			!s.isPeerRemotelyControllableLocked(peer, now) {
			s.closeDeviceRoutesLocked(deviceID)
			s.deleteDeviceEdgeTicketsLocked(deviceID)
		}
	}
}

func principalExpiry(principal *Principal) time.Time {
	if principal == nil {
		return time.Time{}
	}
	value, err := strconv.ParseInt(principal.AuthorizationExpiresAtMS, 10, 64)
	if err != nil || value <= 0 {
		return time.Time{}
	}
	return time.UnixMilli(value)
}

func peerKey(connection *gatewayConnection, peerID string) string {
	return connection.id + ":" + strconv.FormatUint(connection.generation, 10) + ":" + peerID
}

func randomEdgeTicket() (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

func hashToken(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}
