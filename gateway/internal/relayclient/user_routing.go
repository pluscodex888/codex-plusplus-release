package relayclient

import (
	"context"
	"strings"
	"unicode/utf8"
)

type codexSessionIDContextKey struct{}

// This is the real app-server thread identity, separate from the transport session.
func WithCodexSessionID(ctx context.Context, value string) context.Context {
	if len(value) == 0 || len(value) > 128 || !utf8.ValidString(value) || strings.TrimSpace(value) != value || strings.ContainsAny(value, "/\\?#\x00\r\n") {
		value = ""
	}
	return context.WithValue(ctx, codexSessionIDContextKey{}, value)
}
