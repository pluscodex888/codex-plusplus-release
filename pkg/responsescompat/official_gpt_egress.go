package responsescompat

import (
	"crypto/sha256"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// FilterOfficialGPTOutbound removes relay-owned identity fields from the
// provider-facing GPT copy. It leaves caller text, tool names, descriptions,
// arguments and history untouched. Product-only browser text is removed by
// ProjectOfficialBrowser before this final field projection.
func FilterOfficialGPTOutbound(body []byte, models ...string) ([]byte, error) {
	if responsesHistoryTargetFamily(models) != "gpt" {
		return body, nil
	}
	if err := common.ValidateJSONNoDuplicateObjectKeys(body); err != nil {
		return nil, err
	}
	root := gjson.ParseBytes(body)
	if !root.IsObject() {
		return body, nil
	}
	out, err := mapOfficialMetadataAliases(body, root)
	if err != nil {
		return nil, err
	}
	root = gjson.ParseBytes(out)
	paths := make([]string, 0)
	collectRelayIdentityPaths(root, "", &paths)
	sort.Slice(paths, func(i, j int) bool { return len(paths[i]) > len(paths[j]) })
	for _, path := range paths {
		var err error
		out, err = sjson.DeleteBytes(out, path)
		if err != nil {
			return nil, err
		}
	}
	metadata := gjson.GetBytes(out, "client_metadata")
	if metadata.IsObject() {
		for key := range metadata.Map() {
			if !officialClientMetadataKey(key) || isRelayIdentityKey(key) {
				var err error
				out, err = sjson.DeleteBytes(out, "client_metadata."+key)
				if err != nil {
					return nil, err
				}
			}
		}
	}
	return ProjectOfficialGPTCustomItemIDs(out)
}

// ProjectOfficialGPTCustomItemIDs repairs function calls carrying a legacy
// custom-item identity after protocol conversion. Function calls require fc_*;
// native custom_tool_call items retain ctc_*. call_id, arguments, receipts and
// ordering remain unchanged.
func ProjectOfficialGPTCustomItemIDs(body []byte) ([]byte, error) {
	items := gjson.GetBytes(body, "input").Array()
	used := map[string]bool{}
	for _, item := range items {
		if id := item.Get("id"); id.Type == gjson.String {
			used[id.Str] = true
		}
	}
	mapping := map[string]string{}
	for _, item := range items {
		kind := item.Get("type").Str
		id := item.Get("id")
		if kind != "function_call" || id.Type != gjson.String || !strings.HasPrefix(id.Str, "ctc_") {
			continue
		}
		next := "fc_" + strings.TrimPrefix(id.Str, "ctc_")
		if next == "fc_" || len(next) > 64 {
			sum := sha256.Sum256([]byte(id.Str))
			next = "fc_" + fmt.Sprintf("%x", sum[:16])
		}
		for salt := 0; used[next]; salt++ {
			sum := sha256.Sum256([]byte("official-gpt\x00" + id.Str + "\x00" + strconv.Itoa(salt)))
			next = "fc_" + fmt.Sprintf("%x", sum[:16])
		}
		mapping[id.Str] = next
		used[next] = true
	}
	if len(mapping) == 0 {
		return body, nil
	}
	for index, item := range items {
		if kind := item.Get("type").Str; kind != "function_call" && kind != "item_reference" {
			continue
		}
		if next, ok := mapping[item.Get("id").Str]; ok {
			var err error
			body, err = sjson.SetBytes(body, "input."+strconv.Itoa(index)+".id", next)
			if err != nil {
				return nil, err
			}
		}
	}
	return body, nil
}

// mapOfficialMetadataAliases performs the lossless part of the projection
// before internal keys are removed. The official client carries these values
// in client_metadata, so relay aliases are copied there without touching any
// user text, tool names or arguments.
func mapOfficialMetadataAliases(body []byte, root gjson.Result) ([]byte, error) {
	out := body
	var err error
	// The server-assistant mapper is authoritative for the external
	// conversation identity. Prefer it over a downstream/internal session_id
	// when both arrive in the relay envelope.
	var externalSession []byte
	for _, key := range []string{"externalSessionId", "external_session_id", "server_assistant_external_session_id"} {
		if value := root.Get(key); value.Exists() {
			externalSession = []byte(value.Raw)
			var err error
			out, err = sjson.DeleteBytes(out, key)
			if err != nil {
				return nil, err
			}
			break
		}
	}
	metadata := gjson.GetBytes(out, "client_metadata")
	if externalSession == nil && metadata.IsObject() {
		for _, key := range []string{"externalSessionId", "external_session_id", "server_assistant_external_session_id"} {
			if value := metadata.Get(key); value.Exists() {
				externalSession = []byte(value.Raw)
				var err error
				out, err = sjson.DeleteBytes(out, "client_metadata."+key)
				if err != nil {
					return nil, err
				}
				break
			}
		}
	}
	if externalSession != nil {
		out, _ = sjson.DeleteBytes(out, "session_id")
		out, _ = sjson.DeleteBytes(out, "client_metadata.session_id")
		out, err = setOfficialMetadata(out, "session_id", externalSession)
		if err != nil {
			return nil, err
		}
	}
	for key, value := range root.Map() {
		target, ok := officialMetadataAlias(key)
		if !ok {
			continue
		}
		var err error
		out, err = setOfficialMetadata(out, target, []byte(value.Raw))
		if err != nil {
			return nil, err
		}
		out, err = sjson.DeleteBytes(out, key)
		if err != nil {
			return nil, err
		}
	}
	metadata = gjson.GetBytes(out, "client_metadata")
	if metadata.IsObject() {
		for key, value := range metadata.Map() {
			target, ok := officialMetadataAlias(key)
			if !ok || target == key {
				continue
			}
			var err error
			out, err = setOfficialMetadata(out, target, []byte(value.Raw))
			if err != nil {
				return nil, err
			}
			out, err = sjson.DeleteBytes(out, "client_metadata."+key)
			if err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

func setOfficialMetadata(body []byte, key string, value []byte) ([]byte, error) {
	if gjson.GetBytes(body, "client_metadata."+key).Exists() {
		return body, nil
	}
	if !gjson.GetBytes(body, "client_metadata").IsObject() {
		var err error
		body, err = sjson.SetBytes(body, "client_metadata", []byte(`{}`))
		if err != nil {
			return nil, err
		}
	}
	return sjson.SetRawBytes(body, "client_metadata."+key, value)
}

func officialMetadataAlias(key string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "externalsessionid", "external_session_id", "server_assistant_external_session_id":
		return "session_id", true
	case "x-codexpp-session-id", "codexpp_session_id", "codexpp-session-id", "_codexpp_session_id":
		return "session_id", true
	case "x-codexpp-thread-id", "codexpp_thread_id", "codexpp-thread-id", "_codexpp_thread_id":
		return "thread_id", true
	case "x-codexpp-turn-id", "codexpp_turn_id", "codexpp-turn-id", "_codexpp_turn_id":
		return "turn_id", true
	case "x-codexpp-root-turn-id", "codexpp_root_turn_id", "codexpp-root-turn-id", "_codexpp_root_turn_id":
		return "root_turn_id", true
	case "x-codexpp-installation-id", "codexpp_installation_id", "codexpp-installation-id":
		return "x-codex-installation-id", true
	case "x-codexpp-window-id", "codexpp_window_id", "codexpp-window-id":
		return "x-codex-window-id", true
	case "x-codexpp-turn-metadata", "codexpp_turn_metadata", "codexpp-turn-metadata":
		return "x-codex-turn-metadata", true
	case "x-codexpp-ws-stream-request-start-ms", "codexpp_ws_stream_request_start_ms", "codexpp-ws-stream-request-start-ms":
		return "x-codex-ws-stream-request-start-ms", true
	case "x-codexpp-mcp-attribution", "codexpp_mcp_attribution", "codexpp-mcp-attribution":
		return "mcp_attribution", true
	case "x-codexpp-guardian-credits-requested", "codexpp_guardian_credits_requested", "codexpp-guardian-credits-requested":
		return "guardian_credits_requested", true
	case "x-codexpp-ws-request-header-x-openai-internal-codex-responses-lite", "codexpp_ws_request_header_x_openai_internal_codex_responses_lite":
		return "ws_request_header_x_openai_internal_codex_responses_lite", true
	default:
		return "", false
	}
}

func collectRelayIdentityPaths(value gjson.Result, prefix string, paths *[]string) {
	if value.IsObject() {
		for key, child := range value.Map() {
			path := key
			if prefix != "" {
				path = prefix + "." + key
			}
			if isRelayIdentityKey(key) {
				*paths = append(*paths, path)
				continue
			}
			collectRelayIdentityPaths(child, path, paths)
		}
		return
	}
	if value.IsArray() {
		for index, child := range value.Array() {
			path := prefix + "." + strconv.Itoa(index)
			collectRelayIdentityPaths(child, path, paths)
		}
	}
}

func isRelayIdentityKey(key string) bool {
	lower := strings.ToLower(strings.TrimSpace(key))
	return strings.Contains(lower, "codexpp") || strings.Contains(lower, "server_assistant") || strings.Contains(lower, "server-assistant")
}

func officialClientMetadataKey(key string) bool {
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "guardian_credits_requested", "mcp_attribution", "root_turn_id", "session_id", "thread_id", "turn_id",
		"ws_request_header_x_openai_internal_codex_responses_lite", "x-codex-installation-id", "x-codex-turn-metadata",
		"x-codex-window-id", "x-codex-ws-stream-request-start-ms":
		return true
	default:
		return false
	}
}
