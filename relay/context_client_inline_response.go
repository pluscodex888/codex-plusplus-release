package relay

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/contextcompact"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
)

// This collector implements the existing response transform interface and the
// settlement-ready methods used by its host. A successful Transform deliberately
// returns no bytes. The nonstream adapter must honor AwaitingSettlement instead
// of substituting its original response. Finish holds an accepted terminal for
// the host; every final host path must Release after actual settlement or Abort.
// This object grants neither billing confirmation nor model/tool dispatch.
type clientInlineResponseTransform struct {
	ctx                    context.Context
	ownerID                int
	scope                  contextcompact.ClientHistoryScope
	events                 [][]byte
	terminal               []byte
	stream                 bool
	started, ready, closed bool
	bytes, limit, count    int
	canPublish             func() bool
	allowPlain             bool // rebind transport observes completed ordinary output
	receipt                json.RawMessage
}

var _ relaycommon.ClientHistoryResponseTransform = (*clientInlineResponseTransform)(nil)

func newClientInlineResponseTransform(ctx context.Context, ownerID int, scope contextcompact.ClientHistoryScope) (*clientInlineResponseTransform, error) {
	if ctx == nil || ownerID <= 0 {
		return nil, contextcompact.ErrClientCycleConflict
	}
	// Reuse the pure reader's scope validation without accessing any body store,
	// key or permission database. The host has already authenticated this scope.
	if _, err := (contextcompact.Codec{}).ReadClientHistory(ownerID, scope, []contextcompact.Object{{"role": "user", "content": "scope validation"}}); err != nil {
		return nil, err
	}
	return &clientInlineResponseTransform{ctx: ctx, ownerID: ownerID, scope: scope, limit: clientBackfillEventBytes, count: clientBackfillEventCount}, nil
}

func (t *clientInlineResponseTransform) AwaitingSettlement() bool {
	return t != nil && t.ready && !t.closed
}

// PendingResponse is the exact normalized terminal observed at the adapter's
// publication boundary. Use these same bytes for CompleteCycle and Release's
// digest; a pre-normalization response from another observer is not equivalent.
func (t *clientInlineResponseTransform) PendingResponse() (raw []byte, stream bool, ready bool) {
	if !t.AwaitingSettlement() || t.ctx.Err() != nil {
		return nil, false, false
	}
	return append([]byte(nil), t.terminal...), t.stream, true
}

func (t *clientInlineResponseTransform) Transform(raw []byte, stream bool) ([][]byte, error) {
	if t == nil || t.closed {
		return [][]byte{raw}, nil
	}
	if t.ctx.Err() != nil || t.started && t.stream != stream || t.ready || len(raw) > t.limit-t.bytes || len(t.events) >= t.count {
		out := t.Abort()
		return append(out, raw), errors.New("client_history_inline_collection_unavailable")
	}
	t.started, t.stream = true, stream
	t.events = append(t.events, append([]byte(nil), raw...))
	t.bytes += len(raw)
	response := raw
	if stream {
		var event map[string]json.RawMessage
		if common.DecodeJsonStrict(raw, &event) != nil || event == nil {
			return t.Abort(), errors.New("client_history_inline_event_invalid")
		}
		var kind string
		if common.Unmarshal(event["type"], &kind) != nil || kind == "" {
			return t.Abort(), errors.New("client_history_inline_event_invalid")
		}
		switch kind {
		case "error", "response.error", "response.failed", "response.incomplete":
			return t.Abort(), errors.New("client_history_inline_response_failed")
		case "response.completed", "response.done":
			response = event["response"]
		default:
			return nil, nil
		}
	}
	_, items, err := clientInlineTerminal(response)
	if err != nil {
		return t.Abort(), err
	}
	native := false
	for _, item := range items {
		if item["type"] == "compaction" {
			native = true
			break
		}
	}
	if !native && !t.allowPlain {
		// Below the inline threshold: this is a normal answer, not a failed
		// compaction or a reason to buy an additional standalone model call.
		return t.Abort(), nil
	}
	t.terminal = append([]byte(nil), response...)
	t.ready = true
	return nil, nil
}

// Finish is an adapter EOF boundary, not a settlement receipt. An actual
// successful terminal is held until the host explicitly Release/Abort calls.
func (t *clientInlineResponseTransform) Finish() [][]byte {
	if t == nil || t.closed {
		return nil
	}
	if t.ready && t.ctx.Err() == nil {
		return nil
	}
	return t.Abort()
}

// Abort is idempotent and preserves every original byte already consumed.
// After aborting, any further provider events pass through unchanged.
func (t *clientInlineResponseTransform) Abort() [][]byte {
	if t == nil || t.closed {
		return nil
	}
	out := t.events
	t.events, t.terminal = nil, nil
	t.bytes, t.ready, t.closed = 0, false, true
	return out
}

