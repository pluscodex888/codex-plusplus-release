//go:build windows

package main

import (
	"encoding/json"
	"errors"
	"testing"
	"time"
)

func TestTeamRuntimePipeLeaderAccountingDrain(t *testing.T) {
	start := time.Unix(100, 0)
	t.Run("leader_signal_precedes_empty_job", func(t *testing.T) {
		var d teamRuntimeJobDrain
		if d.mustTerminate(start, true, 1) || d.mustTerminate(start.Add(10*time.Millisecond), true, 0) {
			t.Fatal("normal leader exit incorrectly marked terminated")
		}
	})
	t.Run("live_descendant_has_fixed_bound", func(t *testing.T) {
		var d teamRuntimeJobDrain
		if d.mustTerminate(start, true, 2) || d.mustTerminate(start.Add(49*time.Millisecond), true, 1) || !d.mustTerminate(start.Add(50*time.Millisecond), true, 1) {
			t.Fatal("owned descendant drain deadline changed")
		}
	})
	t.Run("live_leader_does_not_start_exit_grace", func(t *testing.T) {
		var d teamRuntimeJobDrain
		if d.mustTerminate(start, false, 1) || d.mustTerminate(start.Add(time.Hour), true, 1) || !d.mustTerminate(start.Add(time.Hour+50*time.Millisecond), true, 1) {
			t.Fatal("leader state was guessed")
		}
	})
}

func TestTeamRuntimeSharedJSONCompatibility(t *testing.T) {
	for _, raw := range []string{`{"value":1,"value":2}`, `{"value":1,"\u0076alue":2}`, `{"unknown":1}`, `{"value":1} {"value":2}`, "{\"value\":\"\xff\"}"} {
		var out struct { Value any `json:"value"` }
		if !errors.Is(decodeTeamVerificationStrict([]byte(raw), &out), errTeamVerificationProtocol) { t.Fatalf("invalid protocol accepted: %q", raw) }
	}
	var result json.RawMessage
	if err := decodeTeamVerificationStrict([]byte(`{"value":9007199254740993}`), &result); err != nil || string(result) != `{"value":9007199254740993}` { t.Fatal("integer source bytes changed", err, string(result)) }
	for _, raw := range []string{`"\udc26"`, `"\ud83d"`, `"\ud83d\u0041"`} { if teamFixedWriteUnicode([]byte(raw)) { t.Fatal("isolated surrogate accepted", raw) } }
	if !teamFixedWriteUnicode([]byte(`"\ud83d\udc26"`)) { t.Fatal("paired surrogate rejected") }
}
