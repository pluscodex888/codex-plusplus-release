package contextcompact

import (
	"encoding/json"
	"math"
)

// Native clients annotate plain assistant text with transport bookkeeping.
// Only the observed shape is eligible for summarization. Unknown metadata or
// a semantic content kind remains an exact protected item. These fields never
// grant source coverage or permission, and remain part of the frozen digest.
func clientAssistantTransportMetadata(value any) bool {
	meta, ok := value.(map[string]any)
	if !ok || len(meta) == 0 {
		return false
	}
	turn, ok := meta["turn_id"].(string)
	if !ok || turn == "" || len(turn) > 256 {
		return false
	}
	for name, field := range meta {
		switch name {
		case "turn_id":
		case "create_time":
			stamp, ok := field.(float64)
			if number, exact := field.(json.Number); exact {
				var err error
				stamp, err = number.Float64()
				ok = err == nil
			}
			if !ok || math.IsNaN(stamp) || math.IsInf(stamp, 0) || stamp < 0 {
				return false
			}
		case "content_item_kinds":
			kinds, ok := field.([]any)
			if !ok || len(kinds) == 0 || len(kinds) > 32 {
				return false
			}
			for _, kind := range kinds {
				if kind != "unknown" {
					return false
				}
			}
		default:
			return false
		}
	}
	return true
}
