package clientcompat

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
)

type toolKey struct{ namespace, name string }

// WaitPlan is scoped to one request's exact declarations. Its fields are private
// so a response name alone cannot authorize argument conversion.
type WaitPlan struct {
	fields map[toolKey]map[string]bool
	counts map[toolKey]int
}

func planWaitTools(raw []byte) ([]byte, WaitPlan) {
	plan := WaitPlan{fields: make(map[toolKey]map[string]bool), counts: make(map[toolKey]int)}
	items, ok := array(raw)
	if !ok {
		return raw, plan
	}
	// Count all exact declarations first. No member of an ambiguous tool pair
	// may authorize a rewrite, even when one duplicate has an invalid schema.
	for _, item := range items {
		value, ok := object(item.raw)
		if !ok {
			continue
		}
		if isText(value["type"], "namespace") {
			namespace, _ := text(value["name"])
			if namespace != "collaboration" && namespace != "functions" {
				continue
			}
			children, _ := array(value["tools"].raw)
			for _, child := range children {
				plan.countTool(child.raw, namespace)
			}
		} else {
			plan.countTool(item.raw, "")
		}
	}
	var changes []edit
	for _, item := range items {
		value, ok := object(item.raw)
		if !ok {
			continue
		}
		if isText(value["type"], "namespace") {
			name, _ := text(value["name"])
			if name != "collaboration" && name != "functions" {
				continue
			}
			tools := value["tools"]
			children, ok := array(tools.raw)
			if !ok {
				continue
			}
			var nested []edit
			for _, child := range children {
				projected := plan.waitTool(child.raw, name)
				if !bytes.Equal(projected, child.raw) {
					nested = append(nested, replace(child, projected))
				}
			}
			if len(nested) > 0 {
				changes = append(changes, replace(item, splice(item.raw, []edit{replace(tools, splice(tools.raw, nested))})))
			}
		} else {
			projected := plan.waitTool(item.raw, "")
			if !bytes.Equal(projected, item.raw) {
				changes = append(changes, replace(item, projected))
			}
		}
	}
	return splice(raw, changes), plan
}

func (plan *WaitPlan) countTool(raw []byte, namespace string) {
	value, ok := object(raw)
	if !ok || !isText(value["type"], "function") {
		return
	}
	name, ok := text(value["name"])
	if ok {
		plan.counts[toolKey{namespace: namespace, name: name}]++
	}
}

func (plan *WaitPlan) waitTool(raw []byte, namespace string) []byte {
	tool, ok := object(raw)
	if !ok || !isText(tool["type"], "function") {
		return raw
	}
	name, _ := text(tool["name"])
	var names []string
	if namespace == "collaboration" && name == "wait_agent" {
		names = []string{"timeout_ms"}
	} else if (namespace == "" || namespace == "functions") && name == "wait" {
		names = []string{"yield_time_ms", "max_tokens"}
	} else {
		return raw
	}
	parameters := tool["parameters"]
	params, ok := object(parameters.raw)
	if !ok || !isText(params["type"], "object") {
		return raw
	}
	properties := params["properties"]
	props, ok := object(properties.raw)
	if !ok {
		return raw
	}
	key := toolKey{namespace: namespace, name: name}
	if plan.counts[key] != 1 {
		return raw
	}
	plan.fields[key] = make(map[string]bool)
	var changes []edit
	for _, fieldName := range names {
		property, exists := props[fieldName]
		if !exists {
			continue
		}
		schema, ok := object(property.raw)
		if !ok || (!isText(schema["type"], "number") && !isText(schema["type"], "integer")) {
			continue
		}
		plan.fields[key][fieldName] = true
		if isText(schema["type"], "number") {
			changes = append(changes, replace(property, splice(property.raw, []edit{replace(schema["type"], []byte(`"integer"`))})))
		}
	}
	if len(changes) == 0 {
		return raw
	}
	newProperties := splice(properties.raw, changes)
	newParameters := splice(parameters.raw, []edit{replace(properties, newProperties)})
	return splice(raw, []edit{replace(parameters, newParameters)})
}

