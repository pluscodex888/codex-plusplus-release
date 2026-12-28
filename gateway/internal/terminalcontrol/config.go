package terminalcontrol

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
)

type Config struct {
	Active               bool
	RemoteControlEnabled bool
	ListenAddress        string
	HTTPListenAddress    string
	AnswerBaseURL        string
	AnswerHMACKey        []byte
	AnswerHMACKeyID      string
	InboundHMACKey       []byte
	InboundHMACKeyID     string
	MTLSCA               string
	MTLSCert             string
	MTLSKey              string
	AllowInsecure        bool
	MaxOpaqueFrameBytes  int
	PresenceTTL          time.Duration
	EdgeTicketTTL        time.Duration
}

func LoadConfig() (Config, error) {
	key, err := readSetting("TERMINAL_CONTROL_ANSWER_OUTBOUND_HMAC_KEY")
	if err != nil {
		return Config{}, err
	}
	if strings.HasPrefix(key, "base64:") {
		raw, decodeErr := base64.StdEncoding.DecodeString(strings.TrimPrefix(key, "base64:"))
		if decodeErr != nil {
			return Config{}, decodeErr
		}
		key = string(raw)
	}
	inboundKey, err := readSetting("TERMINAL_CONTROL_INBOUND_HMAC_KEY")
	if err != nil {
		return Config{}, err
	}
	if strings.HasPrefix(inboundKey, "base64:") {
		raw, decodeErr := base64.StdEncoding.DecodeString(strings.TrimPrefix(inboundKey, "base64:"))
		if decodeErr != nil {
			return Config{}, decodeErr
		}
		inboundKey = string(raw)
	}
	cfg := Config{
		Active:               boolEnv("TERMINAL_CONTROL_ACTIVE", true),
		RemoteControlEnabled: boolEnv("TERMINAL_CONTROL_REMOTE_CONTROL_ENABLED", false),
		ListenAddress:        envValue("TERMINAL_CONTROL_LISTEN_ADDR", "127.0.0.1:19700"),
		HTTPListenAddress:    envValue("TERMINAL_CONTROL_HTTP_LISTEN_ADDR", "127.0.0.1:19701"),
		AnswerBaseURL:        strings.TrimRight(strings.TrimSpace(os.Getenv("TERMINAL_CONTROL_ANSWER_BASE_URL")), "/"),
		AnswerHMACKey:        []byte(key),
		AnswerHMACKeyID:      strings.TrimSpace(os.Getenv("TERMINAL_CONTROL_ANSWER_OUTBOUND_HMAC_KEY_ID")),
		InboundHMACKey:       []byte(inboundKey),
		InboundHMACKeyID:     strings.TrimSpace(os.Getenv("TERMINAL_CONTROL_INBOUND_HMAC_KEY_ID")),
		MTLSCA:               strings.TrimSpace(os.Getenv("TERMINAL_CONTROL_MTLS_CA")),
		MTLSCert:             strings.TrimSpace(os.Getenv("TERMINAL_CONTROL_MTLS_CERT")),
		MTLSKey:              strings.TrimSpace(os.Getenv("TERMINAL_CONTROL_MTLS_KEY")),
		AllowInsecure:        boolEnv("TERMINAL_CONTROL_ALLOW_INSECURE", false),
		MaxOpaqueFrameBytes:  intEnv("TERMINAL_CONTROL_MAX_OPAQUE_FRAME_BYTES", 1<<20),
		PresenceTTL:          durationEnv("TERMINAL_CONTROL_PRESENCE_TTL", 65*time.Second),
		EdgeTicketTTL:        durationEnv("TERMINAL_CONTROL_EDGE_TICKET_TTL", 60*time.Second),
	}
	if !cfg.Active {
		return cfg, nil
	}
	if cfg.AnswerBaseURL == "" || len(cfg.AnswerHMACKey) < 32 || len(cfg.InboundHMACKey) < 32 {
		return Config{}, errors.New("terminal-control Answer direct origin and bidirectional HMAC keys are required")
	}
	if !strings.HasPrefix(cfg.AnswerBaseURL, "http://") && !strings.HasPrefix(cfg.AnswerBaseURL, "https://") {
		return Config{}, errors.New("terminal-control Answer base URL must be HTTP(S)")
	}
	if !cfg.AllowInsecure && (cfg.MTLSCA == "" || cfg.MTLSCert == "" || cfg.MTLSKey == "") {
		return Config{}, errors.New("terminal-control mTLS CA, certificate, and key are required")
	}
	if cfg.MaxOpaqueFrameBytes < 1024 || cfg.MaxOpaqueFrameBytes > 16<<20 {
		return Config{}, errors.New("terminal-control max frame is out of range")
	}
	return cfg, nil
}

func (c Config) GRPCOptions() ([]grpc.ServerOption, error) {
	if c.AllowInsecure {
		return nil, nil
	}
	certificate, err := tls.LoadX509KeyPair(c.MTLSCert, c.MTLSKey)
	if err != nil {
		return nil, fmt.Errorf("load terminal-control certificate: %w", err)
	}
	caBytes, err := os.ReadFile(c.MTLSCA)
	if err != nil {
		return nil, fmt.Errorf("read terminal-control CA: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caBytes) {
		return nil, errors.New("terminal-control CA is invalid")
	}
	tlsConfig := &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{certificate},
		ClientAuth:   tls.RequireAndVerifyClientCert,
		ClientCAs:    pool,
	}
	return []grpc.ServerOption{grpc.Creds(credentials.NewTLS(tlsConfig))}, nil
}

func readSetting(name string) (string, error) {
	inline := strings.TrimSpace(os.Getenv(name))
	file := strings.TrimSpace(os.Getenv(name + "_FILE"))
	if inline != "" && file != "" {
		return "", fmt.Errorf("%s and %s_FILE cannot both be set", name, name)
	}
	if file == "" {
		return inline, nil
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(raw)), nil
}

func envValue(name, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(name)); value != "" {
		return value
	}
	return fallback
}

func boolEnv(name string, fallback bool) bool {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return fallback
	}
	value, err := strconv.ParseBool(raw)
	return err == nil && value
}

func intEnv(name string, fallback int) int {
	raw := strings.TrimSpace(os.Getenv(name))
	value, err := strconv.Atoi(raw)
	if raw == "" || err != nil {
		return fallback
	}
	return value
}

func durationEnv(name string, fallback time.Duration) time.Duration {
	raw := strings.TrimSpace(os.Getenv(name))
	value, err := time.ParseDuration(raw)
	if raw == "" || err != nil || value <= 0 {
		return fallback
	}
	return value
}
