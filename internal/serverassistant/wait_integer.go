package serverassistant

import "github.com/router-for-me/CLIProxyAPI/v7/internal/waitcompat"

// projectAssistantWaitRequest derives the raw delivery view immediately before
// mirrorContext, after existing authenticated history preparation, as called
// by OpenReplyWithOptions. The ordinary executor payload is a different view:
// do not use its projection receipt for this raw envelope or update Envelope.raw.
// No assistant turn, dispatch fence, input history or response is changed here.
func projectAssistantWaitRequest(readable []byte, negotiated *waitcompat.Negotiation) ([]byte, waitcompat.RequestReceipt) {
	return waitcompat.ProjectAssistantRequest(readable, negotiated)
}
