package answerclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"
)

type UserRoutingCall struct {
	ExternalUserID string            `json:"external_user_id"`
	Operation      string            `json:"operation"`
	Method         string            `json:"method"`
	SessionID      string            `json:"session_id"`
	SourceID       string            `json:"source_id"`
	Query          map[string]string `json:"query"`
	Payload        json.RawMessage   `json:"payload"`
	IdempotencyKey string            `json:"idempotency_key"`
}

func (c *Client) UserRouting(ctx context.Context, call UserRoutingCall) (int, []byte, error) {
	if c.legacyExchange || call.ExternalUserID == "" {
		return 0, nil, errors.New("routing identity unavailable")
	}
	body, err := json.Marshal(call)
	if err != nil || len(body) > 512<<10 {
		return 0, nil, errors.New("invalid routing request")
	}
	const path = "/answer/internal/bridge/v1/user-routing"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+path, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	timestamp, nonce := strconv.FormatInt(time.Now().Unix(), 10), randomHex(16)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Bridge-Timestamp", timestamp)
	req.Header.Set("X-Bridge-Nonce", nonce)
	req.Header.Set("X-Bridge-Signature", signature(http.MethodPost, path, timestamp, nonce, body, c.secret))
	response, err := c.httpClient.Do(req)
	if err != nil {
		return 0, nil, errors.New("routing upstream unavailable")
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, (2<<20)+1))
	if err != nil || len(raw) > 2<<20 {
		return 0, nil, errors.New("invalid routing response size")
	}
	var envelope struct {
		Version   string `json:"api_version"`
		RequestID string `json:"request_id"`
	}
	if json.Unmarshal(raw, &envelope) != nil || envelope.Version != "user-routing/v2" || envelope.RequestID == "" {
		return 0, nil, errors.New("invalid routing response")
	}
	return response.StatusCode, raw, nil
}
