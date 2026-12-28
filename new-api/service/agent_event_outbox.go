package service

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/bytedance/gopkg/util/gopool"
)

const (
	agentEventInternalPath    = "/api/internal/v1/events"
	agentEventWorkerInterval  = 2 * time.Second
	agentEventWorkerBatchSize = 10
	agentEventLeaseMargin     = 15 * time.Second
	agentEventResponseLimit   = 64 * 1024
	defaultAgentEventTimeout  = 5 * time.Second
)

var agentEventOutboxWorkerOnce sync.Once

type agentEventDeliveryConfig struct {
	Endpoint          string
	AppID             string
	KeyVersion        string
	HMACKey           []byte
	Timeout           time.Duration
	AllowInsecureHTTP bool
	Client            *http.Client
}

func StartAgentEventOutboxWorker() {
	agentEventOutboxWorkerOnce.Do(func() {
		if !common.IsMasterNode {
			return
		}
		config, enabled, err := agentEventDeliveryConfigFromEnvironment()
		if err != nil {
			logger.LogError(context.Background(), fmt.Sprintf("agent event outbox worker disabled: %v", err))
			return
		}
		if !enabled {
			return
		}
		workerKey, err := common.GenerateRandomCharsKey(20)
		if err != nil {
			logger.LogError(context.Background(), "agent event outbox worker could not allocate a worker id")
			return
		}
		workerID := "relay-agent-events-" + workerKey

		gopool.Go(func() {
			logger.LogInfo(context.Background(), "agent event outbox worker started")
			runAgentEventOutboxOnce(context.Background(), config, workerID)
			ticker := time.NewTicker(agentEventWorkerInterval)
			defer ticker.Stop()
			for range ticker.C {
				runAgentEventOutboxOnce(context.Background(), config, workerID)
			}
		})
	})
}

func runAgentEventOutboxOnce(ctx context.Context, config agentEventDeliveryConfig, workerID string) {
	rows, err := model.ClaimAgentEventOutbox(
		workerID,
		agentEventWorkerBatchSize,
		agentEventLeaseDuration(config.Timeout, agentEventWorkerBatchSize),
	)
	if err != nil {
		logger.LogError(ctx, fmt.Sprintf("agent event outbox claim failed: %v", err))
		return
	}
	for _, row := range rows {
		if row == nil {
			continue
		}
		if err := deliverAgentEvent(ctx, config, row.Payload); err != nil {
			if retryErr := model.MarkAgentEventOutboxRetry(row.ID, workerID, row.Attempts, err.Error()); retryErr != nil {
				logger.LogError(ctx, fmt.Sprintf("agent event outbox retry update failed: id=%d error=%v", row.ID, retryErr))
			}
			continue
		}
		if err := model.MarkAgentEventOutboxDelivered(row.ID, workerID); err != nil {
			// The remote side may already have accepted the stable event_id. A lost
			// local lease deliberately leaves the row retryable; the inbox dedupes it.
			logger.LogError(ctx, fmt.Sprintf("agent event outbox delivery acknowledgement failed: id=%d error=%v", row.ID, err))
		}
	}
}

