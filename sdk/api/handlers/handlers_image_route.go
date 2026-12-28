package handlers

import (
	"context"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/poolrouting"
)

func (h *BaseAPIHandler) generationRoute(ctx context.Context, protocol, model string, body []byte, stream bool, opts modelExecutionOptions) modelRouteDecision {
	if protocol == "openai-image" || ((protocol == "openai-response" || protocol == "codex" || protocol == "openai" || protocol == "claude") && poolrouting.IsImageProtocolRequest(protocol, model, body)) {
		// The signed billing plan and the configured image credential are resolved in AuthManager.
		return modelRouteDecision{}
	}
	return h.applyModelRouter(ctx, protocol, model, body, stream, opts)
}