var integralDecimal = regexp.MustCompile(`^-?(0|[1-9][0-9]*)\.0+$`)
var unsignedIntegerString = regexp.MustCompile(`^"(0|[1-9][0-9]*)(\.0+)?"$`)

// NormalizeArguments accepts only complete JSON and converts a finite decimal
// integer representation. Only declared executor-wait numeric fields also
// accept the established quoted unsigned-integer representation. Other strings,
// exponent notation, fractions, unsafe JS integers, duplicate keys, nested values
// and unknown fields remain unchanged.
func (plan WaitPlan) NormalizeArguments(namespace, name, arguments string) (string, bool) {
	fields := plan.fields[toolKey{namespace: namespace, name: name}]
	if len(fields) == 0 || !uniqueJSON([]byte(arguments)) {
		return arguments, false
	}
	args, ok := object([]byte(arguments))
	if !ok {
		return arguments, false
	}
	agent := namespace == "collaboration" && name == "wait_agent"
	if agent && len(args) != 1 {
		return arguments, false
	}
	var changes []edit
	for key, value := range args {
		if (agent && key != "timeout_ms") || (!agent && key != "cell_id" && key != "yield_time_ms" && key != "max_tokens" && key != "terminate") {
			return arguments, false
		}
		if len(value.raw) == 0 || value.raw[0] == '{' || value.raw[0] == '[' {
			return arguments, false
		}
		if !fields[key] {
			continue
		}
		numeric := value.raw
		if !agent && unsignedIntegerString.Match(numeric) {
			numeric = numeric[1 : len(numeric)-1]
		} else if !integralDecimal.Match(numeric) {
			continue
		}
		integer := strings.SplitN(string(numeric), ".", 2)[0]
		if !agent && strings.HasPrefix(integer, "-") {
			continue
		}
		parsed, err := strconv.ParseInt(integer, 10, 64)
		if err != nil || parsed < -9007199254740991 || parsed > 9007199254740991 || (!agent && parsed < 0) {
			continue
		}
		changes = append(changes, replace(value, []byte(integer)))
	}
	if len(changes) == 0 {
		return arguments, false
	}
	return string(splice([]byte(arguments), changes)), true
}

// NormalizeCall requires a complete function_call in the declared namespace.
// This does not consume or concatenate streaming argument fragments.
func (plan WaitPlan) NormalizeCall(raw []byte) ([]byte, bool) {
	if !uniqueJSON(raw) {
		return raw, false
	}
	call, ok := object(raw)
	if !ok || !isText(call["type"], "function_call") {
		return raw, false
	}
	name, ok := text(call["name"])
	if !ok {
		return raw, false
	}
	namespace := ""
	if value, exists := call["namespace"]; exists {
		namespace, ok = text(value)
		if !ok {
			return raw, false
		}
	}
	arguments, ok := text(call["arguments"])
	if !ok {
		return raw, false
	}
	changed, applied := plan.NormalizeArguments(namespace, name, arguments)
	if !applied {
		return raw, false
	}
	encoded, _ := json.Marshal(changed)
	return splice(raw, []edit{replace(call["arguments"], encoded)}), true
}

// ProjectResponse covers complete non-streaming output arrays. A streaming
// integration must buffer and bind each call before it advertises this feature.
func (plan WaitPlan) ProjectResponse(raw []byte) ([]byte, int) {
	if !uniqueJSON(raw) {
		return raw, 0
	}
	root, ok := object(raw)
	if !ok {
		return raw, 0
	}
	output, exists := root["output"]
	if !exists {
		return raw, 0
	}
	items, ok := array(output.raw)
	if !ok {
		return raw, 0
	}
	var changes []edit
	for _, item := range items {
		if projected, applied := plan.NormalizeCall(item.raw); applied {
			changes = append(changes, replace(item, projected))
		}
	}
	if len(changes) == 0 {
		return raw, 0
	}
	return splice(raw, []edit{replace(output, splice(output.raw, changes))}), len(changes)
}
