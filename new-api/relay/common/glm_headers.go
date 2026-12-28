package common

import (
	"net/http"
	"strings"
)

// GLMResponseHeaders keeps protocol/correlation/rate-limit metadata, never
// provider cookies, credentials, hop-by-hop fields or stale payload lengths.
func GLMResponseHeaders(source http.Header) http.Header {
	blocked := map[string]bool{}
	for key, values := range source {
		if strings.EqualFold(key, "Connection") {
			for _, value := range values {
				for _, name := range strings.Split(value, ",") {
					blocked[http.CanonicalHeaderKey(strings.TrimSpace(name))] = true
				}
			}
		}
	}
	result := make(http.Header)
	for key, values := range source {
		name := http.CanonicalHeaderKey(key)
		if blocked[name] {
			continue
		}
		switch name {
		case "Content-Type", "Retry-After", "Request-Id", "X-Request-Id", "X-Oneapi-Request-Id", "Correlation-Id", "X-Correlation-Id",
			"X-Ratelimit-Limit", "X-Ratelimit-Remaining", "X-Ratelimit-Reset",
			"X-Ratelimit-Limit-Requests", "X-Ratelimit-Remaining-Requests", "X-Ratelimit-Reset-Requests",
			"X-Ratelimit-Limit-Tokens", "X-Ratelimit-Remaining-Tokens", "X-Ratelimit-Reset-Tokens":
			for _, value := range values {
				if !strings.ContainsAny(value, "\r\n\x00") {
					result.Add(name, value)
				}
			}
		}
	}
	return result
}
