package serverweb

import (
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/common"
)

// ErrHistoryNotFound distinguishes expired/missing data from a storage outage.
var ErrHistoryNotFound = errors.New("server web history missing or expired")

// HistoryDrop keeps the removed value as a bounded credential-redacted diagnostic.
type HistoryDrop struct {
	Index  int                      `json:"input_index"`
	Type   string                   `json:"item_type"`
	ID     string                   `json:"item_id,omitempty"`
	Reason string                   `json:"reason"`
	Body   common.HistoryDiagnostic `json:"body"`
}

// RestoreHistory expands only gateway-owned receipts using a tenant-scoped
// loader. An unavailable or invalid history reference is dropped, not replayed
// or fabricated. Valid input and other providers' opaque items stay intact.
func RestoreHistory(req Object, load func(string) ([]Object, error), audit ...func(HistoryDrop)) (bool, error) {
	history := []any{}
	changed := false
	drop := func(index int, kind, id, reason, source string, value any) {
		changed = true
		if len(id) > 160 {
			id = id[:160]
		}
		event := HistoryDrop{Index: index, Type: kind, ID: id, Reason: reason}
		raw, err := common.Marshal(value)
		if err != nil {
			raw = nil
		}
		event.Body = common.NewHistoryDiagnostic(raw, source)
		for _, report := range audit {
			if report != nil {
				report(event)
			}
		}
	}
	read := func(id string) ([]Object, string) {
		if load == nil {
			return nil, "receipt_loader_unavailable"
		}
		receipt, err := load(id)
		if errors.Is(err, ErrHistoryNotFound) {
			return nil, "receipt_missing_or_expired"
		}
		if err != nil {
			return nil, "receipt_read_failed"
		}
		return receipt, ""
	}
	previous := str(req["previous_response_id"])
	if strings.HasPrefix(previous, "resp_newapi_") {
		prior, reason := read(previous)
		if reason == "" && len(prior) == 0 {
			reason = "response_history_empty"
		}
		if reason != "" {
			drop(-1, "previous_response_id", previous, reason, "previous_response_reference_receipt_unavailable", previous)
		} else {
			for index, item := range prior {
				if len(item) == 0 {
					drop(index, "stored_response_item", previous, "response_history_item_invalid", "stored_response_item", item)
					continue
				}
				history = append(history, item)
			}
			changed = true
		}
	}
	if text, ok := req["input"].(string); ok {
		history = append(history, Object{"role": "user", "content": text})
	} else {
		for index, value := range array(req["input"]) {
			item := object(value)
			id := str(item["id"])
			if item["type"] != "web_search_call" || !strings.HasPrefix(id, "ws_newapi_") {
				history = append(history, value)
				continue
			}
			receipt, reason := read(id)
			if reason == "" && (len(receipt) != 2 || !local(receipt[0]) || receipt[1]["type"] != "function_call_output" || str(receipt[0]["call_id"]) == "" || str(receipt[0]["call_id"]) != str(receipt[1]["call_id"])) {
				reason = "web_receipt_invalid"
			}
			if reason != "" {
				if reason == "web_receipt_invalid" {
					drop(index, "web_search_call", id, reason, "stored_web_receipt", receipt)
				} else {
					drop(index, "web_search_call", id, reason, "input_reference_receipt_unavailable", value)
				}
				continue
			}
			for _, entry := range receipt {
				history = append(history, entry)
			}
			changed = true
		}
	}
	if changed {
		req["input"] = history
		if strings.HasPrefix(previous, "resp_newapi_") {
			delete(req, "previous_response_id")
		}
	}
	return changed, nil
}
