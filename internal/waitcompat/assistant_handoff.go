package waitcompat

import "github.com/router-for-me/CLIProxyAPI/v7/internal/clientcompat"

// AssistantRequestControl belongs to the service-authenticated outer envelope.
// It opts into request-schema observation only, never execution or response repair.
type AssistantRequestControl struct {
	Version int `json:"version"`
}

// AssistantRequestControlFor checks the final mirrored context against the
// complete plan from this negotiated attempt. Client metadata cannot opt in.
func AssistantRequestControlFor(attempt *AssistantFinalAttempt, n *Negotiation, context []byte, model string) *AssistantRequestControl {
	if n == nil || n.version != 1 || attempt == nil || attempt.negotiation != n || attempt.model != model {
		return nil
	}
	if !clientcompat.CheckWaitFinalSchema(attempt.schema, context, clientcompat.WaitWireResponses, nil).Checked {
		return nil
	}
	return &AssistantRequestControl{Version: 1}
}
