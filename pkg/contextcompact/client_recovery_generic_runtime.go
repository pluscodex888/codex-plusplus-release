package contextcompact

import (
	"encoding/xml"
	"io"
	"regexp"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
)

var clientRecoveryCurrentDate = regexp.MustCompile(`(?m)^[\t ]*<current_date>([0-9]{4}-[0-9]{2}-[0-9]{2})</current_date>\r?$`)

// A native client can refresh generic guidance, its current skill catalog and
// the environment date while retaining the same business turns. These tagged
// parts always use current bytes in the recovered view. Permission, workspace,
// mode and other runtime content remain bound. This comparison key cannot
// validate an old native packet or authorize executing an old tool.
func clientRecoveryGenericRuntimeKey(item Object) ([]byte, bool) {
	raw, ok := clientRecoveryRuntimeKey(item)
	if !ok {
		return raw, ok
	}
	var value Object
	if common.DecodeJsonStrict(raw, &value) != nil {
		return nil, false
	}
	metadata := value["internal_chat_message_metadata_passthrough"].(map[string]any)
	kinds, ok := metadata["content_item_kinds"].([]any)
	if !ok {
		return nil, false
	}
	parts, ok := value["content"].([]any)
	if !ok || len(parts) != len(kinds) {
		return raw, true
	}
	if item["role"] == "user" {
		index := 0
		if len(kinds) == 2 && kinds[0] == "agents_md.instructions" && kinds[1] == "environments.environment_context" {
			index = 1 // AGENTS and every other part remain exactly bound.
		} else if len(kinds) != 1 || kinds[0] != "environments.environment_context" {
			return raw, true
		}
		part, ok := parts[index].(map[string]any)
		if !ok || len(part) != 2 || part["type"] != "input_text" {
			return raw, true
		}
		text, ok := part["text"].(string)
		if !ok || !strings.HasPrefix(text, "<environment_context>\n") ||
			!strings.HasSuffix(strings.TrimSpace(text), "</environment_context>") ||
			strings.Count(text, "<current_date>") != 1 || strings.Count(text, "</current_date>") != 1 {
			return raw, true
		}
		text = clientRecoveryEnvironmentInventoryKey(text)
		match := clientRecoveryCurrentDate.FindStringSubmatchIndex(text)
		if match == nil {
			return raw, true
		}
		if _, err := time.Parse("2006-01-02", text[match[2]:match[3]]); err != nil {
			return raw, true
		}
		// Date and a strictly typed subagent inventory are comparison-only.
		// Current AGENTS, cwd, permissions, date and inventory stay untouched.
		part["text"] = text[:match[2]] + "<current-date-wins>" + text[match[3]:]
		projected, err := common.Marshal(value)
		return projected, err == nil
	}
	if item["role"] != "developer" {
		return raw, true
	}
	genericParts, skillParts := 0, 0
	for _, kind := range kinds {
		if kind == "generic.developer_instructions" {
			genericParts++
		}
		if kind == "host_skills.instructions" {
			skillParts++
		}
	}
	if genericParts > 1 || skillParts > 1 || genericParts+skillParts == 0 {
		return raw, true
	}
	changed := false
	for i, kind := range kinds {
		if kind != "generic.developer_instructions" && kind != "host_skills.instructions" {
			continue
		}
		part, ok := parts[i].(map[string]any)
		if !ok || len(part) != 2 || part["type"] != "input_text" {
			return raw, true
		}
		if _, ok := part["text"].(string); !ok {
			return raw, true
		}
		part["text"] = "<current-" + kind.(string) + "-wins>"
		changed = true
	}
	if !changed {
		return raw, true
	}
	projected, err := common.Marshal(value)
	return projected, err == nil
}

// The client may add/remove its volatile subagent name list while replaying
// the same task. Remove only one direct, standalone inventory block from this
// comparison key. Unknown attributes, nested authority, namespaces, duplicate
// blocks or malformed XML stay byte-bound, as does all surrounding environment.
func clientRecoveryEnvironmentInventoryKey(text string) string {
	decoder := xml.NewDecoder(strings.NewReader(text))
	depth, blocks, agents := 0, 0, 0
	start, end := -1, -1
	inside, root := false, false
	for {
		before := int(decoder.InputOffset())
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return text
		}
		switch value := token.(type) {
		case xml.StartElement:
			if depth == 0 {
				if root || value.Name.Space != "" || value.Name.Local != "environment_context" {
					return text
				}
				root = true
			}
			if depth == 1 && value.Name.Local == "subagents" {
				blocks++
				if blocks != 1 || value.Name.Space != "" || len(value.Attr) != 0 {
					return text
				}
				inside, start = true, before
			} else if inside {
				agents++
				if depth != 2 || agents > 256 || value.Name.Space != "" || value.Name.Local != "agent" ||
					len(value.Attr) != 1 || value.Attr[0].Name.Space != "" || value.Attr[0].Name.Local != "name" ||
					strings.TrimSpace(value.Attr[0].Value) == "" || len(value.Attr[0].Value) > 256 ||
					strings.ContainsAny(value.Attr[0].Value, "\r\n\t") {
					return text
				}
			}
			depth++
		case xml.EndElement:
			depth--
			if inside && depth == 1 {
				inside, end = false, int(decoder.InputOffset())
			}
		case xml.CharData:
			if (inside || depth == 0) && strings.TrimSpace(string(value)) != "" {
				return text
			}
		default:
			if inside {
				return text
			}
		}
	}
	if !root || depth != 0 || start < 0 || end <= start {
		return text
	}
	line := strings.LastIndex(text[:start], "\n") + 1
	if strings.Trim(text[line:start], "\t ") != "" {
		return text
	}
	next := strings.IndexByte(text[end:], '\n')
	if next < 0 || strings.Trim(text[end:end+next], "\t \r") != "" {
		return text
	}
	return text[:line] + text[end+next+1:]
}
