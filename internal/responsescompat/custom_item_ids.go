package responsescompat

import (
	"crypto/sha256"
	"fmt"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
	"strconv"
	"strings"
)

// CustomItemRepair records a local item-ID repair, never an execution call ID.
type CustomItemRepair struct {
	Index                      int
	Type, Original, Normalized string
}

// ProjectLegacyCustomItemIDs covers every legacy fc_* custom item, regardless
// of call_id spelling. References follow the same collision-safe mapping.
// Names, descriptions, parameters, call IDs and receipts remain untouched.
func ProjectLegacyCustomItemIDs(body []byte) ([]byte, []CustomItemRepair, error) {
	items := gjson.GetBytes(body, "input").Array()
	used := map[string]bool{}
	for _, item := range items {
		if id := item.Get("id"); id.Type == gjson.String {
			used[id.Str] = true
		}
	}
	mapping := map[string]string{}
	var repairs []CustomItemRepair
	for index, item := range items {
		id := item.Get("id")
		if item.Get("type").Str != "custom_tool_call" || id.Type != gjson.String || !strings.HasPrefix(id.Str, "fc_") {
			continue
		}
		next, exists := mapping[id.Str]
		if !exists {
			next = "ctc_" + strings.TrimPrefix(id.Str, "fc_")
			valid := len(next) > 4 && len(next) <= 64
			for _, c := range []byte(next) {
				if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
					valid = false
				}
			}
			if !valid {
				sum := sha256.Sum256([]byte(id.Str))
				next = fmt.Sprintf("ctc_%x", sum[:16])
			}
			for salt := 0; used[next]; salt++ {
				sum := sha256.Sum256([]byte("custom_tool_call" + "\x00" + id.Str + "\x00" + strconv.Itoa(salt)))
				next = fmt.Sprintf("ctc_%x", sum[:16])
			}
			mapping[id.Str], used[next] = next, true
		}
		repairs = append(repairs, CustomItemRepair{index, "custom_tool_call", id.Str, next})
	}
	for index, item := range items {
		if item.Get("type").Str == "item_reference" {
			if next, ok := mapping[item.Get("id").Str]; ok {
				repairs = append(repairs, CustomItemRepair{index, "item_reference", item.Get("id").Str, next})
			}
		}
	}
	if len(repairs) == 0 {
		return body, nil, nil
	}
	if err := validateJSONNoDuplicateObjectKeys(body); err != nil {
		return nil, nil, err
	}
	for _, repair := range repairs {
		var err error
		body, err = sjson.SetBytes(body, "input."+strconv.Itoa(repair.Index)+".id", repair.Normalized)
		if err != nil {
			return nil, nil, err
		}
	}
	return body, repairs, nil
}

// ProjectOfficialGPTCustomItemIDs repairs function calls carrying a legacy
// custom-item identity after a protocol conversion. Official function items
// require fc_*, while native custom calls and outputs retain ctc_*/ctco_* IDs.
// Only the derived outbound copy is changed. call_id, receipts, tool input,
// and the canonical source remain untouched.
func ProjectOfficialGPTCustomItemIDs(body []byte) ([]byte, error) {
	items := gjson.GetBytes(body, "input").Array()
	used := map[string]bool{}
	for _, item := range items {
		if id := item.Get("id"); id.Type == gjson.String {
			used[id.Str] = true
		}
	}
	mapping := map[string]string{}
	for _, item := range items {
		kind := item.Get("type").Str
		legacyPrefix := ""
		switch kind {
		case "function_call":
			legacyPrefix = "ctc_"
		case "function_call_output":
			legacyPrefix = "ctco_"
		}
		if id := item.Get("id"); legacyPrefix != "" && id.Type == gjson.String && strings.HasPrefix(id.Str, legacyPrefix) {
			if _, exists := mapping[id.Str]; exists {
				continue
			}
			next := "fc_" + strings.TrimPrefix(id.Str, legacyPrefix)
			if next == "fc_" || len(next) > 64 {
				sum := sha256.Sum256([]byte(id.Str))
				next = fmt.Sprintf("fc_%x", sum[:16])
			}
			for salt := 0; used[next]; salt++ {
				sum := sha256.Sum256([]byte("official-gpt\x00" + id.Str + "\x00" + strconv.Itoa(salt)))
				next = fmt.Sprintf("fc_%x", sum[:16])
			}
			mapping[id.Str] = next
			used[next] = true
		}
	}
	if len(mapping) == 0 {
		return body, nil
	}
	for index, item := range items {
		if kind := item.Get("type").Str; kind != "function_call" && kind != "function_call_output" && kind != "item_reference" {
			continue
		}
		if next, ok := mapping[item.Get("id").Str]; ok {
			var err error
			body, err = sjson.SetBytes(body, "input."+strconv.Itoa(index)+".id", next)
			if err != nil {
				return nil, err
			}
		}
	}
	return body, nil
}

// ProjectOfficialGPTImageItemIDs repairs image-generation item IDs on the
// derived request copy. Official Responses requires image_generation_call.id
// values to begin with `ig`; older relay/client history can carry the same
// item with a generic `call_` ID. Keep the original item, metadata, result,
// prompt and call_id untouched, changing only the protocol-required item ID.
// item_reference entries that point at the item are updated through the same
// collision-safe mapping.
func ProjectOfficialGPTImageItemIDs(body []byte) ([]byte, error) {
	items := gjson.GetBytes(body, "input").Array()
	used := map[string]bool{}
	for _, item := range items {
		if id := item.Get("id"); id.Type == gjson.String {
			used[id.Str] = true
		}
	}
	mapping := map[string]string{}
	for _, item := range items {
		if item.Get("type").Str != "image_generation_call" {
			continue
		}
		id := item.Get("id")
		if id.Type != gjson.String || validOfficialImageItemID(id.Str) {
			continue
		}
		if _, exists := mapping[id.Str]; exists {
			continue
		}
		next := "ig_" + strings.TrimPrefix(id.Str, "call_")
		if !validOfficialImageItemID(next) {
			sum := sha256.Sum256([]byte("image_generation_call\x00" + id.Str))
			next = fmt.Sprintf("ig_%x", sum[:16])
		}
		for salt := 0; used[next]; salt++ {
			sum := sha256.Sum256([]byte("image_generation_call\x00" + id.Str + "\x00" + strconv.Itoa(salt)))
			next = fmt.Sprintf("ig_%x", sum[:16])
		}
		mapping[id.Str] = next
		used[next] = true
	}
	if len(mapping) == 0 {
		return body, nil
	}
	for index, item := range items {
		kind := item.Get("type").Str
		if kind != "image_generation_call" && kind != "item_reference" {
			continue
		}
		if next, ok := mapping[item.Get("id").Str]; ok {
			var err error
			body, err = sjson.SetBytes(body, "input."+strconv.Itoa(index)+".id", next)
			if err != nil {
				return nil, err
			}
		}
	}
	return body, nil
}

func validOfficialImageItemID(id string) bool {
	if !strings.HasPrefix(id, "ig") || len(id) > 64 {
		return false
	}
	for _, c := range []byte(id) {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}
