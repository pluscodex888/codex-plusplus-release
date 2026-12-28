package contextcompact

// Additional tool declarations are request control data, not conversation
// events. The existing provider boundary removes this exact item family. Apply
// the same separation before freezing client history, so the source does not
// claim that the provider received these declarations as historical messages.
// The caller has already cloned and bounded the entire incoming JSON; neither
// this view nor the final provider projection modifies the original request.
func clientHistoryDataItems(items []Object) ([]Object, error) {
	data := make([]Object, 0, len(items))
	for _, item := range items {
		if item["type"] != "additional_tools" {
			data = append(data, item)
			continue
		}
		for key := range item {
			if key != "type" && key != "id" && key != "role" && key != "tools" {
				return nil, ErrClientCycleConflict
			}
		}
		if item["role"] != "developer" {
			return nil, ErrClientCycleConflict
		}
		if id, exists := item["id"]; exists {
			if _, ok := id.(string); !ok {
				return nil, ErrClientCycleConflict
			}
		}
		tools, ok := item["tools"].([]any)
		if !ok || !clientHistoryToolDeclarations(tools, true) {
			return nil, ErrClientCycleConflict
		}
	}
	return data, nil
}

// Validate only protocol structure, without interpreting schema property names,
// descriptions or grammar text as history, authority or execution receipts.
// Namespaces are bounded to the one explicit layer emitted by the native client.
func clientHistoryToolDeclarations(tools []any, namespaceAllowed bool) bool {
	for _, value := range tools {
		tool, ok := value.(map[string]any)
		if !ok {
			return false
		}
		name, ok := tool["name"].(string)
		if !ok || name == "" {
			return false
		}
		if description, present := tool["description"]; present {
			if _, ok := description.(string); !ok {
				return false
			}
		}
		kind, _ := tool["type"].(string)
		for key := range tool {
			if key == "type" || key == "name" || key == "description" {
				continue
			}
			if kind == "namespace" && key == "tools" || kind == "function" && (key == "parameters" || key == "strict") || kind == "custom" && key == "format" {
				continue
			}
			return false
		}
		switch kind {
		case "namespace":
			children, ok := tool["tools"].([]any)
			if !namespaceAllowed || !ok || !clientHistoryToolDeclarations(children, false) {
				return false
			}
		case "function":
			if parameters, exists := tool["parameters"]; exists && parameters != nil {
				if _, ok := parameters.(map[string]any); !ok {
					return false
				}
			}
			if strict, exists := tool["strict"]; exists && strict != nil {
				if _, ok := strict.(bool); !ok {
					return false
				}
			}
		case "custom":
			if format, exists := tool["format"]; exists {
				if _, ok := format.(map[string]any); !ok {
					return false
				}
			}
		default:
			return false
		}
	}
	return true
}
