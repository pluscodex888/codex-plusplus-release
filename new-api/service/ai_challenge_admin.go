package service

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
)

type AIChallengePrize struct {
	ID         int64  `json:"id"`
	Title      string `json:"title"`
	Multiplier int64  `json:"multiplier"`
	Weight     int64  `json:"weight"`
	Threshold  int64  `json:"threshold"`
}
type AIChallengeParameters struct {
	WaterRate int64              `json:"water_rate"`
	Pool      int64              `json:"pool"`
	Prizes    []AIChallengePrize `json:"prizes"`
}
type AIChallengeChange struct {
	RequestID    string                 `json:"request_id"`
	Version      int64                  `json:"version"`
	Action       string                 `json:"action"`
	Reason       string                 `json:"reason"`
	Status       *int64                 `json:"status,omitempty"`
	ExpectedPool *int64                 `json:"expected_pool,omitempty"`
	Parameters   *AIChallengeParameters `json:"parameters,omitempty"`
}

// This service never writes game tables through a second database connection.
// The game process owns round locks, validation, idempotency and the audit commit.
func AIChallengeAdmin(ctx context.Context, operation string, actor int, change *AIChallengeChange) (int, []byte, error) {
	method, path := http.MethodGet, "/admin/configuration"
	var body []byte
	var err error
	switch operation {
	case "read":
	case "history":
		path += "/history"
	case "write":
		if actor <= 0 || change == nil {
			return 0, nil, errors.New("invalid administrator identity")
		}
		method = http.MethodPost
		body, err = common.Marshal(struct {
			*AIChallengeChange
			Actor int `json:"actor"`
		}{change, actor})
		if err != nil {
			return 0, nil, err
		}
	default:
		return 0, nil, errors.New("invalid administration operation")
	}
	request, client, err := AIChallengeRequest(ctx, method, path, body)
	if err != nil {
		return 0, nil, err
	}
	response, err := client.Do(request)
	if err != nil {
		return 0, nil, errors.New("game administrator service unavailable; reuse the same request ID when retrying")
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, 1024*1024+1))
	if err != nil || len(raw) > 1024*1024 {
		return 0, nil, errors.New("invalid game administrator response")
	}
	var envelope struct {
		Success bool `json:"success"`
	}
	if common.Unmarshal(raw, &envelope) != nil {
		return 0, nil, errors.New("invalid game administrator response")
	}
	if response.StatusCode != 200 && response.StatusCode != 400 && response.StatusCode != 409 {
		return 0, nil, errors.New("game administrator service unavailable; reuse the same request ID when retrying")
	}
	return response.StatusCode, raw, nil
}

// AIChallengeRequest shares the configured internal endpoint and pinned service key.
func AIChallengeRequest(ctx context.Context, method, path string, body []byte) (*http.Request, *http.Client, error) {
	base, err := url.Parse(strings.TrimSpace(os.Getenv("AI_CHALLENGE_ADMIN_URL")))
	if err != nil || base.Host == "" || (base.Scheme != "http" && base.Scheme != "https") || base.User != nil || base.RawQuery != "" || base.Fragment != "" || (base.Path != "" && base.Path != "/") {
		return nil, nil, errors.New("AI challenge administration is not configured")
	}
	key, err := os.ReadFile(os.Getenv("AI_CHALLENGE_ADMIN_KEY_FILE"))
	if err != nil || len(bytes.TrimSpace(key)) < 32 {
		return nil, nil, errors.New("AI challenge administration is not configured")
	}
	base.Path = path
	request, err := http.NewRequestWithContext(ctx, method, base.String(), bytes.NewReader(body))
	if err != nil {
		return nil, nil, err
	}
	request.Header.Set("X-Carshow-Admin-Key", strings.TrimSpace(string(key)))
	request.Header.Set("Content-Type", "application/json")
	client := &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return request, client, nil
}
