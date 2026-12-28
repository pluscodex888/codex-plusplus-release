package nativehistory

import (
	"bytes"
	"context"
	"encoding/json"
)

// BindClientDualWebsocketCompaction binds the actual response.create frame to
// the already authenticated final-header selection. The only permitted change
// is the official compaction trigger and WebSocket envelope. It grants neither
// another send nor a different account, model, tool, instruction or input item.
func BindClientDualWebsocketCompaction(ctx context.Context, selected, frame []byte) error {
	if ctx == nil {
		return nil
	}
	a, _ := ctx.Value(clientDualAttemptKey{}).(*ClientDualAttempt)
	if a == nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	final := a.final
	a.final = nil
	if final == nil || final.meta.EndpointFamily != "codex-responses" || Digest(selected) != final.meta.PhysicalDeliverySHA256 || len(frame) > MaxBodyBytes || ctx.Err() != nil {
		return ErrClientDual
	}
	before, model, valid := clientDualResponseJSON(selected)
	var after map[string]json.RawMessage
	var kind string
	if !valid || decodeGapJSON(frame, &after) != nil || json.Unmarshal(after["type"], &kind) != nil || kind != "response.create" {
		return ErrClientDual
	}
	delete(after, "type")
	if !clientDualOnlyInputChanged(before, after) {
		return ErrClientDual
	}
	var original, actual []json.RawMessage
	if json.Unmarshal(before["input"], &original) != nil || json.Unmarshal(after["input"], &actual) != nil || len(original) == 0 || len(actual) != len(original)+1 {
		return ErrClientDual
	}
	for i := range original {
		if !bytes.Equal(bytes.TrimSpace(original[i]), bytes.TrimSpace(actual[i])) {
			return ErrClientDual
		}
	}
	var trigger map[string]json.RawMessage
	if decodeGapJSON(actual[len(original)], &trigger) != nil || len(trigger) != 1 || string(trigger["type"]) != `"compaction_trigger"` || model != final.meta.Model {
		return ErrClientDual
	}
	final.meta.PhysicalDeliverySHA256 = Digest(frame)
	final.meta.PhysicalInputSHA256 = Digest(after["input"])
	a.final = final
	return nil
}
