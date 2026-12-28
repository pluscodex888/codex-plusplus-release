package config

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	ListenAddress                 string
	PublicBaseURL                 string
	AnswerBaseURL                 string
	AnswerSecret                  string
	AnswerLegacyExchange          bool
	ContextKey                    [32]byte
	SessionStoreKey               [32]byte
	ServerPrivateKey              [32]byte
	ServerPrivateKeyConfigured    bool
	RedisAddress                  string
	RedisPassword                 string
	RedisDB                       int
	RelayInternalBaseURL          string
	RelayAllowedHosts             []string
	SessionTTL                    time.Duration
	TicketTTL                     time.Duration
	ContextTTL                    time.Duration
	MaxContextBytes               int
	MaxFrameBytes                 int
	MaxConcurrentStreams          int
	TeamReadEnabled               bool
	TeamContextEnabled            bool
	MaxConnectionsPerSession      int
	StreamFirstByteTimeout        time.Duration
	StreamIdleTimeout             time.Duration
	StreamTotalTimeout            time.Duration
	StreamEventTTL                time.Duration
	StreamEventMaxCount           int
	StreamEventMaxBytes           int
	BootstrapRateLimit            int
	BootstrapRateWindow           time.Duration
	TrustProxyHeaders             bool
	NodeGatewayEnabled            bool
	NodeGatewayPath               string
	NodeGatewayFrameSecret        string
	NodeControlInternalBaseURL    string
	NodeControlSecret             string
	NodeGatewayTicketTTL          time.Duration
	NodeGatewaySessionTTL         time.Duration
	NodeGatewayMaxConnections     int
	NodeGatewayMaxFrameBytes      int
	TerminalControlEnabled        bool
	TerminalControlPublicEdge     bool
	TerminalControlGRPCAddress    string
	TerminalControlGatewayID      string
	TerminalControlMTLSCA         string
	TerminalControlMTLSCert       string
	TerminalControlMTLSKey        string
	TerminalControlAllowInsecure  bool
	TerminalControlAllowedOrigins []string
	TerminalControlMaxFrameBytes  int
	TerminalControlMaxQueueFrames int
	TerminalControlMaxQueueBytes  int
	LinuxVMRelayEnabled           bool
	LinuxVMRelayPath              string
	LinuxVMRelayNodeTokens        map[string]string
	LinuxVMRelayInternalHMAC      []byte
	LinuxVMRelayMaxBody           int
	LinuxVMRelayRequestTimeout    time.Duration
	LinuxVMRelayHeartbeatTimeout  time.Duration
}

