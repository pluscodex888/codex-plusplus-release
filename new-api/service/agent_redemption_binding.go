package service

import (
	"bytes"
	"context"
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
	AgentRedemptionCodePrefix = model.AgentRedemptionCodePrefix

	agentRedemptionBindingPath       = "/api/internal/v1/bindings/from-redemption-code"
	agentRedemptionBindingInterval   = 2 * time.Second
	agentRedemptionBindingBatchSize  = 10
	agentRedemptionBindingTimeout    = 5 * time.Second
	agentRedemptionBindingBodyLimit  = 64 * 1024
	agentRedemptionBindingLeaseExtra = 15 * time.Second
)

var agentRedemptionBindingWorkerOnce sync.Once

type agentRedemptionBindingConfig struct {
	Endpoint          string
	AppID             string
	KeyVersion        string
	HMACKey           []byte
	Timeout           time.Duration
	AllowInsecureHTTP bool
	Client            *http.Client
}

// StartAgentRedemptionBindingOutboxWorker delivers the durable row created in
// the same transaction as an AGC redemption. Ordinary codes never create a row,
// so they cause no AgentSystem lookup or request.
func StartAgentRedemptionBindingOutboxWorker() {
	agentRedemptionBindingWorkerOnce.Do(func() {
		if !common.IsMasterNode {
			return
		}
		config, enabled, err := agentRedemptionBindingConfigFromEnvironment()
		if err != nil {
			logger.LogError(context.Background(), fmt.Sprintf("agent redemption binding worker disabled: %v", err))
			return
		}
		if !enabled {
			return
		}
		workerKey, err := common.GenerateRandomCharsKey(20)
		if err != nil {
			logger.LogError(context.Background(), "agent redemption binding worker could not allocate a worker id")
			return
		}
		workerID := "relay-agent-redemptions-" + workerKey
		gopool.Go(func() {
			logger.LogInfo(context.Background(), "agent redemption binding worker started")
			runAgentRedemptionBindingOutboxOnce(context.Background(), config, workerID)
			ticker := time.NewTicker(agentRedemptionBindingInterval)
			defer ticker.Stop()
			for range ticker.C {
				runAgentRedemptionBindingOutboxOnce(context.Background(), config, workerID)
			}
		})
	})
}

func runAgentRedemptionBindingOutboxOnce(ctx context.Context, config agentRedemptionBindingConfig, workerID string) {
	lease := time.Duration(agentRedemptionBindingBatchSize)*config.Timeout + agentRedemptionBindingLeaseExtra
	rows, err := model.ClaimAgentRedemptionBindingOutbox(workerID, agentRedemptionBindingBatchSize, lease)
	if err != nil {
		logger.LogError(ctx, fmt.Sprintf("agent redemption binding outbox claim failed: %v", err))
		return
	}
	for _, row := range rows {
		if row == nil {
			continue
		}
		activation, err := confirmedAgentRedemptionBinding(ctx, config, row.AccountID, row.RedemptionCode, row.RedeemedAt)
		if err != nil {
			if retryErr := model.MarkAgentRedemptionBindingRetry(row.ID, workerID, row.Attempts, err.Error()); retryErr != nil {
				logger.LogError(ctx, fmt.Sprintf("agent redemption binding retry update failed: id=%d error=%v", row.ID, retryErr))
			}
			continue
		}
		if err := model.MarkAgentRedemptionBindingConfirmed(row.ID, workerID, activation); err != nil {
			logger.LogError(ctx, fmt.Sprintf("agent redemption binding acknowledgement failed: id=%d error=%v", row.ID, err))
		}
	}
}

func deliverAgentRedemptionBinding(ctx context.Context, config agentRedemptionBindingConfig, accountID, redemptionCode string, redeemedAt int64) error {
	_, err := confirmedAgentRedemptionBinding(ctx, config, accountID, redemptionCode, redeemedAt)
	return err
}

