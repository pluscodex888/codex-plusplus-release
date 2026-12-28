package serverassistant

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// ReadAccountInfo uses the assistant service credential, never the relay card's
// OAuth token or egress proxy. Returned quota uses the existing wham/usage shape.
func ReadAccountInfo(ctx context.Context, config CardConfig, kind string) (json.RawMessage, error) {
	if !config.Enabled || !validHandoffURL(config.URL) || (kind != "models" && kind != "quota") {
		return nil, errors.New("server_assistant_account_info_invalid_config")
	}
	token := strings.TrimSpace(os.Getenv(ForwardTokenEnv))
	if token == "" {
		token = strings.TrimSpace(os.Getenv(PCForwardTokenEnv))
	}
	if len(token) < 32 || strings.ContainsAny(token, "\r\n") {
		return nil, errors.New("server_assistant_not_configured")
	}
	endpoint, _ := url.Parse(normalizeHandoffURL(config.URL))
	if !strings.HasSuffix(endpoint.Path, defaultHandoffPath) {
		return nil, errors.New("server_assistant_account_info_invalid_path")
	}
	endpoint.Path = strings.TrimSuffix(endpoint.Path, defaultHandoffPath) + "/codexpp/server-assistant/account/" + kind
	endpoint.RawPath, endpoint.RawQuery, endpoint.Fragment = "", "", ""
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return nil, errors.New("server_assistant_account_info_request_failed")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	resp, err := assistantReplyClient.Do(req)
	if err != nil {
		return nil, errors.New("server_assistant_account_info_connect_failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New("server_assistant_account_info_upstream_rejected")
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, (1<<20)+1))
	if err != nil || len(body) > 1<<20 {
		return nil, errors.New("server_assistant_account_info_response_incomplete")
	}
	var payload struct {
		Source  string `json:"source"`
		Account struct {
			Owner string `json:"owner"`
		} `json:"account"`
		Models    []json.RawMessage `json:"models"`
		RateLimit json.RawMessage   `json:"rate_limit"`
	}
	if json.Unmarshal(body, &payload) != nil || payload.Source != "server_assistant_native" || payload.Account.Owner == "" ||
		(kind == "models" && payload.Models == nil) || (kind == "quota" && (len(payload.RateLimit) == 0 || string(payload.RateLimit) == "null")) {
		return nil, errors.New("server_assistant_account_info_response_invalid")
	}
	return body, nil
}
