package errorregression

import (
	"encoding/json"
	"strings"
)

// explicitUpstreamRateLimit recognizes only the structured provider envelope
// carried by a server-assistant upstream_http field. It never searches an
// arbitrary error message for words such as "limit" or "429".
func explicitUpstreamRateLimit(err error) bool {
	if err == nil || len(err.Error()) > 256<<10 {
		return false
	}
	raw := err.Error()
	for _, candidate := range append([]string{raw}, sseJSONCandidates(raw)...) {
		var value any
		if json.Unmarshal([]byte(candidate), &value) == nil && upstreamRateLimitValue(value) {
			return true
		}
	}
	return false
}

func sseJSONCandidates(raw string) []string {
	var out []string
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "data:") {
			if data := strings.TrimSpace(strings.TrimPrefix(line, "data:")); data != "" && data != "[DONE]" {
				out = append(out, data)
			}
		}
	}
	return out
}

func upstreamRateLimitValue(value any) bool {
	var walk func(any, bool) bool
	walk = func(current any, insideUpstreamHTTP bool) bool {
		switch item := current.(type) {
		case map[string]any:
			if upstream, ok := item["upstream_http"]; ok {
				if walk(upstream, true) {
					return true
				}
			}
			if insideUpstreamHTTP {
				if status, ok := item["status"].(float64); ok && status == 429 {
					return true
				}
				if body, ok := item["body"].(string); ok {
					var nested any
					if json.Unmarshal([]byte(body), &nested) == nil && providerUsageLimitValue(nested) {
						return true
					}
				}
			}
			for _, child := range item {
				if walk(child, insideUpstreamHTTP) {
					return true
				}
			}
		case []any:
			for _, child := range item {
				if walk(child, insideUpstreamHTTP) {
					return true
				}
			}
		}
		return false
	}
	return walk(value, false)
}

func providerUsageLimitValue(value any) bool {
	item, ok := value.(map[string]any)
	if !ok {
		return false
	}
	errValue, ok := item["error"].(map[string]any)
	if !ok {
		return false
	}
	return errValue["type"] == "usage_limit_reached" || errValue["code"] == "usage_limit_reached"
}
