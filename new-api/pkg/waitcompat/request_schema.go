// Request-only codec synchronized from CPA clientcompat; see the shared wait-request-v1 fixtures.
package waitcompat

import "bytes"

// WaitRequestProjection describes only this request's declared tool schemas.
// Accepted does not retire response normalization or establish tool execution,
// transport delivery, authentication, model selection or capability authority.
type WaitRequestProjection struct {
	Body         []byte
	Accepted     bool
	Changed      bool
	Reason       string
	Declarations int
	Fields       int
}

// ProjectWaitRequest changes only declared wait numeric schemas in an ordinary
// Responses delivery copy. It never changes input, prior calls, results or user
// instructions. An ambiguous declaration declines the entire projection, so a
// receipt cannot conceal a partly supported request. Callers retain the exact
// original and independently derive each physical attempt from it.
func ProjectWaitRequest(original []byte) WaitRequestProjection {
	result := WaitRequestProjection{Body: original, Reason: "unsupported_document"}
	if !uniqueJSON(original) {
		return result
	}
	root, ok := object(original)
	if !ok {
		return result
	}
	_, input := root["input"]
	_, previous := root["previous_response_id"]
	if _, chat := root["messages"]; chat || (!input && !previous) {
		result.Reason = "unsupported_request_shape"
		return result
	}
	if _, trigger := root["compaction_trigger"]; trigger {
		result.Reason = "internal_compaction"
		return result
	}
	if items, arrayOK := array(root["input"].raw); arrayOK {
		for _, item := range items {
			entry, objectOK := object(item.raw)
			if objectOK && isText(entry["type"], "compaction_trigger") {
				result.Reason = "internal_compaction"
				return result
			}
		}
	}
	tools, present := root["tools"]
	if !present {
		result.Reason = "no_wait_declarations"
		return result
	}
	if _, valid := array(tools.raw); !valid {
		result.Reason = "unsupported_tools"
		return result
	}
	projectedTools, plan := planWaitTools(tools.raw)
	declarations, fields := 0, 0
	for key, count := range plan.counts {
		if !((key.namespace == "collaboration" && key.name == "wait_agent") ||
			((key.namespace == "functions" || key.namespace == "") && key.name == "wait")) {
			continue
		}
		if count != 1 || len(plan.fields[key]) == 0 {
			result.Reason = "unsupported_wait_declaration"
			return result
		}
		declarations++
		fields += len(plan.fields[key])
	}
	if declarations == 0 {
		result.Reason = "no_wait_declarations"
		return result
	}
	result.Declarations, result.Fields = declarations, fields
	result.Body = splice(original, []edit{replace(tools, projectedTools)})
	result.Accepted = true
	result.Changed = !bytes.Equal(original, result.Body)
	result.Reason = "schema_checked"
	if result.Changed {
		result.Reason = "schema_projected"
	}
	return result
}