// Release is called only by the host after actual ordinary settlement and
// accepted-attempt checks. packet must be that same terminal's validated v5
// result. Any optional publication error returns the ORIGINAL output, including
// native checkpoints; it never asks the host to replay the model or its tools.
func (t *clientInlineResponseTransform) Release(packet contextcompact.Object, acceptedResponseSHA string) ([][]byte, error) {
	return t.release(packet, acceptedResponseSHA, false)
}

// ReleaseCommon additionally preserves the no-checkpoint fallback when the
// complete packet plus ordinary response exceeds the publication bound. Only
// the host's independently verified common coverage may use this entry point.
func (t *clientInlineResponseTransform) ReleaseCommon(packet contextcompact.Object, acceptedResponseSHA string) ([][]byte, error) {
	return t.release(packet, acceptedResponseSHA, true)
}

func (t *clientInlineResponseTransform) release(packet contextcompact.Object, acceptedResponseSHA string, readableFallback bool) ([][]byte, error) {
	if t == nil || t.closed {
		return nil, nil
	}
	sum := sha256.Sum256(t.terminal)
	if !t.ready || t.ctx.Err() != nil || !contextcompact.IsClientCycle(packet) || acceptedResponseSHA != hex.EncodeToString(sum[:]) {
		return t.Abort(), errors.New("client_history_inline_release_unavailable")
	}
	projection, err := newClientBackfillResponseTransform(t.ownerID, t.scope, packet)
	if err != nil {
		if readableFallback {
			return t.ReleaseReadable(acceptedResponseSHA)
		}
		return t.Abort(), err
	}
	projection.receipt = t.receipt
	_, items, err := clientInlineTerminal(t.terminal)
	if err != nil {
		return t.Abort(), err
	}
	var out [][]byte
	if t.stream {
		projection.events, err = t.readableEvents(items)
		if err == nil {
			out, err = projection.completedEvents()
		}
	} else {
		var filtered, updated []byte
		filtered, err = clientInlineReadableResponse(t.terminal)
		if err == nil {
			updated, err = projection.response(filtered, true)
		}
		if err == nil {
			out = [][]byte{updated}
		}
	}
	if err != nil {
		if readableFallback {
			return t.ReleaseReadable(acceptedResponseSHA)
		}
		return t.Abort(), err
	}
	if t.ctx.Err() != nil || t.canPublish != nil && !t.canPublish() {
		return t.Abort(), errors.New("client_history_inline_publish_unavailable")
	}
	t.events, t.terminal = nil, nil
	t.bytes, t.ready, t.closed = 0, false, true
	return out, nil
}

// ReleaseReadable is the capacity fallback after the host has separately
// proved full readable source/output coverage and ordinary settlement. It
// publishes no replacement checkpoint and makes no compression-success claim.
func (t *clientInlineResponseTransform) ReleaseReadable(acceptedResponseSHA string) ([][]byte, error) {
	if t == nil || t.closed {
		return nil, nil
	}
	sum := sha256.Sum256(t.terminal)
	if !t.ready || t.ctx.Err() != nil || acceptedResponseSHA != hex.EncodeToString(sum[:]) {
		return t.Abort(), errors.New("client_history_inline_release_unavailable")
	}
	_, items, err := clientInlineTerminal(t.terminal)
	if err != nil {
		return t.Abort(), err
	}
	var out [][]byte
	if t.stream {
		out, err = t.readableEvents(items)
		// Removing checkpoint events leaves sequence gaps; retain the existing
		// item indexes while numbering the delivered events once in order.
		for i, raw := range out {
			var event map[string]json.RawMessage
			if err != nil || common.DecodeJsonStrict(raw, &event) != nil {
				return t.Abort(), errors.New("client_history_inline_event_invalid")
			}
			event["sequence_number"] = []byte(strconv.Itoa(i))
			out[i], err = common.Marshal(event)
		}
	} else {
		var filtered []byte
		filtered, err = clientInlineReadableResponse(t.terminal)
		out = [][]byte{filtered}
	}
	if err != nil {
		return t.Abort(), err
	}
	if t.ctx.Err() != nil || t.canPublish != nil && !t.canPublish() {
		return t.Abort(), errors.New("client_history_inline_publish_unavailable")
	}
	t.events, t.terminal = nil, nil
	t.bytes, t.ready, t.closed = 0, false, true
	return out, nil
}

func clientInlineTerminal(raw []byte) (map[string]json.RawMessage, []contextcompact.Object, error) {
	var response map[string]json.RawMessage
	var object, status string
	var items []contextcompact.Object
	if common.DecodeJsonStrict(raw, &response) != nil || response == nil || common.Unmarshal(response["object"], &object) != nil || object != "response" ||
		common.Unmarshal(response["status"], &status) != nil || status != "completed" || common.DecodeJsonStrict(response["output"], &items) != nil || items == nil || len(items) > 32768 {
		return nil, nil, errors.New("client_history_inline_terminal_invalid")
	}
	for _, key := range []string{"error", "incomplete_details"} {
		if value := response[key]; len(value) > 0 && !bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			return nil, nil, errors.New("client_history_inline_terminal_failed")
		}
	}
	for _, item := range items {
		if len(item) == 0 {
			return nil, nil, errors.New("client_history_inline_output_invalid")
		}
	}
	return response, items, nil
}

