package service

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/model"
)

const (
	AgentQuotaCreditPath                = "/api/internal/agent/quota-credit"
	AgentRedemptionCodeImportPath       = "/api/internal/agent/redemption-codes"
	agentQuotaCreditDefaultMaxBodyBytes = int64(64 * 1024)
	agentQuotaCreditMaximumBodyBytes    = int64(1024 * 1024)
)

var ErrAgentQuotaCreditAuthentication = errors.New("agent quota credit authentication failed")

type AgentQuotaCreditConfig struct {
	AppID               string
	KeyVersion          string
	HMACKey             []byte
	AllowedPeerPrefixes []netip.Prefix
	MaxBodyBytes        int64
	SignatureTolerance  time.Duration
	NonceRetention      time.Duration
}

func LoadAgentQuotaCreditConfig() (AgentQuotaCreditConfig, bool, error) {
	rawEnabled := strings.TrimSpace(os.Getenv("RELAY_AGENT_QUOTA_CREDIT_ENABLED"))
	if rawEnabled == "" {
		return AgentQuotaCreditConfig{}, false, nil
	}
	enabled, err := strconv.ParseBool(rawEnabled)
	if err != nil {
		return AgentQuotaCreditConfig{}, false, errors.New("RELAY_AGENT_QUOTA_CREDIT_ENABLED must be a boolean")
	}
	if !enabled {
		return AgentQuotaCreditConfig{}, false, nil
	}

	if relayAgentLegacyCredentialConfigured() {
		return AgentQuotaCreditConfig{}, false, errors.New("legacy RELAY_AGENT_INTERNAL_* credentials are forbidden; configure a dedicated quota credential")
	}
	inlineSecret := strings.TrimSpace(os.Getenv("RELAY_AGENT_QUOTA_HMAC_KEY"))
	secretFile := strings.TrimSpace(os.Getenv("RELAY_AGENT_QUOTA_HMAC_KEY_FILE"))
	if inlineSecret != "" && secretFile != "" {
		return AgentQuotaCreditConfig{}, false, errors.New("only one relay agent quota HMAC key source may be configured")
	}
	secretValue := inlineSecret
	if secretFile != "" {
		contents, err := os.ReadFile(secretFile)
		if err != nil {
			return AgentQuotaCreditConfig{}, false, fmt.Errorf("read relay agent quota HMAC key file: %w", err)
		}
		secretValue = strings.TrimSpace(string(contents))
	}
	key, err := decodeAgentEventSecret(secretValue)
	if err != nil {
		return AgentQuotaCreditConfig{}, false, err
	}

	maxBodyBytes := agentQuotaCreditDefaultMaxBodyBytes
	if raw := strings.TrimSpace(os.Getenv("RELAY_AGENT_QUOTA_CREDIT_MAX_BODY_BYTES")); raw != "" {
		maxBodyBytes, err = strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return AgentQuotaCreditConfig{}, false, errors.New("relay agent quota credit max body bytes must be an integer")
		}
	}
	clockSkewSeconds := int64(300)
	if raw := strings.TrimSpace(os.Getenv("RELAY_AGENT_QUOTA_CREDIT_CLOCK_SKEW_SECONDS")); raw != "" {
		clockSkewSeconds, err = strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return AgentQuotaCreditConfig{}, false, errors.New("relay agent quota credit clock skew must be an integer")
		}
	}
	if clockSkewSeconds < 30 || clockSkewSeconds > 900 {
		return AgentQuotaCreditConfig{}, false, errors.New("relay agent quota credit clock skew must be between 30 and 900 seconds")
	}
	allowedPeers, err := parseAgentQuotaCreditAllowlist(os.Getenv("RELAY_AGENT_QUOTA_CREDIT_IP_ALLOWLIST"))
	if err != nil {
		return AgentQuotaCreditConfig{}, false, err
	}

	tolerance := time.Duration(clockSkewSeconds) * time.Second
	config := AgentQuotaCreditConfig{
		AppID:               strings.TrimSpace(os.Getenv("RELAY_AGENT_QUOTA_APP_ID")),
		KeyVersion:          strings.TrimSpace(os.Getenv("RELAY_AGENT_QUOTA_KEY_VERSION")),
		HMACKey:             key,
		AllowedPeerPrefixes: allowedPeers,
		MaxBodyBytes:        maxBodyBytes,
		SignatureTolerance:  tolerance,
		NonceRetention:      2 * tolerance,
	}
	if err := ValidateAgentQuotaCreditConfig(&config); err != nil {
		return AgentQuotaCreditConfig{}, false, err
	}
	return config, true, nil
}

