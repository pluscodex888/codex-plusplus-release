package dto

const (
	TeamCommandGatewayVersion      = "team-command-gateway/v1"
	TeamCommandGatewayHeaderPrefix = "X-AiOpenTool-Command-Gateway-"
	TeamCommandGatewayBodyLimit    = 4 * 1024 * 1024
)

// TeamCommandGatewaySource is authenticated command transport provenance.
// The nested visual types are value objects only: neither visual verification
// nor this source grants runtime registration, capability or execution rights.
type TeamCommandGatewaySource struct {
	Gateway TeamVisualGatewaySource
	Device  TeamVisualGatewayDeviceBinding
}