func confirmedAgentRedemptionBinding(ctx context.Context, config agentRedemptionBindingConfig, accountID, redemptionCode string, redeemedAt int64) (int64, error) {
	if strings.TrimSpace(accountID) == "" || !model.IsAgentRedemptionCode(redemptionCode) || redeemedAt <= 0 {
		return 0, errors.New("agent redemption binding payload is invalid")
	}
	body := []byte(fmt.Sprintf(`{"account_id":%s,"redemption_code":%s,"redeemed_at":%d}`,
		strconv.Quote(accountID), strconv.Quote(redemptionCode), redeemedAt))
	timestamp := strconv.FormatInt(time.Now().Unix(), 10)
	nonce, err := common.GenerateRandomCharsKey(32)
	if err != nil {
		return 0, errors.New("generate agent redemption binding nonce")
	}
	signature := signAgentEventRequest(http.MethodPost, agentRedemptionBindingPath, timestamp, nonce, body, config.HMACKey)
	requestContext, cancel := context.WithTimeout(ctx, config.Timeout)
	defer cancel()
	request, err := http.NewRequestWithContext(requestContext, http.MethodPost, config.Endpoint, bytes.NewReader(body))
	if err != nil {
		return 0, fmt.Errorf("create agent redemption binding request: %w", err)
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-App-Id", config.AppID)
	request.Header.Set("X-Timestamp", timestamp)
	request.Header.Set("X-Nonce", nonce)
	request.Header.Set("X-Key-Version", config.KeyVersion)
	request.Header.Set("X-Signature", signature)

	response, err := agentEventHTTPClient(config.Client, config.Timeout).Do(request)
	if err != nil {
		return 0, fmt.Errorf("send agent redemption binding: %w", err)
	}
	defer response.Body.Close()
	responseBody, readErr := io.ReadAll(io.LimitReader(response.Body, agentRedemptionBindingBodyLimit+1))
	if readErr != nil {
		return 0, fmt.Errorf("read agent redemption binding response: %w", readErr)
	}
	if len(responseBody) > agentRedemptionBindingBodyLimit {
		return 0, errors.New("agent redemption binding response exceeds limit")
	}
	if response.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("agent redemption binding endpoint returned HTTP %d", response.StatusCode)
	}
	var result struct {
		BindingID        string `json:"bindingId"`
		Status           string `json:"status"`
		NewcomerEligible *bool  `json:"newcomerEligible"`
		FirstActivatedAt *int64 `json:"firstActivatedAt"`
	}
	if common.Unmarshal(responseBody, &result) != nil || strings.TrimSpace(result.BindingID) == "" ||
		(result.Status != "BOUND" && result.Status != "ALREADY_BOUND") || result.NewcomerEligible == nil {
		return 0, errors.New("agent binding response lacks authoritative newcomer confirmation")
	}
	if !*result.NewcomerEligible {
		if result.Status == "BOUND" || result.FirstActivatedAt != nil {
			return 0, errors.New("agent binding response contains conflicting newcomer confirmation")
		}
		return 0, nil
	}
	if result.FirstActivatedAt == nil || *result.FirstActivatedAt <= 0 ||
		*result.FirstActivatedAt != redeemedAt || *result.FirstActivatedAt > time.Now().Unix() {
		return 0, errors.New("agent binding response contains invalid first activation time")
	}
	return *result.FirstActivatedAt, nil
}

