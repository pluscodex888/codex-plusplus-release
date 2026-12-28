package responsescompat

import (
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// projectInlineToolCatalog preserves the caller's native declarations before
// the provider-neutral history copy removes additional_tools control items.
// The immutable native/raw request is not rewritten; this creates no calls,
// permissions, tool results or model-selection changes.
func projectInlineToolCatalog(body []byte) []byte {
	current := gjson.GetBytes(body, "tools")
	if current.Exists() && !current.IsArray() && current.Type != gjson.Null {
		return body
	}
	var extra []gjson.Result
	for _, item := range gjson.GetBytes(body, "input").Array() {
		if item.Get("type").String() != "additional_tools" || !item.Get("tools").IsArray() {
			continue
		}
		if role := item.Get("role").String(); role != "" && role != "developer" {
			continue
		}
		extra = append(extra, item.Get("tools").Array()...)
	}
	if len(extra) == 0 {
		return body
	}
	merged := mergeInlineToolCatalog(current.Array(), extra)
	if len(merged) == 0 {
		return body
	}
	out, err := sjson.SetRawBytes(body, "tools", []byte("["+strings.Join(merged, ",")+"]"))
	if err != nil {
		return body
	}
	return out
}

// An explicit current definition wins; namespace children are independently
// merged. Raw declarations keep custom grammars and unknown extension fields.
// Unnamed hosted tools keep their full identity rather than being conflated.
func mergeInlineToolCatalog(current, extra []gjson.Result) []string {
	result := make([]string, 0, len(current)+len(extra))
	positions := map[string]int{}
	key := func(tool gjson.Result) string {
		if !tool.Get("name").Exists() {
			return tool.Get("type").String() + ":" + tool.Raw
		}
		return tool.Get("type").String() + ":" + tool.Get("name").String()
	}
	for _, tool := range current {
		positions[key(tool)] = len(result)
		result = append(result, tool.Raw)
	}
	for _, tool := range extra {
		if !tool.IsObject() || tool.Get("type").String() == "" {
			continue
		}
		k := key(tool)
		if index, exists := positions[k]; exists {
			if tool.Get("type").String() == "namespace" && tool.Get("tools").IsArray() {
				children := mergeInlineToolCatalog(gjson.Get(result[index], "tools").Array(), tool.Get("tools").Array())
				if merged, err := sjson.SetRaw(result[index], "tools", "["+strings.Join(children, ",")+"]"); err == nil {
					result[index] = merged
				}
			}
			continue
		}
		positions[k] = len(result)
		result = append(result, tool.Raw)
	}
	return result
}
