package terminalcontrol

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const answerConsumeTicketPath = "/answer/internal/terminal-control/v1/tickets/consume"

type Principal struct {
	OwnerUserID              string `json:"owner_user_id"`
	DeviceID                 string `json:"device_id"`
	ClientRole               string `json:"client_role"`
	AuthVersion              string `json:"auth_version"`
	OwnershipRevision        string `json:"ownership_revision"`
	CredentialVersion        string `json:"credential_version"`
	AuthorizationExpiresAtMS string `json:"authorization_expires_at_ms"`
	IdentityPublicKey        string `json:"identity_public_key"`
}

type AnswerClient struct {
	baseURL string
	key     []byte
	keyID   string
	client  *http.Client
}

func NewAnswerClient(cfg Config) *AnswerClient {
	return &AnswerClient{
		baseURL: cfg.AnswerBaseURL,
		key:     append([]byte(nil), cfg.AnswerHMACKey...),
		keyID:   cfg.AnswerHMACKeyID,
		client:  &http.Client{Timeout: 5 * time.Second},
	}
}

func (c *AnswerClient) ConsumeTicket(ctx context.Context, ticket string) (*Principal, error) {
	body, err := json.Marshal(map[string]string{"ticket": ticket})
	if err != nil {
		return nil, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+answerConsumeTicketPath, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	timestamp := strconv.FormatInt(time.Now().Unix(), 10)
	nonce, err := answerNonce()
	if err != nil {
		return nil, err
	}
	bodyDigest := sha256.Sum256(body)
	canonical := strings.Join([]string{
		http.MethodPost,
		answerConsumeTicketPath,
		timestamp,
		nonce,
		hex.EncodeToString(bodyDigest[:]),
	}, "\n")
	mac := hmac.New(sha256.New, c.key)
	_, _ = mac.Write([]byte(canonical))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")
	request.Header.Set("X-Terminal-Control-Caller", "terminal-control")
	request.Header.Set("X-Terminal-Control-Key-Id", c.keyID)
	request.Header.Set("X-Terminal-Control-Timestamp", timestamp)
	request.Header.Set("X-Terminal-Control-Nonce", nonce)
	request.Header.Set("X-Terminal-Control-Signature", base64.RawURLEncoding.EncodeToString(mac.Sum(nil)))
	response, err := c.client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	responseBody, err := io.ReadAll(io.LimitReader(response.Body, 16*1024))
	if err != nil {
		return nil, err
	}
	if response.StatusCode != http.StatusOK {
		ticketDigest := sha256.Sum256([]byte(ticket))
		slog.Warn(
			"Answer ticket consume rejected",
			"status", response.StatusCode,
			"ticket_bytes", len(ticket),
			"ticket_sha256_prefix", hex.EncodeToString(ticketDigest[:8]),
		)
		return nil, fmt.Errorf("Answer ticket rejected: status %d", response.StatusCode)
	}
	decoder := json.NewDecoder(bytes.NewReader(responseBody))
	decoder.DisallowUnknownFields()
	var principal Principal
	if decoder.Decode(&principal) != nil || decoder.Decode(&struct{}{}) != io.EOF ||
		principal.OwnerUserID == "" || principal.DeviceID == "" ||
		principal.IdentityPublicKey == "" ||
		(principal.ClientRole != "desktop" && principal.ClientRole != "mobile") {
		return nil, errors.New("Answer ticket response invalid")
	}
	return &principal, nil
}

func answerNonce() (string, error) {
	raw := make([]byte, 18)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}
