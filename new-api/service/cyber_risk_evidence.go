package service

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

type CyberRiskMatchLocation struct {
	model.CyberRiskKeywordMatch
	Field        string `json:"field"`
	Role         string `json:"role"`
	Snippet      string `json:"snippet"`
	SnippetStart int    `json:"snippet_start"`
}

type CyberRiskMatchEvidence struct {
	Version    string                   `json:"version"`
	OffsetUnit string                   `json:"offset_unit"`
	Matches    []CyberRiskMatchLocation `json:"matches"`
	Truncated  bool                     `json:"truncated"`
}

var riskSnippetSecrets = regexp.MustCompile(`(?i)(?:\b(?:bearer|basic)\s+[a-z0-9._~+/=-]+|\b(?:sk-|github_pat_|ghp_)[a-z0-9_\-]+|\b[a-z0-9._%+\-]+@[a-z0-9.\-]+\.[a-z]{2,}|(?:password|passwd|secret|api[_-]?key|access[_-]?token|refresh[_-]?token|authorization|cookie|密码|密钥)\s*[=:：]\s*["']?[^\s"',;]+|https?://[^\s"'<>]+)`)

func riskSecretField(key string) bool {
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "authorization", "cookie", "password", "passwd", "secret", "access_token", "refresh_token", "api_key", "apikey", "token", "key":
		return true
	}
	return false
}

// riskUserInputRole reports whether text carrying this role was authored by the
// end user. Keyword scanning is limited to those roles: clients inject their own
// skill catalogs, system prompts, tool schemas, assistant history and model
// output as developer/system/tool/assistant/model context, and the operator
// cannot control those bytes. On 2026-09-24 a client skill catalog that
// mentioned "reverse engineering"/"逆向"/"malware" blocked every request of that
// client with 403 risk_keyword_blocked. Roles without an explicit author keep
// the previous scope, because a bare string body, prompt or contents payload is
// the caller's own text rather than framework context.
func riskUserInputRole(role string) bool {
	return role == "user" || role == "unknown"
}

// InspectCyberRiskRequest works on the full request BEFORE audit truncation.
// JSON Pointer plus a decoded-field code-point offset remains stable across
// JSON formatting, escapes, Unicode case folding and preview size changes.
// Only end-user visible text produces matches; see riskUserInputRole.
func InspectCyberRiskRequest(body []byte, fallback string) ([]string, CyberRiskMatchEvidence) {
	evidence := CyberRiskMatchEvidence{Version: model.CyberRiskRuleVersion, OffsetUnit: "unicode_code_points", Matches: []CyberRiskMatchLocation{}}
	seen := map[string]bool{}
	var walk func(any, string, string, string)
	walk = func(value any, path, role, envelope string) {
		switch item := value.(type) {
		case string:
			if !riskUserInputRole(role) {
				// Client framework context stays in the audit body but never
				// produces a keyword block.
				return
			}
			matches, truncated := model.FindCyberRiskKeywordMatches(item, 64)
			evidence.Truncated = evidence.Truncated || truncated
			// Redact before cutting the snippet, including secrets beginning
			// outside the snippet. Mask length preserves the original offsets.
			redacted := []rune(riskSnippetSecrets.ReplaceAllStringFunc(item, func(secret string) string {
				return strings.Repeat("*", utf8.RuneCountInString(secret))
			}))
			for _, match := range matches {
				seen[match.Keyword] = true
				if len(evidence.Matches) >= 64 {
					evidence.Truncated = true
					continue
				}
				start, end := max(0, match.Start-80), min(len(redacted), match.End+80)
				evidence.Matches = append(evidence.Matches, CyberRiskMatchLocation{
					CyberRiskKeywordMatch: match, Field: path, Role: role,
					Snippet: string(redacted[start:end]), SnippetStart: start,
				})
			}
		case []any:
			for index, child := range item {
				walk(child, path+"/"+strconv.Itoa(index), role, envelope)
			}
		case map[string]any:
			// Author metadata belongs to the conversation envelope, never to
			// nested user text, tool payloads or JSON schemas. Descendants inherit
			// this role even when their data contains a field named "role".
			if envelope != "" {
				if messageRole, ok := item["role"].(string); ok {
					switch messageRole {
					case "user", "assistant", "system", "developer", "tool", "model":
						role = messageRole
					}
				}
				// Responses output items have a type, but normally no role.
				// Explicit roles (including unknown/invalid roles) take precedence;
				// infer the author only for known top-level history item types.
				if _, hasRole := item["role"]; envelope == "input" && !hasRole {
					switch item["type"] {
					case "function_call_output", "custom_tool_call_output":
						role = "tool"
					case "reasoning", "function_call", "custom_tool_call", "image_generation_call":
						role = "assistant"
					}
				}
			}
			keys := make([]string, 0, len(item))
			for key := range item {
				keys = append(keys, key)
			}
			sort.Strings(keys)
			for _, key := range keys {
				if riskSecretField(key) || key == "role" || key == "type" || key == "id" || key == "call_id" || key == "image_url" || key == "file_data" || key == "inline_data" || key == "inlineData" {
					continue
				}
				pointer := strings.ReplaceAll(strings.ReplaceAll(key, "~", "~0"), "/", "~1")
				walk(item[key], path+"/"+pointer, role, "")
			}
		}
	}
	var request map[string]any
	if common.Unmarshal(body, &request) == nil && request != nil {
		// Conversation and tool context only, not model IDs, routing metadata,
		// credentials or image/base64 attachments. The system prompt and the
		// capability schemas are written by the client framework, never by the end
		// user, so they are walked as non-user roles and excluded from scanning.
		for _, field := range []string{"messages", "input", "instructions", "system", "prompt", "contents", "tools"} {
			role := "unknown"
			envelope := ""
			switch field {
			case "messages", "input", "contents":
				envelope = field
			case "instructions", "system":
				role = "system"
			case "tools":
				role = "tool"
			}
			walk(request[field], "/"+field, role, envelope)
		}
	} else if fallback != "" {
		walk(fallback, "/normalized_request_text", "unknown", "")
	}
	keywords := make([]string, 0, len(seen))
	for keyword := range seen {
		keywords = append(keywords, keyword)
	}
	sort.Strings(keywords)
	return keywords, evidence
}
