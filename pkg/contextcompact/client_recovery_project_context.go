package contextcompact

import (
	"bytes"
	"encoding/xml"
	"io"
	"path"
	"strings"

	"github.com/QuantumNous/new-api/common"
)

// A project can refresh its instructions or append a workspace while the same
// authenticated task continues. This only compares two typed runtime records;
// recovery still emits the complete CURRENT record, never these masked keys.
// All other environment bytes, actual permissions and business turns stay bound.
func clientRecoveryProjectContextMatches(current, source Object) bool {
	if current["role"] != "user" || source["role"] != "user" {
		return false
	}
	keys := make([][]byte, 0, 2)
	workspaces := make([]*clientRecoveryProjectWorkspace, 0, 2)
	projects := make([]string, 0, 2)
	for _, item := range []Object{current, source} {
		raw, ok := clientRecoveryRuntimeKey(item)
		var value Object
		if !ok || common.DecodeJsonStrict(raw, &value) != nil {
			return false
		}
		metadata := value["internal_chat_message_metadata_passthrough"].(map[string]any)
		kinds, ok := metadata["content_item_kinds"].([]any)
		parts, partsOK := value["content"].([]any)
		if !ok || !partsOK || len(kinds) != 2 || len(parts) != 2 ||
			kinds[0] != "agents_md.instructions" || kinds[1] != "environments.environment_context" {
			return false
		}
		texts := make([]string, 2)
		for i, rawPart := range parts {
			part, ok := rawPart.(map[string]any)
			if !ok || len(part) != 2 || part["type"] != "input_text" {
				return false
			}
			text, ok := part["text"].(string)
			if !ok || len(text) > 1<<20 {
				return false
			}
			texts[i] = text
		}
		const heading = "# AGENTS.md instructions for "
		line, body, found := strings.Cut(texts[0], "\n")
		project, hasHeading := strings.CutPrefix(strings.TrimSuffix(line, "\r"), heading)
		body = strings.TrimSpace(body)
		if !found || !hasHeading || !clientRecoveryAbsoluteWorkspacePath(project) ||
			!strings.HasPrefix(body, "<INSTRUCTIONS>") || !strings.HasSuffix(body, "</INSTRUCTIONS>") ||
			strings.Count(body, "<INSTRUCTIONS>") != 1 || strings.Count(body, "</INSTRUCTIONS>") != 1 ||
			strings.Contains(body, "\n"+heading) {
			return false
		}
		workspace := clientRecoveryProjectWorkspaceRange(texts[1])
		if workspace == nil {
			return false
		}
		parts[0].(map[string]any)["text"] = heading + project + "\n<current-project-instructions-wins>"
		parts[1].(map[string]any)["text"] = texts[1][:workspace.start] + "<workspace_roots/>" + texts[1][workspace.end:]
		key, ok := clientRecoveryGenericRuntimeKey(value)
		if !ok {
			return false
		}
		keys = append(keys, key)
		workspaces = append(workspaces, workspace)
		projects = append(projects, project)
	}
	if projects[0] != projects[1] || len(workspaces[0].roots) < len(workspaces[1].roots) {
		return false
	}
	projectBound := false
	for i, root := range workspaces[1].roots {
		if root != workspaces[0].roots[i] {
			return false
		}
		projectBound = projectBound || root == projects[1]
	}
	return projectBound && bytes.Equal(keys[0], keys[1])
}

type clientRecoveryProjectWorkspace struct {
	roots      []string
	start, end int
}

// Locate exactly one direct filesystem workspace list. Only its validated
// paths can be compared as an ordered extension; surrounding XML stays exact.
func clientRecoveryProjectWorkspaceRange(text string) *clientRecoveryProjectWorkspace {
	if !strings.HasPrefix(text, "<environment_context>\n") ||
		!strings.HasSuffix(strings.TrimSpace(text), "</environment_context>") {
		return nil
	}
	decoder := xml.NewDecoder(strings.NewReader(text))
	result := &clientRecoveryProjectWorkspace{start: -1, end: -1}
	stack := []xml.Name{}
	seen := map[string]bool{}
	var rootText strings.Builder
	inside, rootSeen := false, false
	nodes := 0
	for {
		before := int(decoder.InputOffset())
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil
		}
		switch value := token.(type) {
		case xml.StartElement:
			nodes++
			if nodes > 2048 || len(stack) > 64 || value.Name.Space != "" {
				return nil
			}
			if len(stack) == 0 {
				if rootSeen || value.Name.Local != "environment_context" || len(value.Attr) != 0 {
					return nil
				}
				rootSeen = true
			}
			if len(stack) == 2 && stack[1].Local == "filesystem" && value.Name.Local == "workspace_roots" {
				if result.start >= 0 || len(value.Attr) != 0 {
					return nil
				}
				inside, result.start = true, before
			} else if inside {
				if len(stack) != 3 || value.Name.Local != "root" || len(value.Attr) != 0 {
					return nil
				}
				rootText.Reset()
			}
			stack = append(stack, value.Name)
		case xml.EndElement:
			if len(stack) == 0 {
				return nil
			}
			if inside && len(stack) == 4 {
				root := rootText.String()
				if !clientRecoveryAbsoluteWorkspacePath(root) || seen[root] || len(result.roots) >= 256 {
					return nil
				}
				seen[root] = true
				result.roots = append(result.roots, root)
			} else if inside && len(stack) == 3 {
				inside, result.end = false, int(decoder.InputOffset())
			}
			stack = stack[:len(stack)-1]
		case xml.CharData:
			if inside && len(stack) == 4 {
				rootText.Write(value)
			} else if (inside || len(stack) == 0) && strings.TrimSpace(string(value)) != "" {
				return nil
			}
		case xml.Directive, xml.ProcInst:
			return nil
		default:
			if inside {
				return nil
			}
		}
	}
	if !rootSeen || len(stack) != 0 || inside || len(result.roots) == 0 || result.start < 0 || result.end <= result.start {
		return nil
	}
	return result
}

func clientRecoveryAbsoluteWorkspacePath(value string) bool {
	if value == "" || len(value) > 4096 || value != strings.TrimSpace(value) || strings.ContainsAny(value, "\x00\r\n\t") {
		return false
	}
	windows := len(value) >= 3 && (value[0] >= 'A' && value[0] <= 'Z' || value[0] >= 'a' && value[0] <= 'z') &&
		value[1] == ':' && (value[2] == '/' || value[2] == '\\')
	if !strings.HasPrefix(value, "/") && !windows {
		return false
	}
	normalized := strings.ReplaceAll(value, "\\", "/")
	if windows && len(normalized) == 3 {
		return true
	}
	return path.Clean(normalized) == normalized
}
