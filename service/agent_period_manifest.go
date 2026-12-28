package service

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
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
	AgentPeriodManifestPathPrefix   = "/api/internal/v1/agent-reconciliation/manifests/"
	agentManifestSignatureTolerance = 5 * time.Minute
	agentManifestNonceRetention     = 10 * time.Minute
	agentManifestWorkerInterval     = time.Minute
)

var agentPeriodManifestWorkerOnce sync.Once

type AgentPeriodManifestConfig struct {
	AppID       string
	KeyVersion  string
	HMACKey     []byte
	MaxPageSize int
}

func LoadAgentPeriodManifestConfig() (AgentPeriodManifestConfig, bool, error) {
	rawEnabled := strings.TrimSpace(os.Getenv("RELAY_AGENT_PERIOD_MANIFEST_ENABLED"))
	if rawEnabled == "" {
		return AgentPeriodManifestConfig{}, false, nil
	}
	enabled, err := strconv.ParseBool(rawEnabled)
	if err != nil {
		return AgentPeriodManifestConfig{}, false, errors.New("RELAY_AGENT_PERIOD_MANIFEST_ENABLED must be a boolean")
	}
	if !enabled {
		return AgentPeriodManifestConfig{}, false, nil
	}
	if relayAgentLegacyCredentialConfigured() {
		return AgentPeriodManifestConfig{}, false, errors.New("legacy RELAY_AGENT_INTERNAL_* credentials are forbidden; configure a dedicated manifest credential")
	}
	inlineSecret := strings.TrimSpace(os.Getenv("RELAY_AGENT_MANIFEST_HMAC_KEY"))
	secretFile := strings.TrimSpace(os.Getenv("RELAY_AGENT_MANIFEST_HMAC_KEY_FILE"))
	if inlineSecret != "" && secretFile != "" {
		return AgentPeriodManifestConfig{}, false, errors.New("only one relay agent manifest HMAC key source may be configured")
	}
	secretValue := inlineSecret
	if secretFile != "" {
		contents, err := os.ReadFile(secretFile)
		if err != nil {
			return AgentPeriodManifestConfig{}, false, fmt.Errorf("read relay agent manifest HMAC key file: %w", err)
		}
		secretValue = strings.TrimSpace(string(contents))
	}
	key, err := decodeAgentEventSecret(secretValue)
	if err != nil {
		return AgentPeriodManifestConfig{}, false, err
	}
	maxPageSize := model.AgentPaymentManifestMaximumPageSize
	if raw := strings.TrimSpace(os.Getenv("RELAY_AGENT_PERIOD_MANIFEST_MAX_PAGE_SIZE")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil {
			return AgentPeriodManifestConfig{}, false, errors.New("relay agent manifest max page size must be an integer")
		}
		maxPageSize = parsed
	}
	config := AgentPeriodManifestConfig{
		AppID:      strings.TrimSpace(os.Getenv("RELAY_AGENT_MANIFEST_APP_ID")),
		KeyVersion: strings.TrimSpace(os.Getenv("RELAY_AGENT_MANIFEST_KEY_VERSION")),
		HMACKey:    key, MaxPageSize: maxPageSize,
	}
	if err := ValidateAgentPeriodManifestConfig(&config); err != nil {
		return AgentPeriodManifestConfig{}, false, err
	}
	return config, true, nil
}

func ValidateAgentPeriodManifestConfig(config *AgentPeriodManifestConfig) error {
	if config == nil || !validAgentEventToken(config.AppID, 1, 64) || !validAgentEventToken(config.KeyVersion, 1, 32) {
		return errors.New("relay agent manifest app id and key version are invalid")
	}
	if len(config.HMACKey) < 32 || len(config.HMACKey) > 4096 {
		return errors.New("relay agent manifest HMAC key must contain 32 to 4096 bytes")
	}
	if config.MaxPageSize < 1 || config.MaxPageSize > model.AgentPaymentManifestMaximumPageSize {
		return fmt.Errorf("relay agent manifest max page size must be between 1 and %d", model.AgentPaymentManifestMaximumPageSize)
	}
	config.HMACKey = append([]byte(nil), config.HMACKey...)
	return nil
}

