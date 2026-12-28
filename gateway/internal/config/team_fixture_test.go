package config

import (
	"encoding/base64"
	"testing"
)

func setBaseEnv(t *testing.T) {
	t.Helper()
	key := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	t.Setenv("ANSWER_INTERNAL_BASE_URL", "https://answer.example.invalid")
	t.Setenv("ANSWER_BRIDGE_SECRET", key)
	t.Setenv("BRIDGE_CONTEXT_KEY", key)
	t.Setenv("RELAY_INTERNAL_BASE_URL", "https://relay.example.invalid")
	t.Setenv("TERMINAL_CONTROL_GRPC_ADDR", "127.0.0.1:24001")
	t.Setenv("TERMINAL_CONTROL_ALLOW_INSECURE", "true")
}
