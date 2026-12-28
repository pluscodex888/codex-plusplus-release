package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/levelwire"
)

// UserRoutingCall is carried only inside Answer's authenticated internal body.
// The public client cannot choose ExternalUserID or IsAdmin.
type UserRoutingCall struct {
	// Bound by the authenticated controller, never decoded from caller JSON.
	CredentialGroup string            `json:"-"`
	ExternalUserID  string            `json:"external_user_id"`
	Operation       string            `json:"operation"`
	Method          string            `json:"method"`
	SessionID       string            `json:"session_id"`
	SourceID        string            `json:"source_id"`
	Query           map[string]string `json:"query"`
	Payload         json.RawMessage   `json:"payload"`
	IdempotencyKey  string            `json:"idempotency_key"`
	IsAdmin         bool              `json:"is_admin"`
}

type UserRoutingEnvelope struct {
	Success    bool            `json:"success"`
	RequestID  string          `json:"request_id"`
	APIVersion string          `json:"api_version"`
	Data       json.RawMessage `json:"data"`
	Error      json.RawMessage `json:"error"`
}

func (call UserRoutingCall) ProxyPath() (string, error) {
	allowed := map[string]string{"capabilities": "GET", "me/level": "GET", "channels": "GET", "register": "POST", "options": "GET", "admissions": "POST", "status": "GET", "entries": "POST", "restore": "POST", "events": "GET"}
	method, exists := allowed[call.Operation]
	if strings.HasPrefix(call.Operation, "admin/") {
		if !call.IsAdmin {
			return "", errors.New("ADMIN_REQUIRED")
		}
		switch call.Operation {
		case "admin/policy", "admin/catalog":
			exists = call.Method == "GET" || call.Method == "PUT"
			method = call.Method
		case "admin/catalog/preview":
			exists = true
			method = "POST"
		}
	}
	if !exists || call.Method != method || call.SourceID != "managed-relay" {
		return "", errors.New("INVALID_ROUTING_OPERATION")
	}
	for key := range call.Query {
		if call.Operation != "events" || (key != "cursor" && key != "limit") {
			return "", errors.New("INVALID_ROUTING_QUERY")
		}
	}
	if call.Method == "GET" && len(call.Payload) > 0 && string(call.Payload) != "null" {
		return "", errors.New("INVALID_ROUTING_BODY")
	}
	operation := call.Operation
	switch operation {
	case "options", "admissions", "register", "status", "entries":
		if len(call.SessionID) == 0 || len(call.SessionID) > 128 || strings.ContainsAny(call.SessionID, "/\\?#\x00\r\n") {
			return "", errors.New("INVALID_ROUTING_SESSION")
		}
		if operation == "register" {
			operation = "sessions/register"
		} else {
			operation = "sessions/" + url.PathEscape(call.SessionID) + "/" + operation
		}
	case "restore":
		operation = "sessions/restore"
	}
	query := url.Values{}
	for key, value := range call.Query {
		query.Set(key, value)
	}
	path := "/internal/v2/user-routing/" + operation
	if len(query) > 0 {
		path += "?" + query.Encode()
	}
	return path, nil
}

func FetchUserRoutingV2(ctx context.Context, view *model.UserLevelView, call UserRoutingCall) (int, UserRoutingEnvelope, error) {
	var envelope UserRoutingEnvelope
	if view == nil || view.UserID <= 0 {
		return 0, envelope, errors.New("routing user is required")
	}
	path, err := call.ProxyPath()
	if err != nil {
		return 0, envelope, err
	}
	base := strings.TrimRight(strings.TrimSpace(os.Getenv("CLI_PROXY_API_INTERNAL_URL")), "/")
	if base == "" {
		base = "http://cli-proxy-api:8317"
	}
	body := []byte(call.Payload)
	if call.Method == http.MethodGet {
		body = nil
	}
	request, err := http.NewRequestWithContext(ctx, call.Method, base+path, bytes.NewReader(body))
	if err != nil {
		return 0, envelope, err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-Answer-User-ID", strconv.Itoa(view.UserID))
	request.Header.Set("X-Answer-User-Level", view.Level)
	request.Header.Set("X-Answer-User-Level-Business-Date", view.BusinessDate)
	request.Header.Set("X-Answer-User-Level-Score", strconv.Itoa(view.Score))
	request.Header.Set("X-Answer-User-Level-Input-Version", view.InputVersion)
	request.Header.Set("X-Answer-User-Level-Stale", strconv.FormatBool(view.Stale))
	request.Header.Set("X-Answer-User-Level-Expired", strconv.FormatBool(view.Expired))
	request.Header.Set("X-Answer-User-Level-Computed-At", strconv.FormatInt(view.ComputedAt, 10))
	request.Header.Set("X-Answer-Routing-Source-ID", call.SourceID)
	group := strings.ToLower(strings.TrimSpace(call.CredentialGroup))
	if group == "" {
		group = "default"
	}
	request.Header.Set("X-AIO-Credential-Group", group)
	request.Header.Set("Session_id", call.SessionID)
	request.Header.Set("Idempotency-Key", call.IdempotencyKey)
	if call.IsAdmin {
		request.Header.Set("X-Answer-Routing-Admin", "true")
	}
	key, err := levelwire.LoadKey()
	if err != nil {
		return 0, envelope, err
	}
	if err = levelwire.BindRequest(request, body); err != nil {
		return 0, envelope, err
	}
	if err = levelwire.Sign(request.Header, key, time.Now()); err != nil {
		return 0, envelope, err
	}
	client := &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Do(request)
	if err != nil {
		return 0, envelope, &RoutingStatusError{Reason: "upstream_transport_error", Cause: err}
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, (2<<20)+1))
	if err != nil {
		return 0, envelope, &RoutingStatusError{Reason: "upstream_body_read_failed", Cause: err}
	}
	if len(raw) > 2<<20 {
		return 0, envelope, &RoutingStatusError{Reason: "upstream_body_too_large"}
	}
	if err = common.Unmarshal(raw, &envelope); err != nil || envelope.APIVersion != "user-routing/v2" || envelope.RequestID == "" {
		return 0, envelope, &RoutingStatusError{Reason: "upstream_envelope_invalid", Status: response.StatusCode, Cause: err}
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 && response.StatusCode < 400 || response.StatusCode >= 500 {
		if response.StatusCode != 503 {
			return 0, envelope, &RoutingStatusError{Reason: "upstream_http", Status: response.StatusCode}
		}
	}
	if call.Operation == "me/level" && envelope.Success {
		var data map[string]any
		if err = common.Unmarshal(envelope.Data, &data); err != nil || data == nil {
			return 0, envelope, errors.New("invalid routing level response")
		}
		data["level_name"] = map[string]string{"A": "轻度低频用户", "C": "中重度用户", "D": "重度用户"}[view.Level]
		data["rank_position"] = nil
		if view.Rank > 0 && view.Rank <= 500 {
			data["rank_position"] = view.Rank
		}
		if policy, ok := data["policy"].(map[string]any); ok {
			policy["counting_mode"] = "distinct_vip_session"
		}
		envelope.Data, err = common.Marshal(data)
		if err != nil {
			return 0, envelope, err
		}
	}
	return response.StatusCode, envelope, nil
}
