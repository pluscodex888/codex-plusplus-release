package auth

import "strings"

// AuthExplicitlyExcludesModel checks only the operator's per-card exclusions.
// Registry catalogues, merged provider defaults and runtime failures remain
// advisory for score-based credentials and must not become card-wide stops.
func AuthExplicitlyExcludesModel(auth *Auth, model string) bool {
	if auth == nil || auth.Metadata == nil {
		return false
	}
	model = canonicalModelKey(model)
	if prefix := strings.TrimSpace(auth.Prefix); prefix != "" {
		model = strings.TrimPrefix(model, prefix+"/")
	}
	model = strings.ToLower(model)
	if model == "" {
		return false
	}
	raw, exists := auth.Metadata["excluded_models"]
	if !exists {
		raw = auth.Metadata["excluded-models"]
	}
	match := func(pattern string) bool {
		pattern = strings.ToLower(strings.TrimSpace(pattern))
		if pattern == "" {
			return false
		}
		parts := strings.Split(pattern, "*")
		if len(parts) == 1 {
			return pattern == model
		}
		rest := model
		if !strings.HasPrefix(rest, parts[0]) {
			return false
		}
		rest = rest[len(parts[0]):]
		for _, part := range parts[1 : len(parts)-1] {
			index := strings.Index(rest, part)
			if index < 0 {
				return false
			}
			rest = rest[index+len(part):]
		}
		return strings.HasSuffix(rest, parts[len(parts)-1])
	}
	switch values := raw.(type) {
	case []string:
		for _, value := range values {
			if match(value) {
				return true
			}
		}
	case []any:
		for _, value := range values {
			if pattern, ok := value.(string); ok && match(pattern) {
				return true
			}
		}
	}
	return false
}
