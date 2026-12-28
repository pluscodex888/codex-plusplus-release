package dto

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

func TestTeamVisualExecutionRefsExactWire(t *testing.T) {
	const valid = `[{"source_run_id":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","candidate_id":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","state_ids":["desktop","mobile"]}]`
	var refs TeamVisualDesignRefs
	require.NoError(t, common.Unmarshal([]byte(valid), &refs))
	raw, err := common.Marshal(refs)
	require.NoError(t, err)
	require.Equal(t, valid, string(raw))
	for name, raw := range map[string]string{
		"null": `null`, "empty": `[]`, "object": `{}`, "null_item": `[null]`,
		"missing":     `[{"source_run_id":"a","candidate_id":"b"}]`,
		"unknown":     strings.Replace(valid, `"state_ids":`, `"extra":1,"state_ids":`, 1),
		"alias":       strings.Replace(valid, `"source_run_id"`, `"Source_Run_ID"`, 1),
		"duplicate":   strings.Replace(valid, `"state_ids":`, `"state_ids":[],"state_ids":`, 1),
		"null_source": strings.Replace(valid, `"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"`, `null`, 1),
		"null_states": strings.Replace(valid, `["desktop","mobile"]`, `null`, 1),
		"null_state":  strings.Replace(valid, `"desktop"`, `null`, 1),
		"too_many":    `[` + strings.Repeat(valid[1:len(valid)-1]+`,`, 8) + valid[1:len(valid)-1] + `]`,
		"bytes":       strings.Replace(valid, `"desktop"`, `"`+strings.Repeat("x", 16384)+`"`, 1),
	} {
		t.Run(name, func(t *testing.T) {
			var got TeamVisualDesignRefs
			require.Error(t, common.Unmarshal([]byte(raw), &got))
		})
	}
}

func TestTeamVisualExecutionRefsLegacyWireOmitted(t *testing.T) {
	var task TeamPlannedTask
	require.NoError(t, common.Unmarshal([]byte(`{"task_key":"old"}`), &task))
	raw, err := common.Marshal(task)
	require.NoError(t, err)
	require.NotContains(t, string(raw), "visual_design_refs")
	for _, raw := range []string{`{"visual_design_refs":null}`, `{"visual_design_refs":[]}`} {
		require.Error(t, common.Unmarshal([]byte(raw), &task))
	}
}