func deliverAgentEvent(ctx context.Context, config agentEventDeliveryConfig, payload string) error {
	body := []byte(payload)
	if len(body) == 0 {
		return errors.New("agent event payload is empty")
	}
	timestamp := strconv.FormatInt(time.Now().Unix(), 10)
	nonce, err := common.GenerateRandomCharsKey(32)
	if err != nil {
		return errors.New("generate request nonce")
	}
	signature := signAgentEventRequest(http.MethodPost, agentEventInternalPath, timestamp, nonce, body, config.HMACKey)

	requestContext, cancel := context.WithTimeout(ctx, config.Timeout)
	defer cancel()
	request, err := http.NewRequestWithContext(requestContext, http.MethodPost, config.Endpoint, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("create agent event request: %w", err)
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-App-Id", config.AppID)
	request.Header.Set("X-Timestamp", timestamp)
	request.Header.Set("X-Nonce", nonce)
	request.Header.Set("X-Key-Version", config.KeyVersion)
	request.Header.Set("X-Signature", signature)

	client := agentEventHTTPClient(config.Client, config.Timeout)
	response, err := client.Do(request)
	if err != nil {
		return fmt.Errorf("send agent event: %w", err)
	}
	defer response.Body.Close()
	responseBody, readErr := io.ReadAll(io.LimitReader(response.Body, agentEventResponseLimit+1))
	if readErr != nil {
		return fmt.Errorf("read agent event response: %w", readErr)
	}
	if len(responseBody) > agentEventResponseLimit {
		return errors.New("agent event response exceeds limit")
	}
	if response.StatusCode != http.StatusOK && response.StatusCode != http.StatusAccepted {
		return fmt.Errorf("agent event endpoint returned HTTP %d", response.StatusCode)
	}
	return nil
}

func agentEventLeaseDuration(timeout time.Duration, batchSize int) time.Duration {
	if batchSize < 1 {
		batchSize = 1
	}
	if timeout < time.Second {
		timeout = time.Second
	}
	// Delivery is sequential. The first row's lease must cover every request in
	// the claimed batch plus database acknowledgement/retry updates.
	return time.Duration(batchSize)*timeout + agentEventLeaseMargin
}

func agentEventHTTPClient(base *http.Client, timeout time.Duration) *http.Client {
	client := &http.Client{}
	if base != nil {
		*client = *base
	}
	client.Timeout = timeout
	// Redirects can cross origins. Never forward the signed app/key headers to
	// a Location target; return the 3xx response so the strict status check
	// fails and the stable event is retried against the configured endpoint.
	client.CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
		return http.ErrUseLastResponse
	}
	return client
}

func signAgentEventRequest(method, canonicalPath, timestamp, nonce string, body, key []byte) string {
	bodyDigest := sha256.Sum256(body)
	canonical := strings.Join([]string{
		"v1",
		strings.ToUpper(method),
		canonicalPath,
		timestamp,
		nonce,
		hex.EncodeToString(bodyDigest[:]),
	}, "\n")
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(canonical))
	return hex.EncodeToString(mac.Sum(nil))
}

func agentEventDeliveryConfigFromEnvironment() (agentEventDeliveryConfig, bool, error) {
	endpoint := strings.TrimSpace(os.Getenv("RELAY_AGENT_EVENT_INTERNAL_URL"))
	appID := strings.TrimSpace(os.Getenv("RELAY_AGENT_EVENT_APP_ID"))
	keyVersion := strings.TrimSpace(os.Getenv("RELAY_AGENT_EVENT_KEY_VERSION"))
	inlineSecret := strings.TrimSpace(os.Getenv("RELAY_AGENT_EVENT_HMAC_KEY"))
	secretFile := strings.TrimSpace(os.Getenv("RELAY_AGENT_EVENT_HMAC_KEY_FILE"))
	rawAllowInsecureHTTP := strings.TrimSpace(os.Getenv("RELAY_AGENT_EVENT_ALLOW_INSECURE_HTTP"))
	allowInsecureHTTP := false
	if rawAllowInsecureHTTP != "" {
		parsedAllowInsecureHTTP, parseErr := strconv.ParseBool(rawAllowInsecureHTTP)
		if parseErr != nil {
			return agentEventDeliveryConfig{}, false, errors.New("RELAY_AGENT_EVENT_ALLOW_INSECURE_HTTP must be a boolean")
		}
		allowInsecureHTTP = parsedAllowInsecureHTTP
	}
	if endpoint == "" && appID == "" && keyVersion == "" && inlineSecret == "" && secretFile == "" && !allowInsecureHTTP {
		return agentEventDeliveryConfig{}, false, nil
	}
	if inlineSecret != "" && secretFile != "" {
		return agentEventDeliveryConfig{}, false, errors.New("only one relay agent event HMAC key source may be configured")
	}
	secretValue := inlineSecret
	if secretFile != "" {
		contents, err := os.ReadFile(secretFile)
		if err != nil {
			return agentEventDeliveryConfig{}, false, fmt.Errorf("read relay agent event HMAC key file: %w", err)
		}
		secretValue = strings.TrimSpace(string(contents))
	}
	key, err := decodeAgentEventSecret(secretValue)
	if err != nil {
		return agentEventDeliveryConfig{}, false, err
	}
	timeout := defaultAgentEventTimeout
	if rawTimeout := strings.TrimSpace(os.Getenv("RELAY_AGENT_EVENT_TIMEOUT_MS")); rawTimeout != "" {
		milliseconds, err := strconv.Atoi(rawTimeout)
		if err != nil {
			return agentEventDeliveryConfig{}, false, errors.New("relay agent event timeout must be an integer number of milliseconds")
		}
		timeout = time.Duration(milliseconds) * time.Millisecond
	}
	config := agentEventDeliveryConfig{
		Endpoint:          endpoint,
		AppID:             appID,
		KeyVersion:        keyVersion,
		HMACKey:           key,
		Timeout:           timeout,
		AllowInsecureHTTP: allowInsecureHTTP,
	}
	if err := validateAgentEventDeliveryConfig(&config); err != nil {
		return agentEventDeliveryConfig{}, false, err
	}
	return config, true, nil
}

