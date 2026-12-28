package nodecontrolclient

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
	"net/http"
	"strconv"
	"strings"
	"time"

	"answergata/internal/dohresolver"
)

var ErrUnauthorized = errors.New("node control unauthorized")

type Client struct {
	baseURL, secret string
	httpClient      *http.Client
}
type Identity struct {
	SessionToken string `json:"session_token"`
	NodeID       int64  `json:"node_id"`
	NodeType     string `json:"node_type"`
	TokenHash    string `json:"token_hash"`
	TokenVersion int64  `json:"token_version"`
}
type RPCRequest struct {
	SessionToken string          `json:"session_token"`
	NodeID       int64           `json:"node_id"`
	NodeType     string          `json:"node_type"`
	TokenVersion int64           `json:"token_version"`
	ETag         string          `json:"etag,omitempty"`
	Payload      json.RawMessage `json:"payload,omitempty"`
}
type RPCResult struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	ETag    string          `json:"etag,omitempty"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

func New(baseURL, secret string) *Client {
	return &Client{baseURL: strings.TrimRight(baseURL, "/"), secret: secret, httpClient: &http.Client{Transport: dohresolver.NewHTTPTransport(nil), Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

func (c *Client) VerifyTicket(ctx context.Context, nodeID int64, nodeType, token string) (Identity, error) {
	body, _ := json.Marshal(map[string]any{"node_id": nodeID, "node_type": nodeType, "token": token})
	var identity Identity
	if err := c.call(ctx, "/answer/internal/node-control/v1/ticket/verify", body, &identity, 64<<10); err != nil {
		return Identity{}, err
	}
	if identity.SessionToken == "" || identity.NodeID != nodeID || identity.NodeType != nodeType || len(identity.TokenHash) != 64 {
		return Identity{}, fmt.Errorf("invalid node ticket verification response")
	}
	return identity, nil
}

func (c *Client) RPC(ctx context.Context, path string, request RPCRequest) (RPCResult, error) {
	body, err := json.Marshal(request)
	if err != nil {
		return RPCResult{}, err
	}
	var result RPCResult
	if err = c.call(ctx, path, body, &result, 512<<10); err != nil {
		return RPCResult{}, err
	}
	return result, nil
}

func (c *Client) call(ctx context.Context, path string, body []byte, target any, maxResponse int64) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	timestamp := strconv.FormatInt(time.Now().Unix(), 10)
	nonce := randomHex(16)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Node-Timestamp", timestamp)
	req.Header.Set("X-Node-Nonce", nonce)
	req.Header.Set("X-Node-Signature", signature(http.MethodPost, path, timestamp, nonce, body, c.secret))
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("node control request failed: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil {
		return err
	}
	if int64(len(raw)) > maxResponse {
		return fmt.Errorf("node control response too large")
	}
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusUnauthorized {
		return ErrUnauthorized
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("node control rejected: status=%d", resp.StatusCode)
	}
	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&envelope) != nil || decoder.Decode(&struct{}{}) != io.EOF || len(envelope.Data) == 0 {
		return fmt.Errorf("invalid node control response")
	}
	decoder = json.NewDecoder(bytes.NewReader(envelope.Data))
	decoder.DisallowUnknownFields()
	if decoder.Decode(target) != nil || decoder.Decode(&struct{}{}) != io.EOF {
		return fmt.Errorf("invalid node control data")
	}
	return nil
}

func signature(method, path, timestamp, nonce string, body []byte, secret string) string {
	digest := sha256.Sum256(body)
	base := strings.Join([]string{method, path, timestamp, nonce, hex.EncodeToString(digest[:])}, "\n")
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(base))
	return hex.EncodeToString(mac.Sum(nil))
}
func randomHex(size int) string {
	value := make([]byte, size)
	_, _ = rand.Read(value)
	return hex.EncodeToString(value)
}
