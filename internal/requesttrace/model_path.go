package requesttrace

import (
	"net/http"
	"strings"
)

// IsModelPost identifies the POST paths inspected by model-error diagnostics.
// A match does not register a route or authenticate a request: an invalid prefix
// can still produce a local 404 that needs the same correlation ID as its log.
func IsModelPost(method, path string) bool {
	if method != http.MethodPost {
		return false
	}
	for _, suffix := range []string{
		"/responses", "/responses/compact", "/chat/completions", "/messages",
		"/completions", ":generateContent", ":streamGenerateContent",
	} {
		if strings.HasSuffix(path, suffix) {
			return true
		}
	}
	return false
}
