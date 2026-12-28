package clienttools

import (
	"strconv"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// ProjectAdditionalTools moves native request-control declarations into the
// standard tool catalog before a target codec consumes conversation items.
// It only changes the delivery copy; it never creates calls or replays results.
func ProjectAdditionalTools(body []byte) []byte {
	input := gjson.GetBytes(body, "input")
	if !input.IsArray() {
		return body
	}
	var indexes []int
	var declarations []gjson.Result
	for i, item := range input.Array() {
		if item.Get("type").String() != "additional_tools" {
			continue
		}
		indexes = append(indexes, i)
		if role := item.Get("role").String(); role != "" && role != "developer" {
			continue
		}
		if tools := item.Get("tools"); tools.IsArray() {
			declarations = append(declarations, tools.Array()...)
		}
	}
	if len(indexes) == 0 {
		return body
	}
	current := gjson.GetBytes(body, "tools")
	if current.Exists() && !current.IsArray() && current.Type != gjson.Null {
		return body // Preserve malformed caller input for its existing error path.
	}
	merged := mergeAdditionalTools(current.Array(), declarations)
	out := body
	if len(merged) > 0 {
		var err error
		out, err = sjson.SetRawBytes(out, "tools", []byte("["+strings.Join(merged, ",")+"]"))
		if err != nil {
			return body
		}
	}
	for i := len(indexes) - 1; i >= 0; i-- {
		var err error
		out, err = sjson.DeleteBytes(out, "input."+strconv.Itoa(indexes[i]))
		if err != nil {
			return body
		}
	}
	return out
}

// Explicit top-level definitions win on collisions. Namespace children merge
// by their own names, so separate namespaces retain independent identities.
func mergeAdditionalTools(current, extra []gjson.Result) []string {
	result := make([]string, 0, len(current)+len(extra))
	positions := map[string]int{}
	for _, tool := range current {
		key := tool.Get("type").String() + ":" + tool.Get("name").String()
		if !tool.Get("name").Exists() {
			key += tool.Raw // Preserve hosted/unnamed tools without conflating them.
		}
		positions[key] = len(result)
		result = append(result, tool.Raw)
	}
	for _, tool := range extra {
		kind, name := tool.Get("type").String(), tool.Get("name").String()
		if !tool.IsObject() || name == "" || kind != "function" && kind != "custom" && kind != "namespace" {
			continue
		}
		if kind == "namespace" && !tool.Get("tools").IsArray() {
			continue
		}
		key := kind + ":" + name
		if index, exists := positions[key]; exists {
			if kind == "namespace" {
				children := mergeAdditionalTools(gjson.Get(result[index], "tools").Array(), tool.Get("tools").Array())
				if value, err := sjson.SetRaw(result[index], "tools", "["+strings.Join(children, ",")+"]"); err == nil {
					result[index] = value
				}
			}
			continue
		}
		positions[key] = len(result)
		result = append(result, tool.Raw)
	}
	return result
}