func ValidateAgentPeriodManifestStartup() error {
	event, eventEnabled, err := agentEventDeliveryConfigFromEnvironment()
	if err != nil {
		return err
	}
	manifest, enabled, err := LoadAgentPeriodManifestConfig()
	if err != nil {
		return err
	}
	quota, quotaEnabled, err := LoadAgentQuotaCreditConfig()
	if err != nil {
		return err
	}
	if err := validateIndependentAgentCredentials(event, eventEnabled, manifest, enabled, quota, quotaEnabled); err != nil {
		return err
	}
	if enabled {
		return model.ValidateAgentPaymentManifestSequenceReadiness()
	}
	return nil
}

func validateIndependentAgentCredentials(event agentEventDeliveryConfig, eventEnabled bool,
	manifest AgentPeriodManifestConfig, manifestEnabled bool, quota AgentQuotaCreditConfig, quotaEnabled bool) error {
	if eventEnabled && manifestEnabled && hmac.Equal(event.HMACKey, manifest.HMACKey) {
		return errors.New("relay agent event and manifest HMAC keys must be independent")
	}
	if eventEnabled && quotaEnabled && hmac.Equal(event.HMACKey, quota.HMACKey) {
		return errors.New("relay agent event and quota HMAC keys must be independent")
	}
	if manifestEnabled && quotaEnabled && hmac.Equal(manifest.HMACKey, quota.HMACKey) {
		return errors.New("relay agent manifest and quota HMAC keys must be independent")
	}
	return nil
}

func relayAgentLegacyCredentialConfigured() bool {
	for _, name := range []string{
		"RELAY_AGENT_INTERNAL_APP_ID",
		"RELAY_AGENT_INTERNAL_KEY_VERSION",
		"RELAY_AGENT_INTERNAL_HMAC_KEY_FILE",
		"RELAY_AGENT_INTERNAL_HMAC_KEY",
	} {
		if strings.TrimSpace(os.Getenv(name)) != "" {
			return true
		}
	}
	return false
}

// VerifyAgentPeriodManifestRequest uses the exact escaped PathAndQuery as the
// signed request target and consumes the nonce only after constant-time HMAC
// verification. Every header must occur exactly once.
func VerifyAgentPeriodManifestRequest(request *http.Request, target string, config AgentPeriodManifestConfig, now time.Time) bool {
	if request == nil || request.URL == nil || request.Method != http.MethodGet ||
		request.URL.RequestURI() != target || !strings.HasPrefix(target, AgentPeriodManifestPathPrefix) {
		return false
	}
	appID, ok := singleAgentManifestHeader(request, "X-App-Id")
	if !ok || appID != config.AppID {
		return false
	}
	keyVersion, ok := singleAgentManifestHeader(request, "X-Key-Version")
	if !ok || keyVersion != config.KeyVersion {
		return false
	}
	timestamp, ok := singleAgentManifestHeader(request, "X-Timestamp")
	if !ok || strings.TrimSpace(timestamp) != timestamp {
		return false
	}
	nonce, ok := singleAgentManifestHeader(request, "X-Nonce")
	if !ok || len(nonce) != 48 || nonce != strings.ToLower(nonce) {
		return false
	}
	signature, ok := singleAgentManifestHeader(request, "X-Signature")
	if !ok || len(signature) != 64 || signature != strings.ToLower(signature) {
		return false
	}
	unix, err := strconv.ParseInt(timestamp, 10, 64)
	if err != nil || strconv.FormatInt(unix, 10) != timestamp {
		return false
	}
	if decoded, err := hex.DecodeString(nonce); err != nil || len(decoded) != 24 {
		return false
	}
	provided, err := hex.DecodeString(signature)
	if err != nil || len(provided) != sha256.Size {
		return false
	}
	now = now.UTC()
	requestTime := time.Unix(unix, 0).UTC()
	if requestTime.Before(now.Add(-agentManifestSignatureTolerance)) || requestTime.After(now.Add(agentManifestSignatureTolerance)) {
		return false
	}
	emptyDigest := sha256.Sum256(nil)
	canonical := strings.Join([]string{
		"v1", http.MethodGet, target, timestamp, nonce, hex.EncodeToString(emptyDigest[:]),
	}, "\n")
	mac := hmac.New(sha256.New, config.HMACKey)
	_, _ = mac.Write([]byte(canonical))
	if !hmac.Equal(mac.Sum(nil), provided) {
		return false
	}
	return model.ConsumeAgentManifestNonce(config.AppID, config.KeyVersion, nonce, now, agentManifestNonceRetention) == nil
}