func Load() (Config, error) {
	answerSecret, err := setting("ANSWER_BRIDGE_SECRET")
	if err != nil {
		return Config{}, err
	}
	linuxVMInternalHMAC, err := setting("LINUXVM_RELAY_INTERNAL_HMAC_KEY")
	if err != nil {
		return Config{}, err
	}
	contextKeyValue, err := setting("BRIDGE_CONTEXT_KEY")
	if err != nil {
		return Config{}, err
	}
	sessionStoreKeyValue, err := setting("BRIDGE_SESSION_STORE_KEY")
	if err != nil {
		return Config{}, err
	}
	serverPrivateKeyValue, err := setting("BRIDGE_SERVER_X25519_KEY")
	if err != nil {
		return Config{}, err
	}
	redisPassword, err := setting("REDIS_PASSWORD")
	if err != nil {
		return Config{}, err
	}
	cfg := Config{
		ListenAddress:        env("BRIDGE_LISTEN_ADDR", "127.0.0.1:9600"),
		PublicBaseURL:        strings.TrimRight(strings.TrimSpace(os.Getenv("BRIDGE_PUBLIC_BASE_URL")), "/"),
		AnswerBaseURL:        strings.TrimRight(strings.TrimSpace(os.Getenv("ANSWER_INTERNAL_BASE_URL")), "/"),
		AnswerSecret:         answerSecret,
		AnswerLegacyExchange: boolean("ANSWER_LEGACY_EXCHANGE_ENABLED", false),
		RedisAddress:         strings.TrimSpace(os.Getenv("REDIS_ADDR")),
		RedisPassword:        redisPassword,
		RelayInternalBaseURL: strings.TrimRight(strings.TrimSpace(os.Getenv("RELAY_INTERNAL_BASE_URL")), "/"),
		RelayAllowedHosts:    csv(os.Getenv("RELAY_ALLOWED_HOSTS")),
		// Bridge sessions are durable transport credentials. A healthy WebSocket
		// is kept alive by its own heartbeat and must not need periodic key
		// rotation. Keep the stored session long enough for ordinary network
		// reconnects to reuse it; explicit logout/revocation remains the authority
		// for ending access.
		SessionTTL: 30 * 24 * time.Hour,
		TicketTTL:  2 * time.Minute,
		ContextTTL: 30 * time.Minute,
		// Zero means no business-context byte ceiling. The selected model's
		// token window is authoritative; frame/storage safeguards are separate.
		MaxContextBytes:               0,
		MaxFrameBytes:                 1 << 20,
		MaxConcurrentStreams:          4,
		TeamReadEnabled:               boolean("BRIDGE_TEAM_READ_ENABLED", false),
		TeamContextEnabled:            boolean("BRIDGE_TEAM_CONTEXT_ENABLED", false),
		MaxConnectionsPerSession:      4,
		StreamFirstByteTimeout:        60 * time.Second,
		StreamIdleTimeout:             180 * time.Second,
		StreamTotalTimeout:            60 * time.Minute,
		StreamEventTTL:                2 * time.Minute,
		StreamEventMaxCount:           256,
		StreamEventMaxBytes:           4 << 20,
		BootstrapRateLimit:            30,
		BootstrapRateWindow:           time.Minute,
		TrustProxyHeaders:             boolean("BRIDGE_TRUST_PROXY_HEADERS", false),
		NodeGatewayEnabled:            boolean("NODE_GATEWAY_ENABLED", false),
		NodeGatewayPath:               env("NODE_GATEWAY_PATH", "/node/v1/connect"),
		NodeGatewayTicketTTL:          90 * time.Second,
		NodeGatewaySessionTTL:         30 * time.Minute,
		NodeGatewayMaxConnections:     2,
		NodeGatewayMaxFrameBytes:      2 << 20,
		TerminalControlEnabled:        boolean("TERMINAL_CONTROL_ENABLED", true),
		TerminalControlPublicEdge:     boolean("TERMINAL_CONTROL_PUBLIC_EDGE_ENABLED", true),
		TerminalControlGRPCAddress:    strings.TrimSpace(os.Getenv("TERMINAL_CONTROL_GRPC_ADDR")),
		TerminalControlGatewayID:      env("TERMINAL_CONTROL_GATEWAY_INSTANCE_ID", "answergata"),
		TerminalControlMTLSCA:         strings.TrimSpace(os.Getenv("TERMINAL_CONTROL_MTLS_CA")),
		TerminalControlMTLSCert:       strings.TrimSpace(os.Getenv("TERMINAL_CONTROL_MTLS_CERT")),
		TerminalControlMTLSKey:        strings.TrimSpace(os.Getenv("TERMINAL_CONTROL_MTLS_KEY")),
		TerminalControlAllowInsecure:  boolean("TERMINAL_CONTROL_ALLOW_INSECURE", false),
		TerminalControlAllowedOrigins: csv(os.Getenv("TERMINAL_CONTROL_ALLOWED_ORIGINS")),
		TerminalControlMaxFrameBytes:  1 << 20,
		TerminalControlMaxQueueFrames: 1024,
		TerminalControlMaxQueueBytes:  16 << 20,
		LinuxVMRelayEnabled:           boolean("LINUXVM_RELAY_ENABLED", false),
		LinuxVMRelayPath:              env("LINUXVM_RELAY_PATH", "/terminal-control/v1/linuxvm/ws"),
		LinuxVMRelayInternalHMAC:      []byte(linuxVMInternalHMAC),
		LinuxVMRelayMaxBody:           positiveIntEnvOr("LINUXVM_RELAY_MAX_BODY", 4<<20),
		LinuxVMRelayRequestTimeout:    durationEnvOr("LINUXVM_RELAY_REQUEST_TIMEOUT", 30*time.Second),
		LinuxVMRelayHeartbeatTimeout:  durationEnvOr("LINUXVM_RELAY_HEARTBEAT_TIMEOUT", 90*time.Second),
		ServerPrivateKeyConfigured:    serverPrivateKeyValue != "",
	}
	linuxVMNodeTokens, err := setting("LINUXVM_RELAY_NODE_TOKENS")
	if err != nil {
		return Config{}, err
	}
	if strings.TrimSpace(linuxVMNodeTokens) != "" {
		if err := json.Unmarshal([]byte(linuxVMNodeTokens), &cfg.LinuxVMRelayNodeTokens); err != nil {
			return Config{}, fmt.Errorf("LINUXVM_RELAY_NODE_TOKENS must be a JSON object: %w", err)
		}
	}
	if cfg.LinuxVMRelayNodeTokens == nil {
		cfg.LinuxVMRelayNodeTokens = map[string]string{}
	}
	cfg.NodeGatewayFrameSecret, err = setting("NODE_GATEWAY_FRAME_SECRET")
	if err != nil {
		return Config{}, err
	}
	cfg.NodeControlSecret, err = setting("NODE_CONTROL_SECRET")
	if err != nil {
		return Config{}, err
	}
	cfg.NodeControlInternalBaseURL = strings.TrimRight(strings.TrimSpace(os.Getenv("NODE_CONTROL_INTERNAL_BASE_URL")), "/")
	if cfg.AnswerBaseURL == "" || (!cfg.AnswerLegacyExchange && cfg.AnswerSecret == "") {
		return Config{}, fmt.Errorf("ANSWER_INTERNAL_BASE_URL and ANSWER_BRIDGE_SECRET(_FILE) are required unless ANSWER_LEGACY_EXCHANGE_ENABLED=true")
	}
	if err = validateBaseURL("ANSWER_INTERNAL_BASE_URL", cfg.AnswerBaseURL, false); err != nil {
		return Config{}, err
	}
	if cfg.PublicBaseURL != "" {
		if err = validateBaseURL("BRIDGE_PUBLIC_BASE_URL", cfg.PublicBaseURL, true); err != nil {
			return Config{}, err
		}
	}
	if cfg.RelayInternalBaseURL == "" && len(cfg.RelayAllowedHosts) == 0 {
		return Config{}, fmt.Errorf("RELAY_INTERNAL_BASE_URL or RELAY_ALLOWED_HOSTS is required")
	}
	if cfg.NodeGatewayEnabled {
		if cfg.RedisAddress == "" {
			return Config{}, fmt.Errorf("REDIS_ADDR is required when NODE_GATEWAY_ENABLED=true")
		}
		if len([]byte(cfg.NodeGatewayFrameSecret)) < 32 {
			return Config{}, fmt.Errorf("NODE_GATEWAY_FRAME_SECRET(_FILE) must be at least 32 bytes when NODE_GATEWAY_ENABLED=true")
		}
		if len([]byte(cfg.NodeControlSecret)) < 32 {
			return Config{}, fmt.Errorf("NODE_CONTROL_SECRET(_FILE) must be at least 32 bytes when NODE_GATEWAY_ENABLED=true")
		}
		if err = validateBaseURL("NODE_CONTROL_INTERNAL_BASE_URL", cfg.NodeControlInternalBaseURL, false); err != nil {
			return Config{}, err
		}
		if !strings.HasPrefix(cfg.NodeGatewayPath, "/") || strings.ContainsAny(cfg.NodeGatewayPath, "?#") || strings.Contains(cfg.NodeGatewayPath, "//") {
			return Config{}, fmt.Errorf("NODE_GATEWAY_PATH must be an absolute URL path")
		}
	}
	if cfg.TerminalControlEnabled {
		if cfg.TerminalControlGRPCAddress == "" {
			return Config{}, fmt.Errorf("TERMINAL_CONTROL_GRPC_ADDR is required when TERMINAL_CONTROL_ENABLED=true")
		}
		if !validIdentifier(cfg.TerminalControlGatewayID) {
			return Config{}, fmt.Errorf("TERMINAL_CONTROL_GATEWAY_INSTANCE_ID is invalid")
		}
		if !cfg.TerminalControlAllowInsecure &&
			(cfg.TerminalControlMTLSCA == "" || cfg.TerminalControlMTLSCert == "" || cfg.TerminalControlMTLSKey == "") {
			return Config{}, fmt.Errorf("terminal-control mTLS CA, cert, and key are required")
		}
	}
	if cfg.TerminalControlPublicEdge && !cfg.TerminalControlEnabled {
		return Config{}, fmt.Errorf("TERMINAL_CONTROL_PUBLIC_EDGE_ENABLED requires TERMINAL_CONTROL_ENABLED")
	}
	if cfg.LinuxVMRelayEnabled {
		if !validPath(cfg.LinuxVMRelayPath) {
			return Config{}, fmt.Errorf("LinuxVM relay path is invalid")
		}
		if len(cfg.LinuxVMRelayNodeTokens) == 0 || len(cfg.LinuxVMRelayInternalHMAC) < 32 {
			return Config{}, fmt.Errorf("LinuxVM relay node tokens and internal HMAC key are required")
		}
		for nodeID, token := range cfg.LinuxVMRelayNodeTokens {
			if !validIdentifier(nodeID) || len(token) < 32 {
				return Config{}, fmt.Errorf("LinuxVM relay node token is invalid")
			}
		}
	}
	if cfg.RelayInternalBaseURL != "" {
		if err = validateBaseURL("RELAY_INTERNAL_BASE_URL", cfg.RelayInternalBaseURL, false); err != nil {
			return Config{}, err
		}
	}
	if err = decodeKey("BRIDGE_CONTEXT_KEY", contextKeyValue, &cfg.ContextKey); err != nil {
		return Config{}, err
	}
	if cfg.RedisAddress != "" {
		if err = decodeKey("BRIDGE_SESSION_STORE_KEY", sessionStoreKeyValue, &cfg.SessionStoreKey); err != nil {
			return Config{}, fmt.Errorf("%w when REDIS_ADDR is set", err)
		}
		if !cfg.ServerPrivateKeyConfigured {
			return Config{}, fmt.Errorf("BRIDGE_SERVER_X25519_KEY(_FILE) is required when REDIS_ADDR is set")
		}
	}
	if cfg.ServerPrivateKeyConfigured {
		if err = decodeKey("BRIDGE_SERVER_X25519_KEY", serverPrivateKeyValue, &cfg.ServerPrivateKey); err != nil {
			return Config{}, err
		}
	}
	if cfg.RedisDB, err = nonNegativeInteger("REDIS_DB", 0); err != nil {
		return Config{}, err
	}
	durations := []struct {
		key    string
		target *time.Duration
	}{
		{"BRIDGE_SESSION_TTL", &cfg.SessionTTL},
		{"BRIDGE_TICKET_TTL", &cfg.TicketTTL},
		{"BRIDGE_CONTEXT_TTL", &cfg.ContextTTL},
		{"BRIDGE_STREAM_FIRST_BYTE_TIMEOUT", &cfg.StreamFirstByteTimeout},
		{"BRIDGE_STREAM_IDLE_TIMEOUT", &cfg.StreamIdleTimeout},
		{"BRIDGE_STREAM_TOTAL_TIMEOUT", &cfg.StreamTotalTimeout},
		{"BRIDGE_STREAM_EVENT_TTL", &cfg.StreamEventTTL},
		{"BRIDGE_BOOTSTRAP_RATE_WINDOW", &cfg.BootstrapRateWindow},
		{"NODE_GATEWAY_TICKET_TTL", &cfg.NodeGatewayTicketTTL},
		{"NODE_GATEWAY_SESSION_TTL", &cfg.NodeGatewaySessionTTL},
	}
	for _, item := range durations {
		if *item.target, err = duration(item.key, *item.target); err != nil {
			return Config{}, err
		}
	}
	integers := []struct {
		key    string
		target *int
	}{
		{"BRIDGE_MAX_FRAME_BYTES", &cfg.MaxFrameBytes},
		{"BRIDGE_MAX_CONCURRENT_STREAMS", &cfg.MaxConcurrentStreams},
		{"BRIDGE_MAX_CONNECTIONS_PER_SESSION", &cfg.MaxConnectionsPerSession},
		{"BRIDGE_STREAM_EVENT_MAX_COUNT", &cfg.StreamEventMaxCount},
		{"BRIDGE_STREAM_EVENT_MAX_BYTES", &cfg.StreamEventMaxBytes},
		{"BRIDGE_BOOTSTRAP_RATE_LIMIT", &cfg.BootstrapRateLimit},
		{"NODE_GATEWAY_MAX_CONNECTIONS_PER_NODE", &cfg.NodeGatewayMaxConnections},
		{"NODE_GATEWAY_MAX_FRAME_BYTES", &cfg.NodeGatewayMaxFrameBytes},
		{"TERMINAL_CONTROL_MAX_OPAQUE_FRAME_BYTES", &cfg.TerminalControlMaxFrameBytes},
		{"TERMINAL_CONTROL_MAX_PEER_QUEUE_FRAMES", &cfg.TerminalControlMaxQueueFrames},
		{"TERMINAL_CONTROL_MAX_PEER_QUEUE_BYTES", &cfg.TerminalControlMaxQueueBytes},
	}
	if cfg.MaxContextBytes, err = nonNegativeInteger("BRIDGE_MAX_CONTEXT_BYTES", cfg.MaxContextBytes); err != nil {
		return Config{}, err
	}
	for _, item := range integers {
		if *item.target, err = positiveInteger(item.key, *item.target); err != nil {
			return Config{}, err
		}
	}
	if cfg.MaxFrameBytes < 64<<10 || cfg.MaxFrameBytes > 16<<20 {
		return Config{}, fmt.Errorf("BRIDGE_MAX_FRAME_BYTES must be between 65536 and 16777216")
	}
	if cfg.MaxContextBytes != 0 && cfg.MaxContextBytes < cfg.MaxFrameBytes {
		return Config{}, fmt.Errorf("BRIDGE_MAX_CONTEXT_BYTES must be zero (unlimited) or at least BRIDGE_MAX_FRAME_BYTES")
	}
	if cfg.StreamEventMaxBytes < cfg.MaxFrameBytes {
		return Config{}, fmt.Errorf("BRIDGE_STREAM_EVENT_MAX_BYTES must be at least BRIDGE_MAX_FRAME_BYTES")
	}
	if cfg.TerminalControlMaxFrameBytes < 1024 || cfg.TerminalControlMaxFrameBytes > 16<<20 {
		return Config{}, fmt.Errorf("TERMINAL_CONTROL_MAX_OPAQUE_FRAME_BYTES must be between 1024 and 16777216")
	}
	return cfg, nil
}