func ValidateAgentQuotaCreditConfig(config *AgentQuotaCreditConfig) error {
	if config == nil || !validAgentEventToken(config.AppID, 1, 64) ||
		!validAgentEventToken(config.KeyVersion, 1, 32) {
		return errors.New("relay agent quota credit app id and key version are invalid")
	}
	if len(config.HMACKey) < 32 || len(config.HMACKey) > 4096 {
		return errors.New("relay agent quota credit HMAC key must contain 32 to 4096 bytes")
	}
	if config.MaxBodyBytes < 1024 || config.MaxBodyBytes > agentQuotaCreditMaximumBodyBytes {
		return fmt.Errorf("relay agent quota credit max body bytes must be between 1024 and %d", agentQuotaCreditMaximumBodyBytes)
	}
	if config.SignatureTolerance < 30*time.Second || config.SignatureTolerance > 15*time.Minute {
		return errors.New("relay agent quota credit clock skew must be between 30 and 900 seconds")
	}
	if config.NonceRetention < 2*config.SignatureTolerance || config.NonceRetention > time.Hour {
		return errors.New("relay agent quota credit nonce retention is invalid")
	}
	for _, prefix := range config.AllowedPeerPrefixes {
		if !prefix.IsValid() {
			return errors.New("relay agent quota credit IP allowlist contains an invalid prefix")
		}
	}
	config.HMACKey = append([]byte(nil), config.HMACKey...)
	config.AllowedPeerPrefixes = append([]netip.Prefix(nil), config.AllowedPeerPrefixes...)
	return nil
}

// AgentQuotaCreditPeerAllowed checks the direct TCP peer. Operators behind a
// reverse proxy should allowlist the trusted proxy address rather than a
// caller-controlled forwarding header.
func AgentQuotaCreditPeerAllowed(remoteAddress string, config AgentQuotaCreditConfig) bool {
	if len(config.AllowedPeerPrefixes) == 0 {
		return true
	}
	host := strings.TrimSpace(remoteAddress)
	if parsedHost, _, err := net.SplitHostPort(host); err == nil {
		host = parsedHost
	}
	address, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	address = address.Unmap()
	for _, prefix := range config.AllowedPeerPrefixes {
		if prefix.Contains(address) {
			return true
		}
	}
	return false
}

