package clientcompat

import "bytes"

const (
	CapabilityVersion    = "aiot.server-compatibility.v1"
	WaitAdapter          = "wait_integer"
	CollaborationAdapter = "collaboration_history"
	AdapterVersion       = 1
)

// Policy must be selected for the actual physical destination. This package
// deliberately does not infer a target from the user's logical model name.
// These constants do not advertise that any runtime has installed this module.
type Policy struct {
	WaitIntegers         bool
	CollaborationHistory bool
}

type Change struct {
	Kind  string
	Index int
}

type Projection struct {
	Body    []byte
	Wait    WaitPlan
	Changes []Change
}

// ProjectRequest derives a delivery view without mutating source bytes. Invalid,
// ambiguous, unsupported and oversized documents remain exactly unchanged.
// No historical tool is executed or represented as a new completed operation.
func ProjectRequest(original []byte, policy Policy) Projection {
	result := Projection{Body: original}
	if (!policy.WaitIntegers && !policy.CollaborationHistory) || !uniqueJSON(original) {
		return result
	}
	root, ok := object(original)
	if !ok {
		return result
	}
	var changes []edit
	if policy.WaitIntegers {
		if tools, exists := root["tools"]; exists {
			projected, plan := planWaitTools(tools.raw)
			result.Wait = plan
			if !bytes.Equal(projected, tools.raw) {
				changes = append(changes, replace(tools, projected))
				result.Changes = append(result.Changes, Change{Kind: "wait_schema", Index: -1})
			}
		}
	}
	if policy.CollaborationHistory {
		if input, exists := root["input"]; exists {
			items, valid := array(input.raw)
			if valid {
				var edits []edit
				for index, item := range items {
					projected, kind := projectCollaborationItem(item.raw)
					if kind != "" {
						edits = append(edits, replace(item, projected))
						result.Changes = append(result.Changes, Change{Kind: kind, Index: index})
					}
				}
				if len(edits) > 0 {
					changes = append(changes, replace(input, splice(input.raw, edits)))
				}
			}
		}
	}
	result.Body = splice(original, changes)
	return result
}
