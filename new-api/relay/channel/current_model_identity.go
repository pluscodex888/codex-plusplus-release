package channel

import (
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"io"
)

// Keep this boundary compatible with existing callers without consuming the
// body. Model identity belongs to caller instructions, not gateway-generated
// system/user messages. Routing and authentication are handled independently.
func withCurrentModelIdentity(_ *relaycommon.RelayInfo, body io.Reader, _ ...bool) (io.Reader, error) {
	return body, nil
}
