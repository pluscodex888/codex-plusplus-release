package responsescompat

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

var officialBrowserReference = regexp.MustCompile(`(?i)mcp__cua_repl|\bcua\.`)

var relayBrowserReference = regexp.MustCompile(`(?i)\[product browser connection\]|mcp__codexpp_browser|server_assistant_browser`)

const productBrowserGuidance = "[Product browser connection]\nUse the advertised mcp__codexpp_browser browser_* tools for browser tasks. Discover their exact contracts through ALL_TOOLS when deferred. Preserve tool schemas, real errors, explicit stop and account isolation. If unavailable, report the missing companion; do not switch providers."

// ProjectBrowser removes the official desktop CUA declaration at an API-key
// proxy boundary and adds the local companion guidance used by non-Codex
// channels. Official GPT traffic must use ProjectOfficialBrowser instead so
// this product-specific guidance never reaches the upstream body.
func ProjectBrowser(body []byte) []byte {
	return projectBrowser(body, true, true)
}

// ProjectOfficialBrowser applies only the structural browser projection that
// is valid for the official GPT wire. It preserves official desktop CUA
// declarations, removes relay-owned companion declarations/references, and
// does not inject a product description or rewrite input/history values.
func ProjectOfficialBrowser(body []byte) []byte {
	return projectBrowser(body, false, false)
}

func projectBrowser(body []byte, injectProductGuidance bool, removeOfficialBrowser bool) []byte {
	out := body
	changed := false
	tools := gjson.GetBytes(body, "tools")
	if tools.IsArray() {
		projected, projectedChanged := projectBrowserTools(tools, "", injectProductGuidance, removeOfficialBrowser)
		if projectedChanged {
			if updated, err := sjson.SetRawBytes(out, "tools", projected); err == nil {
				out, changed = updated, true
			}
		}
	}
	input := gjson.GetBytes(out, "input")
	if input.IsArray() {
		for index, item := range input.Array() {
			if item.Get("type").String() != "additional_tools" || !item.Get("tools").IsArray() {
				continue
			}
			projected, projectedChanged := projectBrowserTools(item.Get("tools"), "", false, removeOfficialBrowser)
			if !projectedChanged {
				continue
			}
			updated, err := sjson.SetRawBytes(out, "input."+strconv.Itoa(index)+".tools", projected)
			if err == nil {
				out, changed = updated, true
			}
		}
	}
	if !changed {
		return body
	}
	return out
}

func officialBrowserName(name string) bool {
	return name == "mcp__cua_repl" || strings.HasPrefix(name, "mcp__cua_repl__") || strings.HasPrefix(name, "mcp__cua_repl.")
}

func projectBrowserTools(tools gjson.Result, namespace string, injectProductGuidance bool, removeOfficialBrowser bool) ([]byte, bool) {
	out := []byte("[")
	changed := false
	count := 0
	for _, tool := range tools.Array() {
		name := tool.Get("name").String()
		if name == "" {
			name = tool.Get("function.name").String()
		}
		if removeOfficialBrowser && (officialBrowserName(name) || officialBrowserName(namespace)) || !injectProductGuidance && relayBrowserName(name) {
			changed = true
			continue
		}
		raw := []byte(tool.Raw)
		descriptionPath := "description"
		if tool.Get("function").IsObject() {
			descriptionPath = "function.description"
		}
		description := tool.Get(descriptionPath).String()
		lines := strings.Split(description, "\n")
		kept := make([]string, 0, len(lines))
		for _, line := range lines {
			if !officialBrowserReference.MatchString(line) && (injectProductGuidance || !relayBrowserReference.MatchString(line)) {
				kept = append(kept, line)
			}
		}
		projectedDescription := strings.Join(kept, "\n")
		if injectProductGuidance && (namespace == "" || namespace == "functions") && (name == "exec" || name == "functions__exec" || name == "functions.exec") && !strings.Contains(projectedDescription, "[Product browser connection]") {
			projectedDescription = productBrowserGuidance + "\n\n" + projectedDescription
		}
		if projectedDescription != description {
			if updated, err := sjson.SetBytes(raw, descriptionPath, projectedDescription); err == nil {
				raw = updated
				changed = true
			}
		}
		if tool.Get("type").String() == "namespace" && tool.Get("tools").IsArray() {
			nested, nestedChanged := projectBrowserTools(tool.Get("tools"), name, injectProductGuidance, removeOfficialBrowser)
			if nestedChanged {
				if updated, err := sjson.SetRawBytes(raw, "tools", nested); err == nil {
					raw = updated
					changed = true
				}
			}
		}
		if count > 0 {
			out = append(out, ',')
		}
		out = append(out, raw...)
		count++
	}
	return append(out, ']'), changed
}

func relayBrowserName(name string) bool {
	return strings.HasPrefix(name, "mcp__codexpp_browser") || strings.Contains(strings.ToLower(name), "server_assistant_browser")
}