func singleAgentManifestHeader(request *http.Request, name string) (string, bool) {
	values := request.Header.Values(name)
	if len(values) != 1 || values[0] == "" {
		return "", false
	}
	return values[0], true
}

func StartAgentPeriodManifestWorker() {
	agentPeriodManifestWorkerOnce.Do(func() {
		if !common.IsMasterNode {
			return
		}
		_, enabled, err := LoadAgentPeriodManifestConfig()
		if err != nil {
			logger.LogError(context.Background(), fmt.Sprintf("agent period manifest worker disabled: %v", err))
			return
		}
		if !enabled {
			return
		}
		workerKey, err := common.GenerateRandomCharsKey(20)
		if err != nil {
			logger.LogError(context.Background(), "agent period manifest worker could not allocate a worker id")
			return
		}
		workerID := "relay-agent-periods-" + workerKey
		gopool.Go(func() {
			logger.LogInfo(context.Background(), "agent period manifest worker started")
			runAgentPeriodManifestOnce(context.Background(), workerID, time.Now().UTC())
			ticker := time.NewTicker(agentManifestWorkerInterval)
			defer ticker.Stop()
			for current := range ticker.C {
				runAgentPeriodManifestOnce(context.Background(), workerID, current.UTC())
			}
		})
	})
}

func runAgentPeriodManifestOnce(ctx context.Context, workerID string, current time.Time) {
	corrections, err := model.ClaimAgentPaymentCorrections(workerID, 3, 5*time.Minute)
	if err != nil {
		logger.LogError(ctx, fmt.Sprintf("agent period correction claim failed: %v", err))
	} else {
		for _, request := range corrections {
			if request == nil {
				continue
			}
			_, publishErr := model.PublishClaimedAgentPaymentCorrection(request.ID, workerID, request.Attempts)
			if publishErr != nil && !errors.Is(publishErr, model.ErrAgentPaymentCorrectionNotReady) &&
				!errors.Is(publishErr, model.ErrAgentPaymentPeriodLeaseLost) {
				logger.LogError(ctx, fmt.Sprintf("agent period %s correction failed: %v", request.Period, publishErr))
			}
		}
	}
	if err := model.EnsureAgentPaymentPeriodStatesThrough(current); err != nil {
		logger.LogError(ctx, fmt.Sprintf("agent period state recovery failed: %v", err))
		return
	}
	states, err := model.ClaimAgentPaymentPeriodsForClose(workerID, 3, 5*time.Minute)
	if err != nil {
		logger.LogError(ctx, fmt.Sprintf("agent period close claim failed: %v", err))
		return
	}
	for _, state := range states {
		if state == nil {
			continue
		}
		_, closeErr := model.CloseClaimedAgentPaymentPeriod(state.ID, workerID, state.Attempts)
		if closeErr != nil && !errors.Is(closeErr, model.ErrAgentPaymentPeriodNotReady) && !errors.Is(closeErr, model.ErrAgentPaymentPeriodLeaseLost) {
			logger.LogError(ctx, fmt.Sprintf("agent period %s close failed: %v", state.Period, closeErr))
		}
		emitAgentPeriodCloseWarnings(ctx, state, current, closeErr)
	}
}

func emitAgentPeriodCloseWarnings(ctx context.Context, state *model.AgentPaymentPeriodCloseState, current time.Time, closeErr error) {
	if state == nil || closeErr == nil {
		return
	}
	cutoff, err := time.Parse(time.RFC3339Nano, state.CutoffAt)
	if err != nil {
		return
	}
	age := current.Sub(cutoff)
	for _, horizon := range []time.Duration{time.Hour, 24 * time.Hour} {
		if age < horizon {
			continue
		}
		marked, err := model.MarkAgentPaymentPeriodWarning(state.ID, horizon, current)
		if err != nil {
			logger.LogError(ctx, fmt.Sprintf("agent period warning state failed: %v", err))
			continue
		}
		if marked {
			logger.LogError(ctx, fmt.Sprintf("agent period %s remains unclosed after %s: %v", state.Period, horizon, closeErr))
		}
	}
}
