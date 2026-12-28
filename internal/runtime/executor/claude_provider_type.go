package executor

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/claudeprotocol"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/config"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/auth"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

func claudePhysicalProviderType(auth *cliproxyauth.Auth, configs ...*config.Config) string {
	if auth == nil {
		return "unknown"
	}
	declared := config.ClaudeProviderType(auth.Attributes["claude_provider_type"])
	if len(configs) > 0 && configs[0] != nil {
		for _, entry := range configs[0].ClaudeKey {
			match := auth.Attributes["pool_provider_id"] != "" && auth.Attributes["pool_provider_id"] == entry.ProviderID
			if auth.Attributes["pool_provider_id"] == "" {
				match = strings.TrimSpace(auth.Attributes["api_key"]) != "" && strings.TrimSpace(auth.Attributes["api_key"]) == strings.TrimSpace(entry.APIKey) && strings.TrimSpace(auth.Attributes["base_url"]) == strings.TrimSpace(entry.BaseURL)
			}
			if !match {
				continue
			}
			configured := config.ClaudeProviderType(entry.ProviderType)
			// A cached directory or auth cannot revive a native request during a
			// hot reload that explicitly marks this exact physical provider Kiro.
			if configured == "kiro" || declared == "kiro" {
				return "kiro"
			}
			if configured != declared {
				return "unknown"
			}
			return declared
		}
	}
	return declared
}

// The declaration comes from the selected physical auth, never request headers
// or JSON. A native operation is not silently downgraded into ordinary text.
func guardClaudeProviderCompaction(auth *cliproxyauth.Auth, body []byte, configs ...*config.Config) error {
	if claudePhysicalProviderType(auth, configs...) == "kiro" && claudeprotocol.NeedsCompactionBeta(body) {
		return statusErr{code: http.StatusBadRequest, msg: `{"error":{"type":"invalid_request_error","code":"claude_provider_compaction_unsupported","message":"The selected Kiro provider uses plaintext summary replacement; native Claude compaction was not dispatched."}}`}
	}
	return nil
}

// A plain request has no signed common alternative. Only a recognizable
// readable Claude block can be projected; opaque/malformed blocks remain an
// explicit error. The caller's original history and every tool item are intact.
func projectKiroClaudeCompactionHistory(body []byte) ([]byte, error) {
	if gjson.GetBytes(body, "compaction").Exists() {
		return body, nil
	}
	out := body
	for i, message := range gjson.GetBytes(body, "messages").Array() {
		for j, block := range message.Get("content").Array() {
			if block.Get("type").String() != "compaction" {
				continue
			}
			if !claudeprotocol.IsCompactionBlock(block) {
				return body, statusErr{code: http.StatusBadRequest, msg: `{"error":{"type":"invalid_request_error","code":"claude_compaction_block_invalid","message":"The historical Claude compaction block has no valid readable representation."}}`}
			}
			text := map[string]any{"type": "text", "text": block.Get("content").String()}
			if cache := block.Get("cache_control"); cache.Exists() {
				text["cache_control"] = json.RawMessage(cache.Raw)
			}
			var err error
			out, err = sjson.SetBytes(out, fmt.Sprintf("messages.%d.content.%d", i, j), text)
			if err != nil {
				return body, err
			}
		}
	}
	return out, nil
}
