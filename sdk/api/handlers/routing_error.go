package handlers

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	coreauth "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/auth"
)

// ErrorResponseText keeps known local routing codes across HTTP, SSE and WS
// serialization. The scheduler has already made its retry/fallback decision;
// formatting must not turn a capacity refusal into a generic internal error.
// Unstructured text and original provider errors retain their existing path.
func ErrorResponseText(status int, err error) string {
	if err == nil || strings.TrimSpace(err.Error()) == "" {
		return http.StatusText(status)
	}
	var routing *coreauth.Error
	if status == http.StatusUnprocessableEntity && errors.As(err, &routing) && routing != nil && routing.Code == "context_compaction_common_required" {
		body, marshalErr := json.Marshal(ErrorResponse{Error: ErrorDetail{Code: routing.Code, Type: "compaction_handoff", Message: routing.Code}})
		if marshalErr == nil {
			return string(body)
		}
	}
	if status >= 500 && status <= 599 && errors.As(err, &routing) && routing != nil {
		switch routing.Code {
		case "NO_ROUTING_CAPACITY", "auth_not_found", "auth_unavailable", "ADMISSION_STORE_UNAVAILABLE", "USER_CONCURRENCY_DRAINING":
			body, marshalErr := json.Marshal(ErrorResponse{Error: ErrorDetail{
				Code: routing.Code, Type: "server_error", Message: err.Error(),
			}})
			if marshalErr == nil {
				return string(body)
			}
		}
	}
	return err.Error()
}