func validateAgentEventDeliveryConfig(config *agentEventDeliveryConfig) error {
	if config == nil {
		return errors.New("relay agent event configuration is required")
	}
	parsed, err := url.Parse(config.Endpoint)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return errors.New("relay agent event URL must be absolute")
	}
	if parsed.Scheme != "https" && !(parsed.Scheme == "http" && config.AllowInsecureHTTP) {
		return errors.New("relay agent event URL must use HTTPS unless insecure internal HTTP is explicitly enabled")
	}
	if parsed.User != nil || parsed.Fragment != "" || parsed.RawQuery != "" || parsed.ForceQuery ||
		parsed.Path != agentEventInternalPath || parsed.EscapedPath() != agentEventInternalPath {
		return fmt.Errorf("relay agent event URL must use the exact %s path without credentials, query, or fragment", agentEventInternalPath)
	}
	if !validAgentEventToken(config.AppID, 1, 64) {
		return errors.New("relay agent event app id is invalid")
	}
	if config.AppID != model.AgentPaymentEventSource {
		return fmt.Errorf("relay agent event app id must be %q to match the signed event source", model.AgentPaymentEventSource)
	}
	if !validAgentEventToken(config.KeyVersion, 1, 32) {
		return errors.New("relay agent event key version is invalid")
	}
	if len(config.HMACKey) < 32 || len(config.HMACKey) > 4096 {
		return errors.New("relay agent event HMAC key must contain 32 to 4096 bytes")
	}
	if config.Timeout < time.Second || config.Timeout > 30*time.Second {
		return errors.New("relay agent event timeout must be between 1 and 30 seconds")
	}
	config.HMACKey = append([]byte(nil), config.HMACKey...)
	return nil
}

func decodeAgentEventSecret(value string) ([]byte, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil, errors.New("relay agent event HMAC key is required")
	}
	if strings.HasPrefix(strings.ToLower(value), "base64:") {
		decoded, err := base64.StdEncoding.DecodeString(value[len("base64:"):])
		if err != nil {
			return nil, errors.New("relay agent event HMAC key has invalid base64 encoding")
		}
		return decoded, nil
	}
	return []byte(value), nil
}

func validAgentEventToken(value string, minimum, maximum int) bool {
	if len(value) < minimum || len(value) > maximum {
		return false
	}
	for _, character := range value {
		if (character >= 'a' && character <= 'z') ||
			(character >= 'A' && character <= 'Z') ||
			(character >= '0' && character <= '9') ||
			character == '.' || character == '_' || character == '-' {
			continue
		}
		return false
	}
	return true
}
