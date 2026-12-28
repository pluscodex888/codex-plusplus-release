package clienttools

import (
	"fmt"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// CustomCallItemID changes an adapter-created function item's protocol identity,
// never the call_id that binds a real tool execution to its receipt.
func CustomCallItemID(id, callID string) string {
	if strings.HasPrefix(id, "ctc_") {
		return id
	}
	if strings.HasPrefix(id, "fc_") {
		return "ctc_" + strings.TrimPrefix(id, "fc_")
	}
	if id == "" && callID != "" {
		return "ctc_" + callID
	}
	return id
}

// ProjectLegacyCustomItemIDs repairs only the known fc_<call_id> adapter defect
// on the derived Responses input. Canonical bytes and call/output IDs are kept.
// Referenced item identities follow the same mapping, but unbound references
// and provider-owned or ordinary function IDs are left untouched.
func ProjectLegacyCustomItemIDs(body []byte) []byte {
	items := gjson.GetBytes(body, "input").Array()
	mapping := map[string]string{}
	for index, item := range items {
		id, callID := item.Get("id").String(), item.Get("call_id").String()
		if item.Get("type").String() != "custom_tool_call" || callID == "" || id != "fc_"+callID {
			continue
		}
		next := CustomCallItemID(id, callID)
		if updated, err := sjson.SetBytes(body, fmt.Sprintf("input.%d.id", index), next); err == nil {
			body = updated
			mapping[id] = next
		}
	}
	for index, item := range items {
		if item.Get("type").String() != "item_reference" {
			continue
		}
		if next, ok := mapping[item.Get("id").String()]; ok {
			if updated, err := sjson.SetBytes(body, fmt.Sprintf("input.%d.id", index), next); err == nil {
				body = updated
			}
		}
	}
	return body
}
