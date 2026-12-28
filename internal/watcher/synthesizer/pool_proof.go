package synthesizer

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/config"
	coreauth "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/auth"
)

// Compute each channel fingerprint once at synthesis, never on request selection
// or body observation. The digest contract matches poolcatalog.ProviderFingerprint.
func annotatePoolProofBindings(cfg *config.Config, auths []*coreauth.Auth) {
	if cfg == nil || cfg.PoolRouting == nil {
		return
	}
	type identity struct{ fingerprint, protocol string }
	identities := map[string]identity{}
	add := func(id, protocol string, value any) {
		if id == "" {
			return
		}
		raw, err := json.Marshal(value)
		if err != nil {
			return
		}
		sum := sha256.Sum256(raw)
		identities[id] = identity{hex.EncodeToString(sum[:]), protocol}
	}
	for _, p := range cfg.OpenAICompatibility {
		protocol := "unsupported"
		switch p.Protocol {
		case "", "chat", "chat-completions":
			protocol = "openai-chat"
		case "responses":
			protocol = "openai-responses"
		}
		add(p.ProviderID, protocol, p)
	}
	for _, p := range cfg.GeminiKey {
		add(p.ProviderID, "gemini", p)
	}
	for _, p := range cfg.CodexKey {
		add(p.ProviderID, "openai-responses", p)
	}
	for _, p := range cfg.ClaudeKey {
		add(p.ProviderID, "anthropic", p)
	}
	for _, p := range cfg.VertexCompatAPIKey {
		add(p.ProviderID, "vertex", p)
	}
	for _, auth := range auths {
		if auth == nil {
			continue
		}
		if value, ok := identities[auth.Attributes["pool_provider_id"]]; ok {
			auth.Attributes["pool_provider_fingerprint"] = value.fingerprint
			auth.Attributes["pool_wire_protocol"] = value.protocol
		}
	}
}
