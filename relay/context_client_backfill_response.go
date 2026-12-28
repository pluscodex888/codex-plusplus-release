package relay

import (
	"bytes"
	"encoding/json"
	"errors"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/contextcompact"
)

const clientBackfillEventBytes = 2 << 20
const clientBackfillEventCount = 4096

// This optional response projection buffers a bounded stream until its actual
// successful terminal. The first-token delay is intentional: a late provider
// checkpoint or failure must not leave an already-emitted mixed client window.
// Overflow, failure and EOF return the original events and disable projection.
// It never alters provider metering, executes tools or settles ordinary usage.
type clientBackfillResponseTransform struct {
	ownerID int
	scope   contextcompact.ClientHistoryScope
	packet  json.RawMessage
	receipt json.RawMessage
	events  [][]byte
	bytes   int
	limit   int
	count   int
	pass    bool
	done    bool
	// The host rechecks current metadata authority immediately before the
	// optional packet is published, after the ordinary request has completed.
	// It never authorizes or settles the ordinary response itself.
	canPublish func() bool
}

func newClientBackfillResponseTransform(ownerID int, scope contextcompact.ClientHistoryScope, packet contextcompact.Object) (*clientBackfillResponseTransform, error) {
	if ownerID <= 0 || !contextcompact.IsClientCycle(packet) {
		return nil, contextcompact.ErrClientCycleConflict
	}
	raw, err := common.Marshal(packet)
	if err != nil || len(raw) > clientHistoryInputMaxBytes {
		return nil, contextcompact.ErrClientCycleConflict
	}
	return &clientBackfillResponseTransform{ownerID: ownerID, scope: scope, packet: raw, limit: clientBackfillEventBytes, count: clientBackfillEventCount}, nil
}

// Transform always returns the bytes the caller must deliver, including when
// err reports an optional projection failure. Raw is one JSON response or one
// SSE data JSON, not a partial HTTP chunk. Every actual ordinary output, error
// and usage object remains present. The host MUST call Finish on stream exit.
func (t *clientBackfillResponseTransform) Transform(raw []byte, stream bool) ([][]byte, error) {
	if t == nil || t.pass || t.done {
		return [][]byte{raw}, nil
	}
	if !stream {
		t.done = true
		if len(raw) > t.limit {
			return [][]byte{raw}, errors.New("client_history_backfill_response_capacity")
		}
		updated, err := t.response(raw, true)
		if err != nil {
			return [][]byte{raw}, err
		}
		if t.canPublish != nil && !t.canPublish() {
			return [][]byte{raw}, errors.New("client_history_backfill_publish_unavailable")
		}
		return [][]byte{updated}, nil
	}
	if len(raw) > t.limit-t.bytes || len(t.events) >= t.count {
		out := t.Finish()
		return append(out, raw), errors.New("client_history_backfill_event_capacity")
	}
	t.events = append(t.events, append([]byte(nil), raw...))
	t.bytes += len(raw)
	var event map[string]json.RawMessage
	if common.DecodeJsonStrict(raw, &event) != nil || event == nil {
		return t.Finish(), errors.New("client_history_backfill_event_invalid")
	}
	var kind string
	if common.Unmarshal(event["type"], &kind) != nil || kind == "" {
		return t.Finish(), errors.New("client_history_backfill_event_invalid")
	}
	switch kind {
	case "error", "response.error", "response.failed", "response.incomplete":
		return t.Finish(), errors.New("client_history_backfill_response_failed")
	case "response.completed", "response.done":
		if _, err := t.response(event["response"], true); err != nil {
			return t.Finish(), err
		}
		out, err := t.completedEvents()
		if err != nil {
			return t.Finish(), err
		}
		if t.canPublish != nil && !t.canPublish() {
			return t.Finish(), errors.New("client_history_backfill_publish_unavailable")
		}
		t.events, t.bytes, t.done = nil, 0, true
		return out, nil
	default:
		return nil, nil
	}
}

// Finish is lossless even for missing terminal, client cancellation or adapter
// failure. After an early flush all later events pass through unchanged.
func (t *clientBackfillResponseTransform) Finish() [][]byte {
	if t == nil || t.done {
		return nil
	}
	out := t.events
	t.events, t.bytes, t.pass = nil, 0, true
	return out
}

