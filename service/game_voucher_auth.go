package service

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/model"
)

const GameVoucherPath = "/api/internal/game/vouchers"

var ErrGameVoucherAuth = errors.New("game voucher authentication failed")

// Leave five bytes for the isolated "game:" durable nonce namespace.
var gameVoucherAppPattern = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,59}$`)

type GameVoucherAuthConfig struct {
	AppID string
	Key   []byte
}

// Dedicated server credential. Never reuse user JWTs, agent credit keys or
// expose this key to H5. Disabled unless explicitly configured by deployment.
func LoadGameVoucherAuthConfig() (GameVoucherAuthConfig, error) {
	if os.Getenv("GAME_VOUCHER_ENABLED") != "true" {
		return GameVoucherAuthConfig{}, errors.New("game vouchers disabled")
	}
	app := os.Getenv("GAME_VOUCHER_APP_ID")
	path := os.Getenv("GAME_VOUCHER_HMAC_KEY_FILE")
	if !gameVoucherAppPattern.MatchString(app) || path == "" {
		return GameVoucherAuthConfig{}, errors.New("game voucher credential not configured")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return GameVoucherAuthConfig{}, errors.New("game voucher credential unavailable")
	}
	key, err := hex.DecodeString(strings.TrimSpace(string(raw)))
	if err != nil || len(key) != 32 {
		return GameVoucherAuthConfig{}, errors.New("game voucher key must be 32 hex-encoded bytes")
	}
	return GameVoucherAuthConfig{AppID: app, Key: key}, nil
}

// The request target includes the full escaped path and query. Every field
// affecting money is bound by the body hash; a fresh nonce is used on retry,
// while the business request_id stays unchanged.
func GameVoucherSignature(key []byte, method, target, app, timestamp, nonce string, body []byte) string {
	digest := sha256.Sum256(body)
	canonical := strings.Join([]string{"game-voucher-v1", method, target, app, timestamp, nonce, hex.EncodeToString(digest[:])}, "\n")
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(canonical))
	return hex.EncodeToString(mac.Sum(nil))
}

func VerifyGameVoucherRequest(req *http.Request, body []byte, config GameVoucherAuthConfig, now time.Time) error {
	if req == nil || req.URL == nil || len(config.Key) != 32 || !gameVoucherAppPattern.MatchString(config.AppID) || !strings.HasPrefix(req.URL.Path, GameVoucherPath+"/") {
		return ErrGameVoucherAuth
	}
	values := make([]string, 4)
	for i, header := range []string{"X-Game-App", "X-Game-Timestamp", "X-Game-Nonce", "X-Game-Signature"} {
		items := req.Header.Values(header)
		if len(items) != 1 || strings.TrimSpace(items[0]) != items[0] {
			return ErrGameVoucherAuth
		}
		values[i] = items[0]
	}
	if values[0] != config.AppID {
		return ErrGameVoucherAuth
	}
	stamp, err := strconv.ParseInt(values[1], 10, 64)
	if err != nil || stamp < now.Unix()-300 || stamp > now.Unix()+300 {
		return ErrGameVoucherAuth
	}
	nonce, err := hex.DecodeString(values[2])
	if err != nil || len(nonce) != 24 || values[2] != strings.ToLower(values[2]) {
		return ErrGameVoucherAuth
	}
	signature, err := hex.DecodeString(values[3])
	if err != nil || len(signature) != sha256.Size {
		return ErrGameVoucherAuth
	}
	expected, _ := hex.DecodeString(GameVoucherSignature(config.Key, req.Method, req.URL.RequestURI(), config.AppID, values[1], values[2], body))
	if !hmac.Equal(expected, signature) {
		return ErrGameVoucherAuth
	}
	// Separate namespace prevents collision with existing agent-credit nonces.
	if err := model.ConsumeAgentQuotaCreditNonce("game:"+config.AppID, "v1", values[2], now, 11*time.Minute); err != nil {
		if errors.Is(err, model.ErrAgentQuotaCreditNonceReplay) {
			return ErrGameVoucherAuth
		}
		return err
	}
	return nil
}
