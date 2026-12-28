package answerclient

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"answergata/internal/dohresolver"
)

// ExchangeError preserves the Answer HTTP status so callers can distinguish
// authentication rejection from an upstream service failure.
type ExchangeError struct {
	StatusCode int
}

func (e *ExchangeError) Error() string {
	return fmt.Sprintf("answer exchange rejected: status=%d", e.StatusCode)
}

func ExchangeStatus(err error) (int, bool) {
	var exchangeErr *ExchangeError
	if !errors.As(err, &exchangeErr) || exchangeErr.StatusCode < 400 || exchangeErr.StatusCode > 599 {
		return 0, false
	}
	return exchangeErr.StatusCode, true
}

type Identity struct {
	UserID          string `json:"user_id"`
	Email           string `json:"email"`
	RelayAPIBaseURL string `json:"relay_api_base_url"`
	RelayAPIKey     string `json:"relay_api_key"`
}

type DeviceRewardTicket struct {
	RewardTicket  string
	DeviceCluster string
}
type Client struct {
	baseURL, secret string
	legacyExchange  bool
	httpClient      *http.Client
}

func New(baseURL, secret string, legacyExchange bool) *Client {
	return &Client{strings.TrimRight(baseURL, "/"), secret, legacyExchange, &http.Client{Transport: dohresolver.NewHTTPTransport(nil), Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

func (c *Client) Exchange(ctx context.Context, accessToken, deviceID, clientVersion, platform string) (Identity, error) {
	if c.legacyExchange {
		return c.exchangeLegacy(ctx, accessToken)
	}
	body, _ := json.Marshal(map[string]string{"access_token": accessToken, "device_id": deviceID, "client_version": clientVersion, "platform": platform})
	path := "/answer/internal/bridge/v1/auth/exchange"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+path, bytes.NewReader(body))
	if err != nil {
		return Identity{}, err
	}
	timestamp := strconv.FormatInt(time.Now().Unix(), 10)
	nonce := randomHex(16)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Bridge-Timestamp", timestamp)
	req.Header.Set("X-Bridge-Nonce", nonce)
	req.Header.Set("X-Bridge-Signature", signature(http.MethodPost, path, timestamp, nonce, body, c.secret))
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return Identity{}, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode != http.StatusOK {
		return Identity{}, &ExchangeError{StatusCode: resp.StatusCode}
	}
	var result struct {
		Data Identity `json:"data"`
	}
	if err := json.Unmarshal(raw, &result); err != nil || result.Data.UserID == "" {
		return Identity{}, fmt.Errorf("invalid answer exchange response")
	}
	return result.Data, nil
}

func (c *Client) exchangeLegacy(ctx context.Context, accessToken string) (Identity, error) {
	path := "/answer/api/v1/relay/default-key"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+path, nil)
	if err != nil {
		return Identity{}, err
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(accessToken))
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return Identity{}, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode != http.StatusOK {
		return Identity{}, fmt.Errorf("legacy answer exchange rejected: status=%d", resp.StatusCode)
	}
	var result struct {
		Code int `json:"code"`
		Data struct {
			APIBaseURL string `json:"api_base_url"`
			APIKey     string `json:"api_key"`
		} `json:"data"`
	}
	// Answer's current response envelope uses HTTP 200 as the success code;
	// retain compatibility with the historical legacy envelope's code=0.
	if err := json.Unmarshal(raw, &result); err != nil || (result.Code != 0 && result.Code != http.StatusOK) || strings.TrimSpace(result.Data.APIKey) == "" {
		return Identity{}, fmt.Errorf("invalid legacy answer exchange response")
	}
	digest := sha256.Sum256([]byte(strings.TrimSpace(accessToken)))
	return Identity{UserID: hex.EncodeToString(digest[:16]), RelayAPIBaseURL: result.Data.APIBaseURL, RelayAPIKey: result.Data.APIKey}, nil
}

func (c *Client) DeviceRewardTicket(ctx context.Context, deviceToken, deviceCode, relayAPIKey string, attestation json.RawMessage, clientIP string) (int, []byte, DeviceRewardTicket, error) {
	body, err := json.Marshal(map[string]any{
		"device_code":        deviceCode,
		"relay_api_key":      relayAPIKey,
		"device_attestation": attestation,
	})
	if err != nil {
		return 0, nil, DeviceRewardTicket{}, err
	}
	path := "/answer/api/v1/codex-terminals/reward-ticket"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+path, bytes.NewReader(body))
	if err != nil {
		return 0, nil, DeviceRewardTicket{}, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(deviceToken))
	req.Header.Set("Content-Type", "application/json")
	if ip := net.ParseIP(strings.TrimSpace(clientIP)); ip != nil {
		req.Header.Set("X-Forwarded-For", ip.String())
		req.Header.Set("X-Real-IP", ip.String())
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return 0, nil, DeviceRewardTicket{}, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return resp.StatusCode, nil, DeviceRewardTicket{}, err
	}
	var result struct {
		Data struct {
			RewardTicket  string `json:"reward_ticket"`
			DeviceCluster string `json:"device_cluster"`
		} `json:"data"`
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp.StatusCode, raw, DeviceRewardTicket{}, nil
	}
	if err = json.Unmarshal(raw, &result); err != nil || strings.TrimSpace(result.Data.RewardTicket) == "" || len(strings.TrimSpace(result.Data.DeviceCluster)) != 64 {
		return resp.StatusCode, raw, DeviceRewardTicket{}, fmt.Errorf("invalid device reward ticket response")
	}
	return resp.StatusCode, raw, DeviceRewardTicket{RewardTicket: strings.TrimSpace(result.Data.RewardTicket), DeviceCluster: strings.TrimSpace(result.Data.DeviceCluster)}, nil
}

func signature(method, path, timestamp, nonce string, body []byte, secret string) string {
	digest := sha256.Sum256(body)
	base := strings.Join([]string{method, path, timestamp, nonce, hex.EncodeToString(digest[:])}, "\n")
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(base))
	return hex.EncodeToString(mac.Sum(nil))
}

func randomHex(size int) string {
	value := make([]byte, size)
	_, _ = rand.Read(value)
	return hex.EncodeToString(value)
}