// Validate only the readable current output, not provider-private history.
// ReadClientHistory here is a pure typed projection with no packet/key/store:
// a provider compaction or unknown opaque item disables this optional prefix.
func (t *clientBackfillResponseTransform) readableOutput(raw []byte) ([]json.RawMessage, error) {
	var items []json.RawMessage
	if common.DecodeJsonStrict(raw, &items) != nil || items == nil {
		return nil, errors.New("client_history_backfill_output_invalid")
	}
	if len(items) > 0 {
		var typed []contextcompact.Object
		if common.DecodeJsonStrict(raw, &typed) != nil {
			return nil, errors.New("client_history_backfill_output_invalid")
		}
		for _, item := range typed {
			if item["type"] == "compaction" || item["type"] == "compaction_trigger" {
				return nil, errors.New("client_history_backfill_native_output_requires_inline")
			}
		}
		if _, err := (contextcompact.Codec{}).ReadClientHistory(t.ownerID, t.scope, typed); err != nil {
			return nil, errors.New("client_history_backfill_output_gap")
		}
	}
	return items, nil
}

func (t *clientBackfillResponseTransform) response(raw []byte, terminal bool) ([]byte, error) {
	var response map[string]json.RawMessage
	if common.DecodeJsonStrict(raw, &response) != nil || response == nil {
		return nil, errors.New("client_history_backfill_response_invalid")
	}
	var object, status string
	if common.Unmarshal(response["object"], &object) != nil || object != "response" ||
		common.Unmarshal(response["status"], &status) != nil ||
		terminal && status != "completed" ||
		!terminal && status != "queued" && status != "in_progress" && status != "completed" {
		return nil, errors.New("client_history_backfill_response_incomplete")
	}
	if value := response["error"]; len(value) > 0 && !bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
		return nil, errors.New("client_history_backfill_response_failed")
	}
	items, err := t.readableOutput(response["output"])
	if err != nil {
		return nil, err
	}
	response["output"], err = common.Marshal(append([]json.RawMessage{t.packet}, items...))
	if err != nil {
		return nil, err
	}
	// Provider fields cannot substitute for this host's packet-bound receipt.
	delete(response, "aiot_client_history")
	if terminal && len(t.receipt) > 0 {
		response["aiot_client_history"] = t.receipt
	}
	encoded, err := common.Marshal(response)
	if err != nil || len(encoded) > clientHistoryInputMaxBytes {
		return nil, errors.New("client_history_backfill_response_capacity")
	}
	return encoded, nil
}

func (t *clientBackfillResponseTransform) completedEvents() ([][]byte, error) {
	out := make([][]byte, 0, len(t.events)+2)
	sequence, size, inserted := 0, 0, false
	emit := func(event map[string]json.RawMessage) error {
		event["sequence_number"] = []byte(strconv.Itoa(sequence))
		sequence++
		encoded, err := common.Marshal(event)
		if err != nil || len(encoded) > clientHistoryInputMaxBytes-size {
			return errors.New("client_history_backfill_response_capacity")
		}
		size += len(encoded)
		out = append(out, encoded)
		return nil
	}
	insert := func() error {
		for _, kind := range []string{"response.output_item.added", "response.output_item.done"} {
			kindJSON, err := common.Marshal(kind)
			if err != nil {
				return err
			}
			if err = emit(map[string]json.RawMessage{"type": kindJSON, "output_index": []byte("0"), "item": t.packet}); err != nil {
				return err
			}
		}
		inserted = true
		return nil
	}
	for _, raw := range t.events {
		var event map[string]json.RawMessage
		if common.DecodeJsonStrict(raw, &event) != nil || event == nil {
			return nil, errors.New("client_history_backfill_event_invalid")
		}
		var kind string
		if common.Unmarshal(event["type"], &kind) != nil {
			return nil, errors.New("client_history_backfill_event_invalid")
		}
		if !inserted && kind != "response.created" && kind != "response.in_progress" {
			if err := insert(); err != nil {
				return nil, err
			}
		}
		if rawIndex, exists := event["output_index"]; exists {
			var index int64
			if common.Unmarshal(rawIndex, &index) != nil || index < 0 || index >= 32768 {
				return nil, errors.New("client_history_backfill_output_index_invalid")
			}
			event["output_index"] = []byte(strconv.FormatInt(index+1, 10))
		}
		if item, exists := event["item"]; exists {
			if _, err := t.readableOutput(append(append([]byte{'['}, item...), ']')); err != nil {
				return nil, err
			}
		}
		if rawResponse, exists := event["response"]; exists {
			updated, err := t.response(rawResponse, kind == "response.completed" || kind == "response.done")
			if err != nil {
				return nil, err
			}
			event["response"] = updated
		}
		if err := emit(event); err != nil {
			return nil, err
		}
		if !inserted && kind == "response.created" {
			if err := insert(); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}
