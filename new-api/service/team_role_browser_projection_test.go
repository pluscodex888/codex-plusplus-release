package service

import (
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/responsescompat"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/sjson"
)

func TestTeamRoleBrowserProjectionRetainsFrozenToolAndHistoryAuthority(t *testing.T) {
	frozen := []byte(`{"model":"gpt-6-sol","instructions":"frozen role instructions","input":[{"type":"function_call","id":"fc_original","call_id":"call_original","name":"exec","arguments":"{\"path\":\"源码/文件.txt\"}"},{"type":"function_call_output","call_id":"call_original","output":"real receipt 中文"}],"tools":[{"type":"function","name":"exec","description":"Read exact project files","parameters":{"type":"object","properties":{"path":{"type":"string"}}}},{"type":"namespace","name":"files","tools":[{"type":"function","name":"read","parameters":{"type":"object"}}]}],"max_output_tokens":64,"reasoning":{"effort":"high"},"stream":false}`)
	original := append([]byte(nil), frozen...)
	observer := &TeamRoleRelay{Authorization: &TeamRoleRelayAuthorization{Task: model.TeamTask{Model: "gpt-6-sol", ReasoningEffort: "high"}, Request: frozen}}
	wire := responsescompat.ProjectBrowser(frozen)
	require.NotEqual(t, string(frozen), string(wire), "the actual API-key browser boundary changes exec guidance")
	require.NoError(t, observer.ValidateOutbound(wire))
	assert.Equal(t, original, observer.Authorization.Request, "projection must not mutate frozen authorization")
	for _, change := range []struct {
		name, path string
		value      any
	}{
		{"tool-name", "tools.0.name", "other_exec"},
		{"namespace", "tools.1.name", "other_files"},
		{"tool-parameter-schema", "tools.0.parameters.properties.path.type", "number"},
		{"description", "tools.0.description", "arbitrary different tool contract"},
		{"call-arguments", "input.0.arguments", `{"path":"different.txt"}`},
		{"call-identity", "input.0.call_id", "different_call"},
		{"receipt-identity", "input.1.call_id", "different_call"},
		{"receipt-body", "input.1.output", "invented receipt"},
		{"instructions", "instructions", "different instructions"},
		{"model", "model", "other-model"},
		{"budget", "max_output_tokens", 65},
		{"reasoning", "reasoning.effort", "low"},
		{"stream", "stream", true},
	} {
		t.Run(change.name, func(t *testing.T) {
			changed, err := sjson.SetBytes(wire, change.path, change.value)
			require.NoError(t, err)
			require.Error(t, observer.ValidateOutbound(changed))
			assert.Equal(t, original, observer.Authorization.Request)
		})
	}
}
