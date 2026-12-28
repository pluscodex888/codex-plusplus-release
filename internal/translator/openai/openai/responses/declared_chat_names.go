package responses

import (
	"strings"

	"github.com/tidwall/gjson"
)

// DeclaredChatName uses exactly the tool converter's source lookup, conversion,
// and qualification functions. It never guesses ownership from a wire string.
type DeclaredChatName struct{ Namespace, Name, WireName string }

func DeclaredChatNames(raw []byte) []DeclaredChatName {
	var names []DeclaredChatName
	for _, tool := range gjson.GetBytes(raw, "tools").Array() {
		if strings.TrimSpace(tool.Get("type").String()) == "namespace" {
			namespace := strings.TrimSpace(tool.Get("name").String())
			for _, child := range tool.Get("tools").Array() {
				name := responsesToolName(child)
				wire := qualifyResponsesNamespaceToolName(namespace, name)
				if _, ok := convertResponsesFunctionToolToOpenAIChat(child, wire); ok {
					names = append(names, DeclaredChatName{namespace, name, wire})
				}
			}
		} else if len(convertResponsesToolToOpenAIChatTools(tool)) == 1 {
			name := responsesToolName(tool)
			kind := strings.TrimSpace(tool.Get("type").String())
			if name != "" && (kind == "function" || kind == "custom" || kind == "") {
				names = append(names, DeclaredChatName{"", name, name})
			}
		}
	}
	return names
}
