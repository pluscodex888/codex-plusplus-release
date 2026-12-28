package poolproof

import "encoding/json"

// nativeFailureStatus classifies only explicit original error codes/statuses.
// It never searches messages or returns/rewrites a synthesized HTTP status.
func nativeFailureStatus(raw []byte) int {
	var envelope struct {
		Type       string          `json:"type"`
		Status     json.RawMessage `json:"status"`
		StatusCode int             `json:"status_code"`
		Error      json.RawMessage `json:"error"`
		Response   *struct {
			Error json.RawMessage `json:"error"`
		} `json:"response"`
	}
	if json.Unmarshal(raw, &envelope) != nil {
		return -1
	}
	errorBody := envelope.Error
	if len(errorBody) == 0 && envelope.Response != nil {
		errorBody = envelope.Response.Error
	}
	if len(errorBody) == 0 || string(errorBody) == "null" {
		return -1
	}
	if envelope.StatusCode >= 400 && envelope.StatusCode <= 599 {
		return envelope.StatusCode
	}
	var numeric int
	if json.Unmarshal(envelope.Status, &numeric) == nil && numeric >= 400 && numeric <= 599 {
		return numeric
	}
	var detail struct {
		Code       json.RawMessage `json:"code"`
		Type       string          `json:"type"`
		StatusCode int             `json:"status_code"`
		Status     json.RawMessage `json:"status"`
	}
	if json.Unmarshal(errorBody, &detail) != nil {
		return -1
	}
	if detail.StatusCode >= 400 && detail.StatusCode <= 599 {
		return detail.StatusCode
	}
	if json.Unmarshal(detail.Status, &numeric) == nil && numeric >= 400 && numeric <= 599 {
		return numeric
	}
	if json.Unmarshal(detail.Code, &numeric) == nil && numeric >= 400 && numeric <= 599 {
		return numeric
	}
	var code string
	_ = json.Unmarshal(detail.Code, &code)
	for _, value := range []string{code, detail.Type} {
		switch value {
		case "invalid_api_key", "authentication_error", "unauthorized":
			return 401
		case "permission_denied", "permission_error", "insufficient_permissions":
			return 403
		case "model_not_found":
			return 404
		case "rate_limit_exceeded", "rate_limit_error", "model_at_capacity":
			return 429
		case "server_error", "server_is_overloaded", "overloaded_error", "service_unavailable_error":
			return 503
		}
	}
	return -1
}
