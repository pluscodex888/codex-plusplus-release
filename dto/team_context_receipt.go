package dto

import (
	"encoding/json"
	"errors"
)

// TeamContextReceiptSnapshot is an explicit read of a committed context. The
// history is raw JSON, not a quoted JSON string, so the 2 MiB history budget
// also bounds the response without a second layer of string escaping.
type TeamContextReceiptSnapshot struct {
	TeamContextReceipt
	HistoryDigest string          `json:"history_digest"`
	History       json.RawMessage `json:"history"`
}

// ResponseJSON is explicit because MarshalJSON would still be compacted and
// HTML-escaped by the outer gin/json encoder. Callers must write these bytes
// directly so history_digest describes the actual received history bytes.
func (s TeamContextReceiptSnapshot) ResponseJSON() ([]byte, error) {
	if !json.Valid(s.History) {
		return nil, errors.New("invalid committed history JSON")
	}
	metadata, err := json.Marshal(s.TeamContextReceipt)
	if err != nil {
		return nil, err
	}
	digest, err := json.Marshal(s.HistoryDigest)
	if err != nil {
		return nil, err
	}
	body := append([]byte(`{"success":true,"data":`), metadata[:len(metadata)-1]...)
	body = append(body, []byte(`,"history_digest":`)...)
	body = append(body, digest...)
	body = append(body, []byte(`,"history":`)...)
	body = append(body, s.History...)
	return append(body, '}', '}'), nil
}
