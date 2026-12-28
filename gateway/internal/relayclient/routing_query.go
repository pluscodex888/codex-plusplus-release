package relayclient

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
)

type RoutingQuery struct {
	Operation string            `json:"operation"`
	SessionID string            `json:"session_id,omitempty"`
	Query     map[string]string `json:"query,omitempty"`
	Payload   json.RawMessage   `json:"payload,omitempty"`
}

// RoutingQuery uses the authenticated session's relay key, never an Answer
// identity supplied in JSON. No fallback sends polling traffic through Answer.
func (c *Client) RoutingQuery(ctx context.Context, baseURL, apiKey string, query RoutingQuery) (int, []byte, error) {
	if baseURL == "" || apiKey == "" {
		return 0, nil, errors.New("routing relay credentials unavailable")
	}
	body, err := json.Marshal(query)
	if err != nil {
		return 0, nil, errors.New("invalid routing query")
	}
	request, err := c.request(ctx, http.MethodPost, endpoint(baseURL, "user-routing/query"), apiKey, body)
	if err != nil {
		return 0, nil, errors.New("invalid routing endpoint")
	}
	response, err := c.httpClient.Do(request)
	if err != nil {
		return 0, nil, errors.New("routing service unavailable")
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, (2<<20)+1))
	if err != nil || len(raw) > 2<<20 {
		return 0, nil, errors.New("invalid routing response size")
	}
	var envelope struct {
		APIVersion string `json:"api_version"`
		RequestID  string `json:"request_id"`
	}
	if json.Unmarshal(raw, &envelope) != nil || envelope.APIVersion != "user-routing/v2" || envelope.RequestID == "" || response.StatusCode < 200 || (response.StatusCode >= 300 && response.StatusCode < 400) {
		return 0, nil, errors.New("unsupported routing response")
	}
	return response.StatusCode, raw, nil
}
