package helps

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/poolproof"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/auth"
)

// ObservePoolHTTPClient uses immutable, synthesis-time attributes. It performs no
// registry/config scan, hashing, network I/O, or manager/scheduler lock acquisition.
func ObservePoolHTTPClient(ctx context.Context, client *http.Client, auth *cliproxyauth.Auth) (result *http.Client) {
	binding, key, baseURL := poolProofIdentity(auth)
	if baseURL == "" {
		switch binding.Protocol {
		case "gemini":
			baseURL = "https://generativelanguage.googleapis.com"
		case "anthropic":
			baseURL = "https://api.anthropic.com"
		case "vertex":
			baseURL = "https://aiplatform.googleapis.com"
		case "openai-responses":
			if auth != nil && auth.Provider == "codex" {
				baseURL = "https://chatgpt.com/backend-api/codex"
			}
		}
	}
	defer func() {
		if result != nil && poolproof.SummaryPolicyActive(ctx) {
			copyClient := *result
			copyClient.Transport = poolproof.WrapSummaryTransport(ctx, result.Transport, binding, key, baseURL)
			copyClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
			result = &copyClient
		}
	}()
	if client == nil || auth == nil {
		return client
	}
	eligible := binding.ProviderID != "" && binding.Fingerprint != "" && cliproxyauth.IsConfigAPIKeyAuth(auth)
	if !eligible && poolproof.CollectorFromContext(ctx) == nil {
		return client
	}
	if baseURL == "" && binding.Protocol != "openai-responses" {
		return client
	}
	copyClient := *client
	if eligible {
		copyClient.Transport = poolproof.WrapTransport(client.Transport, binding, key, baseURL, poolproof.Default)
	} else {
		binding.ProviderID, binding.Fingerprint = "", ""
		copyClient.Transport = poolproof.WrapAttemptTransport(client.Transport, binding, key, baseURL)
	}
	return &copyClient
}

func poolProofIdentity(auth *cliproxyauth.Auth) (poolproof.Binding, string, string) {
	if auth == nil {
		return poolproof.Binding{}, "", ""
	}
	attrs := auth.Attributes
	binding := poolproof.Binding{ProviderID: attrs["pool_provider_id"], Fingerprint: attrs["pool_provider_fingerprint"], CredentialID: auth.ID, Protocol: attrs["pool_wire_protocol"]}
	if !cliproxyauth.IsConfigAPIKeyAuth(auth) {
		binding.ProviderID, binding.Fingerprint = "", ""
	}
	if binding.Protocol == "" {
		switch strings.ToLower(auth.Provider) {
		case "codex":
			binding.Protocol = "openai-responses"
		case "claude":
			binding.Protocol = "anthropic"
		case "gemini":
			binding.Protocol = "gemini"
		case "vertex":
			binding.Protocol = "vertex"
		}
	}
	key := attrs["api_key"]
	if key == "" && auth.Metadata != nil {
		key, _ = auth.Metadata["access_token"].(string)
	}
	return binding, key, strings.TrimSpace(attrs["base_url"])
}

// ObservePoolWebsocket reads the exact outbound upstream model, not its public
// alias, and later consumes original frames before response normalization.
func ObservePoolWebsocket(ctx context.Context, auth *cliproxyauth.Auth, payload []byte) *poolproof.FrameObserver {
	binding, _, _ := poolProofIdentity(auth)
	var request struct {
		Model string `json:"model"`
	}
	if json.Unmarshal(payload, &request) != nil {
		return nil
	}
	return poolproof.NewFrameObserver(ctx, binding, request.Model)
}