// Remove only explicit native compaction items. All other original objects,
// including independent private reasoning, remain exact client output. The
// complete common projection and source coverage are the host parser's gate.
func clientInlineReadableResponse(raw []byte) ([]byte, error) {
	var response map[string]json.RawMessage
	var items []json.RawMessage
	if common.DecodeJsonStrict(raw, &response) != nil || response == nil || common.DecodeJsonStrict(response["output"], &items) != nil || items == nil {
		return nil, errors.New("client_history_inline_response_invalid")
	}
	kept := make([]json.RawMessage, 0, len(items))
	for _, rawItem := range items {
		var item map[string]json.RawMessage
		var kind string
		if common.DecodeJsonStrict(rawItem, &item) != nil || item == nil || common.Unmarshal(item["type"], &kind) != nil || kind == "" {
			return nil, errors.New("client_history_inline_output_invalid")
		}
		if kind != "compaction" {
			kept = append(kept, rawItem)
		}
	}
	var err error
	response["output"], err = common.Marshal(kept)
	if err != nil {
		return nil, err
	}
	return common.Marshal(response)
}

// Final output positions, not opaque bytes or timing, define the removable
// checkpoint events. Unknown checkpoint delta protocols and contradictory tool
// events make the optional rewrite fail losslessly instead of guessing.
func (t *clientInlineResponseTransform) readableEvents(items []contextcompact.Object) ([][]byte, error) {
	indexes := make([]int, len(items))
	itemIDs := make(map[string]int)
	next := 0
	for index, item := range items {
		if id, ok := item["id"].(string); ok && id != "" {
			if _, exists := itemIDs[id]; exists {
				return nil, errors.New("client_history_inline_duplicate_output_id")
			}
			itemIDs[id] = index
		}
		indexes[index] = -1
		if item["type"] != "compaction" {
			indexes[index] = next
			next++
		}
	}
	out := make([][]byte, 0, len(t.events))
	for _, raw := range t.events {
		var event map[string]json.RawMessage
		var kind string
		if common.DecodeJsonStrict(raw, &event) != nil || event == nil || common.Unmarshal(event["type"], &kind) != nil {
			return nil, errors.New("client_history_inline_event_invalid")
		}
		index := -1
		if value, exists := event["output_index"]; exists {
			if common.Unmarshal(value, &index) != nil || index < 0 || index >= len(items) {
				return nil, errors.New("client_history_inline_event_index_invalid")
			}
		}
		var itemID string
		if value, exists := event["item_id"]; exists {
			if common.Unmarshal(value, &itemID) != nil || itemID == "" {
				return nil, errors.New("client_history_inline_event_identity_invalid")
			}
			if matched, exists := itemIDs[itemID]; exists {
				if index >= 0 && index != matched {
					return nil, errors.New("client_history_inline_event_identity_invalid")
				}
				if index < 0 {
					return nil, errors.New("client_history_inline_event_index_missing")
				}
			} else {
				return nil, errors.New("client_history_inline_event_identity_invalid")
			}
		}
		if value, exists := event["item"]; exists {
			var item contextcompact.Object
			if index < 0 || common.DecodeJsonStrict(value, &item) != nil || item == nil || item["type"] != items[index]["type"] {
				return nil, errors.New("client_history_inline_event_item_invalid")
			}
			if id, ok := item["id"].(string); ok && id != "" && id != items[index]["id"] {
				return nil, errors.New("client_history_inline_event_identity_invalid")
			}
		}
		if index >= 0 && indexes[index] < 0 {
			if kind != "response.output_item.added" && kind != "response.output_item.done" || len(event["item"]) == 0 {
				return nil, errors.New("client_history_inline_checkpoint_event_unknown")
			}
			for key := range event {
				if key != "type" && key != "sequence_number" && key != "output_index" && key != "item" {
					return nil, errors.New("client_history_inline_checkpoint_event_unknown")
				}
			}
			continue
		}
		if index >= 0 {
			event["output_index"] = []byte(strconv.Itoa(indexes[index]))
		}
		for _, key := range []string{"encrypted_content", "encrypted_reasoning"} {
			if _, exists := event[key]; exists {
				return nil, errors.New("client_history_inline_event_opaque")
			}
		}
		if response, exists := event["response"]; exists {
			filtered, err := clientInlineReadableResponse(response)
			if err != nil {
				return nil, err
			}
			event["response"] = filtered
		}
		encoded, err := common.Marshal(event)
		if err != nil {
			return nil, err
		}
		out = append(out, encoded)
	}
	return out, nil
}