func agentRedemptionBindingConfigFromEnvironment() (agentRedemptionBindingConfig, bool, error) {
	endpoint := strings.TrimSpace(os.Getenv("RELAY_AGENT_REDEMPTION_BINDING_INTERNAL_URL"))
	appID := envOr("RELAY_AGENT_REDEMPTION_BINDING_APP_ID", strings.TrimSpace(os.Getenv("RELAY_AGENT_EVENT_APP_ID")))
	keyVersion := envOr("RELAY_AGENT_REDEMPTION_BINDING_KEY_VERSION", strings.TrimSpace(os.Getenv("RELAY_AGENT_EVENT_KEY_VERSION")))
	inlineSecret := strings.TrimSpace(os.Getenv("RELAY_AGENT_REDEMPTION_BINDING_HMAC_KEY"))
	secretFile := envOr("RELAY_AGENT_REDEMPTION_BINDING_HMAC_KEY_FILE", strings.TrimSpace(os.Getenv("RELAY_AGENT_EVENT_HMAC_KEY_FILE")))
	rawAllowHTTP := envOr("RELAY_AGENT_REDEMPTION_BINDING_ALLOW_INSECURE_HTTP", strings.TrimSpace(os.Getenv("RELAY_AGENT_EVENT_ALLOW_INSECURE_HTTP")))
	if endpoint == "" && appID == "" && keyVersion == "" && inlineSecret == "" && secretFile == "" && rawAllowHTTP == "" {
		return agentRedemptionBindingConfig{}, false, nil
	}
	if inlineSecret != "" && secretFile != "" {
		return agentRedemptionBindingConfig{}, false, errors.New("only one agent redemption binding HMAC key source may be configured")
	}
	secretValue := inlineSecret
	if secretFile != "" {
		contents, err := os.ReadFile(secretFile)
		if err != nil {
			return agentRedemptionBindingConfig{}, false, fmt.Errorf("read agent redemption binding HMAC key file: %w", err)
		}
		secretValue = strings.TrimSpace(string(contents))
	}
	key, err := decodeAgentEventSecret(secretValue)
	if err != nil {
		return agentRedemptionBindingConfig{}, false, err
	}
	allowHTTP := false
	if rawAllowHTTP != "" {
		allowHTTP, err = strconv.ParseBool(rawAllowHTTP)
		if err != nil {
			return agentRedemptionBindingConfig{}, false, errors.New("agent redemption binding insecure HTTP setting must be a boolean")
		}
	}
	config := agentRedemptionBindingConfig{
		Endpoint: endpoint, AppID: appID, KeyVersion: keyVersion, HMACKey: key,
		Timeout: agentRedemptionBindingTimeout, AllowInsecureHTTP: allowHTTP,
	}
	if err := validateAgentRedemptionBindingConfig(&config); err != nil {
		return agentRedemptionBindingConfig{}, false, err
	}
	return config, true, nil
}

func validateAgentRedemptionBindingConfig(config *agentRedemptionBindingConfig) error {
	if config == nil {
		return errors.New("agent redemption binding configuration is required")
	}
	parsed, err := url.Parse(config.Endpoint)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return errors.New("agent redemption binding URL must be absolute")
	}
	if parsed.Scheme != "https" && !(parsed.Scheme == "http" && config.AllowInsecureHTTP) {
		return errors.New("agent redemption binding URL must use HTTPS unless internal HTTP is explicitly enabled")
	}
	if parsed.User != nil || parsed.Fragment != "" || parsed.RawQuery != "" || parsed.ForceQuery ||
		parsed.Path != agentRedemptionBindingPath || parsed.EscapedPath() != agentRedemptionBindingPath {
		return fmt.Errorf("agent redemption binding URL must use the exact %s path", agentRedemptionBindingPath)
	}
	if config.AppID != model.AgentPaymentEventSource || !validAgentEventToken(config.AppID, 1, 64) {
		return fmt.Errorf("agent redemption binding app id must be %q", model.AgentPaymentEventSource)
	}
	if !validAgentEventToken(config.KeyVersion, 1, 32) {
		return errors.New("agent redemption binding key version is invalid")
	}
	if len(config.HMACKey) < 32 || len(config.HMACKey) > 4096 {
		return errors.New("agent redemption binding HMAC key must contain 32 to 4096 bytes")
	}
	config.HMACKey = append([]byte(nil), config.HMACKey...)
	return nil
}

func envOr(name, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(name)); value != "" {
		return value
	}
	return fallback
}
