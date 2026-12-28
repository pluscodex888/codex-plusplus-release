// Request-only codec synchronized from CPA clientcompat; see the shared wait-request-v1 fixtures.
package waitcompat

import "bytes"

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