// VerifyAgentQuotaCreditRequest authenticates the exact escaped request target
// and consumes the durable nonce only after constant-time signature checking.
func VerifyAgentQuotaCreditRequest(request *http.Request, target string, rawBody []byte, config AgentQuotaCreditConfig, now time.Time) error {
	if request == nil || request.URL == nil || request.URL.RequestURI() != target {
		return ErrAgentQuotaCreditAuthentication
	}
	validTarget := request.Method == http.MethodPost &&
		(target == AgentQuotaCreditPath || target == AgentRedemptionCodeImportPath)
	if request.Method == http.MethodGet &&
		(strings.HasPrefix(target, AgentQuotaCreditPath+"/") ||
			strings.HasPrefix(target, AgentRedemptionCodeImportPath+"/")) {
		validTarget = true
	}
	if !validTarget {
		return ErrAgentQuotaCreditAuthentication
	}
	appID, ok := singleAgentQuotaCreditHeader(request, "X-App-Id")
	if !ok || appID != config.AppID {
		return ErrAgentQuotaCreditAuthentication
	}
	keyVersion, ok := singleAgentQuotaCreditHeader(request, "X-Key-Version")
	if !ok || keyVersion != config.KeyVersion {
		return ErrAgentQuotaCreditAuthentication
	}
	timestamp, ok := singleAgentQuotaCreditHeader(request, "X-Timestamp")
	if !ok || strings.TrimSpace(timestamp) != timestamp {
		return ErrAgentQuotaCreditAuthentication
	}
	nonce, ok := singleAgentQuotaCreditHeader(request, "X-Nonce")
	if !ok || len(nonce) != 48 || nonce != strings.ToLower(nonce) {
		return ErrAgentQuotaCreditAuthentication
	}
	signature, ok := singleAgentQuotaCreditHeader(request, "X-Signature")
	if !ok || len(signature) != 64 || signature != strings.ToLower(signature) {
		return ErrAgentQuotaCreditAuthentication
	}

	unix, err := strconv.ParseInt(timestamp, 10, 64)
	if err != nil || strconv.FormatInt(unix, 10) != timestamp {
		return ErrAgentQuotaCreditAuthentication
	}
	if decoded, err := hex.DecodeString(nonce); err != nil || len(decoded) != 24 {
		return ErrAgentQuotaCreditAuthentication
	}
	provided, err := hex.DecodeString(signature)
	if err != nil || len(provided) != sha256.Size {
		return ErrAgentQuotaCreditAuthentication
	}
	now = now.UTC()
	requestTime := time.Unix(unix, 0).UTC()
	if requestTime.Before(now.Add(-config.SignatureTolerance)) || requestTime.After(now.Add(config.SignatureTolerance)) {
		return ErrAgentQuotaCreditAuthentication
	}

	bodyDigest := sha256.Sum256(rawBody)
	canonical := strings.Join([]string{
		"v1",
		request.Method,
		target,
		timestamp,
		nonce,
		hex.EncodeToString(bodyDigest[:]),
	}, "\n")
	mac := hmac.New(sha256.New, config.HMACKey)
	_, _ = mac.Write([]byte(canonical))
	if !hmac.Equal(mac.Sum(nil), provided) {
		return ErrAgentQuotaCreditAuthentication
	}
	if err := model.ConsumeAgentQuotaCreditNonce(config.AppID, config.KeyVersion, nonce, now, config.NonceRetention); err != nil {
		if errors.Is(err, model.ErrAgentQuotaCreditNonceReplay) {
			return ErrAgentQuotaCreditAuthentication
		}
		return fmt.Errorf("persist agent quota credit nonce: %w", err)
	}
	return nil
}

func singleAgentQuotaCreditHeader(request *http.Request, name string) (string, bool) {
	values := request.Header.Values(name)
	if len(values) != 1 || values[0] == "" {
		return "", false
	}
	return values[0], true
}

func parseAgentQuotaCreditAllowlist(raw string) ([]netip.Prefix, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	entries := strings.Split(raw, ",")
	prefixes := make([]netip.Prefix, 0, len(entries))
	for _, entry := range entries {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			return nil, errors.New("relay agent quota credit IP allowlist contains an empty entry")
		}
		if address, err := netip.ParseAddr(entry); err == nil {
			address = address.Unmap()
			prefixes = append(prefixes, netip.PrefixFrom(address, address.BitLen()))
			continue
		}
		prefix, err := netip.ParsePrefix(entry)
		if err != nil {
			return nil, fmt.Errorf("relay agent quota credit IP allowlist entry %q is invalid", entry)
		}
		if prefix.Addr().Is4In6() {
			bits := prefix.Bits() - 96
			if bits < 0 {
				return nil, fmt.Errorf("relay agent quota credit IP allowlist entry %q is invalid", entry)
			}
			prefix = netip.PrefixFrom(prefix.Addr().Unmap(), bits)
		}
		prefixes = append(prefixes, prefix.Masked())
	}
	return prefixes, nil
}