func validIdentifier(value string) bool {
	if len(value) < 1 || len(value) > 128 {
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

func env(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}

func positiveIntEnvOr(key string, fallback int) int {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback
	}
	parsed, err := strconv.Atoi(value)
	if err != nil || parsed < 1 {
		return fallback
	}
	return parsed
}

func durationEnvOr(key string, fallback time.Duration) time.Duration {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback
	}
	parsed, err := time.ParseDuration(value)
	if err != nil || parsed <= 0 {
		return fallback
	}
	return parsed
}

func validPath(value string) bool {
	return strings.HasPrefix(value, "/") && !strings.ContainsAny(value, "?#\r\n") && !strings.Contains(value, "//")
}

func setting(key string) (string, error) {
	value := strings.TrimSpace(os.Getenv(key))
	file := strings.TrimSpace(os.Getenv(key + "_FILE"))
	if value != "" && file != "" {
		return "", fmt.Errorf("%s and %s_FILE cannot both be set", key, key)
	}
	if file == "" {
		return value, nil
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		return "", fmt.Errorf("read %s_FILE: %w", key, err)
	}
	value = strings.TrimSpace(string(raw))
	if value == "" {
		return "", fmt.Errorf("%s_FILE is empty", key)
	}
	return value, nil
}

func decodeKey(name, value string, target *[32]byte) error {
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(value))
	if err != nil || len(raw) != 32 {
		return fmt.Errorf("%s(_FILE) must be 32-byte base64url without padding", name)
	}
	copy(target[:], raw)
	return nil
}

