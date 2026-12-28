// Package levelwire authenticates routing identity assertions between New API and CLI Proxy.
package levelwire

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

const KeyFileEnv = "USER_LEVEL_SIGNING_KEY_FILE"
const SignatureHeader = "X-Answer-Level-Signature"
const TimestampHeader = "X-Answer-Level-Timestamp"
const NonceHeader = "X-Answer-Level-Nonce"

var SignedHeaders = []string{
	"X-Answer-User-ID", "X-Answer-External-User-ID", "X-Answer-Registered-Email", "X-Answer-User-Level",
	"X-Answer-User-Level-Business-Date", "X-Answer-User-Level-Score",
	"X-Answer-User-Level-Input-Version", "X-Answer-User-Level-Stale",
	"X-Answer-User-Level-Expired", "X-Answer-User-Level-Computed-At",
	"X-AIO-Credential-Group", "Session_id", "Session-Id", "X-Session-ID", "X-Client-Request-Id", "X-Answer-Level-Method", "X-Answer-Level-Path", TimestampHeader, NonceHeader,
}

func LoadKey() ([]byte, error) {
	path := strings.TrimSpace(os.Getenv(KeyFileEnv))
	if path == "" {
		return nil, errors.New("routing identity signing key is not configured")
	}
	key, err := os.ReadFile(path)
	if err != nil {
		return nil, errors.New("routing identity signing key is unavailable")
	}
	key = []byte(strings.TrimSpace(string(key)))
	if len(key) < 32 || len(key) > 4096 {
		return nil, errors.New("routing identity signing key size is invalid")
	}
	return key, nil
}

func canonical(headers http.Header) (string, error) {
	parts := []string{"answer-user-level-v1"}
	names := append([]string(nil), SignedHeaders...)
	if protocol := headers.Get(ProtocolHeader); protocol != "" {
		if protocol != RoutingProtocolV2 || len(headers.Values(ProtocolHeader)) != 1 {
			return "", errors.New("unsupported routing protocol")
		}
		parts[0] = "answer-user-routing-v2"
		names = append(names, routingV2Headers...)
	}
	for _, name := range names {
		values := headers.Values(name)
		if len(values) > 1 {
			return "", errors.New("duplicate routing identity header")
		}
		value := headers.Get(name)
		if len(value) > 4096 || strings.ContainsAny(value, "\r\n") {
			return "", errors.New("invalid routing identity field")
		}
		parts = append(parts, value)
	}
	return strings.Join(parts, "\n"), nil
}

// Sign overwrites authentication headers after all client-controlled overrides.
func Sign(headers http.Header, key []byte, now time.Time) error {
	if len(key) < 32 {
		return errors.New("routing identity signing key is invalid")
	}
	nonce := make([]byte, 24)
	if _, err := rand.Read(nonce); err != nil {
		return err
	}
	headers.Set(TimestampHeader, strconv.FormatInt(now.Unix(), 10))
	headers.Set(NonceHeader, hex.EncodeToString(nonce))
	payload, err := canonical(headers)
	if err != nil {
		return err
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(payload))
	headers.Set(SignatureHeader, hex.EncodeToString(mac.Sum(nil)))
	return nil
}

func Verify(headers http.Header, key []byte, now time.Time) error {
	if len(key) < 32 {
		return errors.New("routing identity signing key is invalid")
	}
	timestamp, err := strconv.ParseInt(headers.Get(TimestampHeader), 10, 64)
	if err != nil || timestamp < now.Unix()-60 || timestamp > now.Unix()+60 {
		return errors.New("routing identity timestamp expired")
	}
	nonce, err := hex.DecodeString(headers.Get(NonceHeader))
	if err != nil || len(nonce) != 24 {
		return errors.New("invalid routing identity nonce")
	}
	signature, err := hex.DecodeString(headers.Get(SignatureHeader))
	if err != nil || len(signature) != sha256.Size || len(headers.Values(SignatureHeader)) != 1 {
		return errors.New("invalid routing identity signature")
	}
	payload, err := canonical(headers)
	if err != nil {
		return err
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(payload))
	if !hmac.Equal(signature, mac.Sum(nil)) {
		return errors.New("invalid routing identity signature")
	}
	if headers.Get("X-Answer-User-ID") == "" {
		return errors.New("routing identity user is missing")
	}
	return nil
}

// Clear prevents an unsigned caller from contributing any trusted identity field.
func Clear(headers http.Header) {
	for _, name := range SignedHeaders {
		if strings.HasPrefix(name, "X-Answer-") {
			headers.Del(name)
		}
	}
	headers.Del(SignatureHeader)
	headers.Del(ProtocolHeader)
	for _, name := range routingV2Headers {
		if strings.HasPrefix(name, "X-Answer-") {
			headers.Del(name)
		}
	}
}
