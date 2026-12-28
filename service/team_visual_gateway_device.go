package service

import (
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/dto"
)

// This order is the shared 27-line transcript, not map iteration order.
var teamVisualGatewayDeviceHeaders = [...]string{
	"Device-Profile", "Device-Id", "Device-Auth-Version", "Device-Ownership-Revision", "Device-Credential-Version", "Device-Public-Key-Sha256", "Terminal-Gateway-Id", "Terminal-Tunnel-Generation", "Desktop-Bind-Id", "Desktop-Connection-Epoch", "Authorization-Expires-At-Ms", "Device-Observed-At-Ms", "Device-Valid-Until-Ms",
}

func teamVisualGatewayParseDevice(fields map[string]string, timestamp int64, now time.Time) (dto.TeamVisualGatewayDeviceBinding, error) {
	invalid := func() (dto.TeamVisualGatewayDeviceBinding, error) {
		return dto.TeamVisualGatewayDeviceBinding{}, teamVisualGatewayRequired()
	}
	if fields["Device-Profile"] != dto.TeamVisualGatewayDeviceProfile {
		return invalid()
	}
	for _, name := range []string{"Device-Id", "Terminal-Gateway-Id", "Desktop-Bind-Id"} {
		if !teamVisualGatewayIdentifier(fields[name], 1, 128, false) {
			return invalid()
		}
	}
	for _, name := range []string{"Device-Auth-Version", "Device-Ownership-Revision", "Device-Credential-Version", "Terminal-Tunnel-Generation", "Desktop-Connection-Epoch"} {
		value, err := strconv.ParseUint(fields[name], 10, 64)
		if err != nil || value == 0 || strconv.FormatUint(value, 10) != fields[name] {
			return invalid()
		}
	}
	digest := fields["Device-Public-Key-Sha256"]
	if len(digest) != 64 {
		return invalid()
	}
	for _, c := range digest {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return invalid()
		}
	}
	times := [3]int64{}
	for index, name := range []string{"Authorization-Expires-At-Ms", "Device-Observed-At-Ms", "Device-Valid-Until-Ms"} {
		value, err := strconv.ParseInt(fields[name], 10, 64)
		if err != nil || value <= 0 || strconv.FormatInt(value, 10) != fields[name] {
			return invalid()
		}
		times[index] = value
	}
	device := dto.TeamVisualGatewayDeviceBinding{Profile: fields["Device-Profile"], DeviceID: fields["Device-Id"], AuthVersion: fields["Device-Auth-Version"], OwnershipRevision: fields["Device-Ownership-Revision"], CredentialVersion: fields["Device-Credential-Version"], PublicKeySHA256: digest, TerminalGatewayID: fields["Terminal-Gateway-Id"], TunnelGeneration: fields["Terminal-Tunnel-Generation"], DesktopBindID: fields["Desktop-Bind-Id"], ConnectionEpoch: fields["Desktop-Connection-Epoch"], AuthorizationExpiresAtMS: times[0], ObservedAtMS: times[1], ValidUntilMS: times[2]}
	if !teamVisualGatewayDeviceFresh(device, timestamp, now) {
		return invalid()
	}
	return device, nil
}

func teamVisualGatewayDeviceFresh(device dto.TeamVisualGatewayDeviceBinding, timestamp int64, now time.Time) bool {
	observed := time.UnixMilli(device.ObservedAtMS)
	return device.ValidUntilMS > device.ObservedAtMS && device.AuthorizationExpiresAtMS >= device.ValidUntilMS && time.UnixMilli(device.ValidUntilMS).After(now) && observed.Sub(time.Unix(timestamp, 0)).Abs() <= 60*time.Second && observed.Sub(now).Abs() <= 60*time.Second
}
