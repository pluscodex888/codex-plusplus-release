package egress

import (
	"net/http"
	"strings"
)

// ApplyUserAgent keeps explicit values while excluding the intermediary's
// automatic Go default. It returns provenance, not a synthetic device identity.
func ApplyUserAgent(target, inbound http.Header, configured, fallback string) string {
	if target == nil {
		return "unknown"
	}
	if strings.TrimSpace(target.Get("User-Agent")) != "" {
		return "request"
	}
	if configured = strings.TrimSpace(configured); configured != "" {
		target.Set("User-Agent", configured)
		return "configuration"
	}
	value := strings.TrimSpace(inbound.Get("User-Agent"))
	if value != "" && value != "Go-http-client/1.1" && value != "Go-http-client/2.0" {
		target.Set("User-Agent", value)
		return "inbound"
	}
	target.Set("User-Agent", fallback)
	if value != "" {
		return "default_after_intermediary"
	}
	return "default"
}