func duration(key string, fallback time.Duration) (time.Duration, error) {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback, nil
	}
	value, err := time.ParseDuration(raw)
	if err != nil || value <= 0 {
		return 0, fmt.Errorf("%s must be a positive duration", key)
	}
	return value, nil
}

func positiveInteger(key string, fallback int) (int, error) {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback, nil
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value <= 0 {
		return 0, fmt.Errorf("%s must be a positive integer", key)
	}
	return value, nil
}

func nonNegativeInteger(key string, fallback int) (int, error) {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback, nil
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value < 0 {
		return 0, fmt.Errorf("%s must be a non-negative integer", key)
	}
	return value, nil
}

func boolean(key string, fallback bool) bool {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	value, err := strconv.ParseBool(raw)
	return err == nil && value
}

func csv(value string) []string {
	seen := map[string]struct{}{}
	result := make([]string, 0)
	for _, item := range strings.Split(value, ",") {
		item = strings.ToLower(strings.TrimSpace(item))
		if item == "" {
			continue
		}
		if _, ok := seen[item]; ok {
			continue
		}
		seen[item] = struct{}{}
		result = append(result, item)
	}
	return result
}

func validateBaseURL(name, value string, originOnly bool) error {
	parsed, err := url.Parse(value)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return fmt.Errorf("%s must be an http or https URL", name)
	}
	if parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return fmt.Errorf("%s contains forbidden URL components", name)
	}
	path := strings.TrimRight(parsed.EscapedPath(), "/")
	if originOnly && path != "" {
		return fmt.Errorf("%s must not contain a path", name)
	}
	if name == "RELAY_INTERNAL_BASE_URL" && path != "" && !strings.EqualFold(path, "/v1") {
		return fmt.Errorf("%s path must be empty or /v1", name)
	}
	return nil
}
