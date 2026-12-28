package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/levelwire"
)

type ProxyRoutingSession struct {
	SessionID            string    `json:"session_id"`
	CardID               string    `json:"card_id"`
	Channel              string    `json:"channel"`
	Status               string    `json:"status"`
	BoundAt              time.Time `json:"bound_at"`
	LastMessageAt        time.Time `json:"last_message_at"`
	IdleTimeoutSeconds   int       `json:"idle_timeout_seconds"`
	IdleRemainingSeconds int64     `json:"idle_remaining_seconds"`
	LeaseVersion         string    `json:"lease_version"`
	AdmissionKind        string    `json:"admission_kind"`
	RequestCount         int64     `json:"request_count"`
}

type ProxyChannelCapacity struct {
	Active                    int      `json:"active"`
	Capacity                  *int     `json:"capacity"`
	Remaining                 *int     `json:"remaining"`
	Utilization               *float64 `json:"utilization"`
	MaxConcurrentPerCard      int      `json:"max_concurrent_sessions_per_card"`
	NewSessionsPerHourPerCard int      `json:"new_sessions_per_hour_per_card"`
}

type ProxyRoutingStatus struct {
	CredentialGroup         string                          `json:"credential_group"`
	VIPUsage                map[string]ProxyVIPChannelUsage `json:"vip_usage"`
	SessionSelectionEnabled bool                            `json:"session_selection_enabled"`
	MatchingEnabled         bool                            `json:"matching_enabled"`
	PolicyVersion           string                          `json:"policy_version"`
	ServerTime              time.Time                       `json:"server_time"`
	Sessions                []ProxyRoutingSession           `json:"sessions"`
	UserCapacity            struct {
		Active    int `json:"active"`
		Max       int `json:"max"`
		Remaining int `json:"remaining"`
	} `json:"user_capacity"`
	Channels     map[string]ProxyChannelCapacity `json:"channels"`
	LastDecision struct {
		Channel       string `json:"channel"`
		Fallback      bool   `json:"fallback"`
		Reason        string `json:"reason"`
		AdmissionKind string `json:"admission_kind"`
	} `json:"last_decision"`
}

type ProxyVIPChannelUsage struct {
	Active    int `json:"active"`
	Max       int `json:"max"`
	Remaining int `json:"remaining"`
	Sessions  []struct {
		SessionID string    `json:"session_id"`
		BoundAt   time.Time `json:"bound_at"`
	} `json:"sessions"`
}

// RoutingStatusError keeps a stable internal reason without exposing response
// bodies, addresses or signing material to callers or operational logs.
type RoutingStatusError struct {
	Reason string
	Status int
	Cause  error
}

func (e *RoutingStatusError) Error() string {
	if e.Status != 0 {
		return fmt.Sprintf("%s_%d", e.Reason, e.Status)
	}
	return e.Reason
}
func (e *RoutingStatusError) Unwrap() error { return e.Cause }

func RoutingStatusFailureReason(err error) string {
	if errors.Is(err, context.Canceled) {
		return "request_cancelled"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "request_deadline_exceeded"
	}
	var failure *RoutingStatusError
	if errors.As(err, &failure) {
		if failure.Status != 0 {
			return fmt.Sprintf("%s_%d", failure.Reason, failure.Status)
		}
		return failure.Reason
	}
	return "routing_status_internal_error"
}

// FetchUserRoutingStatus derives the user from the authenticated controller,
// never from URL parameters or client-supplied service identity headers.
func FetchUserRoutingStatus(ctx context.Context, view *model.UserLevelView, credentialGroup string) (ProxyRoutingStatus, error) {
	result := ProxyRoutingStatus{}
	if view == nil || view.UserID <= 0 {
		return result, &RoutingStatusError{Reason: "routing_user_required"}
	}
	base := strings.TrimRight(strings.TrimSpace(os.Getenv("CLI_PROXY_API_INTERNAL_URL")), "/")
	if base == "" {
		base = "http://cli-proxy-api:8317"
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/internal/v1/user-routing-status", nil)
	if err != nil {
		return result, &RoutingStatusError{Reason: "upstream_request_invalid", Cause: err}
	}
	request.Header.Set("X-Answer-User-ID", strconv.Itoa(view.UserID))
	request.Header.Set("X-Answer-User-Level", view.Level)
	request.Header.Set("X-Answer-User-Level-Business-Date", view.BusinessDate)
	request.Header.Set("X-Answer-User-Level-Score", strconv.Itoa(view.Score))
	request.Header.Set("X-Answer-User-Level-Input-Version", view.InputVersion)
	request.Header.Set("X-Answer-User-Level-Stale", strconv.FormatBool(view.Stale))
	request.Header.Set("X-Answer-User-Level-Expired", strconv.FormatBool(view.Expired))
	request.Header.Set("X-Answer-User-Level-Computed-At", strconv.FormatInt(view.ComputedAt, 10))
	if group := strings.ToLower(strings.TrimSpace(credentialGroup)); group != "" {
		request.Header.Set("X-AIO-Credential-Group", group)
	}
	key, err := levelwire.LoadKey()
	if err != nil {
		return result, &RoutingStatusError{Reason: "signing_key_unavailable", Cause: err}
	}
	request.Header.Set("X-Answer-Level-Method", request.Method)
	request.Header.Set("X-Answer-Level-Path", request.URL.EscapedPath())
	if err = levelwire.Sign(request.Header, key, time.Now()); err != nil {
		return result, &RoutingStatusError{Reason: "signing_failed", Cause: err}
	}
	client := &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Do(request)
	if err != nil {
		return result, &RoutingStatusError{Reason: "upstream_transport_error", Cause: err}
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return result, &RoutingStatusError{Reason: "upstream_http", Status: response.StatusCode}
	}
	if err = common.DecodeJson(io.LimitReader(response.Body, 2<<20), &result); err != nil {
		return result, &RoutingStatusError{Reason: "upstream_decode_error", Cause: err}
	}
	if result.Sessions == nil {
		result.Sessions = []ProxyRoutingSession{}
	}
	return result, nil
}
