package dto

const (
	TeamVisualGatewayVersion       = "team-visual-gateway/v1"
	TeamVisualGatewayDeviceVersion = "team-visual-gateway/v2"
	TeamVisualGatewayDeviceProfile = "desktop-principal/v1"
	TeamVisualGatewayHeaderPrefix  = "X-AiOpenTool-Visual-Gateway-"
	// Matches the existing strict visual decision input budget. This limit
	// belongs only to new source-gated writes, never existing context traffic.
	TeamVisualGatewayBodyLimit = 32 * 1024
)

// TeamVisualGatewaySource records server-authenticated transport provenance.
// It is not a registered-device proof, display receipt, human approval or grant.
// There is intentionally no client JSON decoder or approval Boolean.
type TeamVisualGatewaySource struct {
	Version            string
	KeyID              string
	UserID             int
	AnswerUserID       string
	BridgeSessionID    string
	BridgeConnectionID string
	FrameRequestID     string
	FrameMethod        uint32
	FrameSequence      uint64
	BodySHA256         string
	VerifiedAt         int64
}

// TeamVisualGatewayDeviceBinding is gateway-attested current device authority.
// Versions stay canonical decimal strings to preserve uint64 precision across
// later protocol projections. The digest is not itself a device signature.
type TeamVisualGatewayDeviceBinding struct {
	Profile                  string
	DeviceID                 string
	AuthVersion              string
	OwnershipRevision        string
	CredentialVersion        string
	PublicKeySHA256          string
	TerminalGatewayID        string
	TunnelGeneration         string
	DesktopBindID            string
	ConnectionEpoch          string
	AuthorizationExpiresAtMS int64
	ObservedAtMS             int64
	ValidUntilMS             int64
}

// TeamVisualGatewayDeviceSource does not prove display, a human user event,
// approval, or execution authority. Those require independent business gates.
type TeamVisualGatewayDeviceSource struct {
	Gateway TeamVisualGatewaySource
	Device  TeamVisualGatewayDeviceBinding
}
