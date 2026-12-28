package glmthirdparty

import "encoding/json"

func hasVisibleConversation(items []map[string]json.RawMessage) bool {
	for _, item := range items {
		kind := rawString(item["type"])
		if (kind == "message" || kind == "") && rawPresent(item["content"]) {
			return true
		}
	}
	return false
}
