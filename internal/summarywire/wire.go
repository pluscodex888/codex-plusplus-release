// Package summarywire authenticates bounded, platform-funded summary jobs.
// It deliberately has no relationship to client billing or pool-route proofs.
package summarywire

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

const RequestHeader = "X-Aiopentool-Summary-Request"
const ReceiptHeader = "X-Aiopentool-Summary-Receipt"
const RequestDomain = "aiopentool/context-summary/request/v1\x00"
const ReceiptDomain = "aiopentool/context-summary/receipt/v1\x00"
const MaxBodyBytes = 1 << 20

var ErrRejected = errors.New("context summary capability rejected")
var ErrReplay = errors.New("context summary attempt already consumed")

type Claims struct {
	Version         int    `json:"version"`
	KeyID           string `json:"key_id"`
	Purpose         string `json:"purpose"`
	Funding         string `json:"funding"`
	JobID           string `json:"job_id"`
	AttemptID       string `json:"attempt_id"`
	SessionKey      string `json:"session_key"`
	OwnerKey        string `json:"owner_key"`
	Kind            string `json:"kind"`
	OriginalModel   string `json:"original_model"`
	Model           string `json:"model"`
	ReasoningEffort string `json:"reasoning_effort"`
	Pool            string `json:"pool"`
	ProviderID      string `json:"provider_id"`
	SourceDigest    string `json:"source_digest"`
	RequestDigest   string `json:"request_digest"`
	Method          string `json:"method"`
	Path            string `json:"path"`
	MaxOutputTokens int    `json:"max_output_tokens"`
	Nonce           string `json:"nonce"`
	IssuedAt        int64  `json:"issued_at"`
	ExpiresAt       int64  `json:"expires_at"`
}

type Receipt struct {
	Version            int    `json:"version"`
	KeyID              string `json:"key_id"`
	JobID              string `json:"job_id"`
	AttemptID          string `json:"attempt_id"`
	RequestDigest      string `json:"request_digest"`
	SourceDigest       string `json:"source_digest"`
	Pool               string `json:"pool"`
	ProviderID         string `json:"provider_id"`
	Model              string `json:"model"`
	Funding            string `json:"funding"`
	Outcome            string `json:"outcome"`
	UpstreamDispatched *bool  `json:"upstream_dispatched,omitempty"`
	UsageKnown         bool   `json:"usage_known"`
	InputTokens        int64  `json:"input_tokens"`
	OutputTokens       int64  `json:"output_tokens"`
	CacheReadTokens    int64  `json:"cache_read_tokens"`
	CacheWriteTokens   int64  `json:"cache_write_tokens"`
	IssuedAt           int64  `json:"issued_at"`
}

func Digest(body []byte) string { sum := sha256.Sum256(body); return hex.EncodeToString(sum[:]) }

func SignRequest(c Claims, key []byte) (string, error) { return sign(RequestDomain, c, key) }

func sign(domain string, value any, key []byte) (string, error) {
	if len(key) < 32 {
		return "", ErrRejected
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	body := base64.RawURLEncoding.EncodeToString(raw)
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(domain + body))
	return body + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), nil
}

func verify(domain, token string, target any, key []byte) error {
	if len(key) < 32 || len(token) > 16384 {
		return ErrRejected
	}
	parts := strings.Split(token, ".")
	if len(parts) != 2 {
		return ErrRejected
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return ErrRejected
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return ErrRejected
	}
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(domain + parts[0]))
	if !hmac.Equal(mac.Sum(nil), sig) {
		return ErrRejected
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(target) != nil {
		return ErrRejected
	}
	canonical, err := json.Marshal(target)
	if err != nil || !bytes.Equal(raw, canonical) {
		return ErrRejected
	}
	return nil
}

// Gate owns the separate signing secret and a durable replay fence. A repeated
// attempt is refused across process restarts even if it uses a fresh nonce.
type Gate struct {
	keyID string
	key   []byte
	db    *sql.DB
}

func Open(keyID string, key []byte, path string) (*Gate, error) {
	if strings.TrimSpace(keyID) == "" || len(key) < 32 || !filepath.IsAbs(path) {
		return nil, ErrRejected
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	for _, statement := range []string{
		"PRAGMA busy_timeout=1000", "PRAGMA journal_mode=WAL", "PRAGMA synchronous=FULL",
		"CREATE TABLE IF NOT EXISTS summary_attempts (attempt_id TEXT PRIMARY KEY, nonce TEXT UNIQUE NOT NULL, expires_at INTEGER NOT NULL)",
		"CREATE INDEX IF NOT EXISTS summary_attempts_expiry ON summary_attempts(expires_at)",
	} {
		if _, err = db.Exec(statement); err != nil {
			_ = db.Close()
			return nil, err
		}
	}
	return &Gate{keyID: keyID, key: append([]byte(nil), key...), db: db}, nil
}

func OpenFromEnvironment() (*Gate, error) {
	path, keyID := os.Getenv("CONTEXT_SUMMARY_RELAY_KEY_FILE"), os.Getenv("CONTEXT_SUMMARY_RELAY_KEY_ID")
	if path == "" || keyID == "" {
		return nil, ErrRejected
	}
	key, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Open(keyID, bytes.TrimSpace(key), os.Getenv("CONTEXT_SUMMARY_RELAY_NONCE_DB"))
}

func (g *Gate) Close() error {
	if g == nil {
		return nil
	}
	return g.db.Close()
}

func (g *Gate) Verify(ctx context.Context, token, method, path string, body []byte, now time.Time) (Claims, error) {
	var c Claims
	if g == nil || verify(RequestDomain, token, &c, g.key) != nil || c.KeyID != g.keyID || validate(c, method, path, body, now) != nil {
		return c, ErrRejected
	}
	// Never wait behind a full model request: this transaction contains only
	// replay bookkeeping. Expired rows cannot become valid assertions again.
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	tx, err := g.db.BeginTx(ctx, nil)
	if err != nil {
		return c, err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "DELETE FROM summary_attempts WHERE expires_at < ?", now.Unix()-3600); err != nil {
		return c, err
	}
	result, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO summary_attempts(attempt_id,nonce,expires_at) VALUES(?,?,?)", c.AttemptID, c.Nonce, c.ExpiresAt)
	if err != nil {
		return c, err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return c, err
	}
	if n != 1 {
		return c, ErrReplay
	}
	return c, tx.Commit()
}

func validate(c Claims, method, path string, body []byte, now time.Time) error {
	if c.Version != 1 || c.Purpose != "advanced_summary" || c.Funding != "platform" || c.Method != http.MethodPost || method != c.Method || c.Path != "/v1/responses" || path != c.Path || c.IssuedAt > now.Unix()+5 || c.ExpiresAt <= now.Unix() || c.ExpiresAt-c.IssuedAt > 180 || c.ExpiresAt <= c.IssuedAt || c.MaxOutputTokens < 1 || c.MaxOutputTokens > 16384 || len(body) == 0 || len(body) > MaxBodyBytes || Digest(body) != c.RequestDigest {
		return ErrRejected
	}
	for _, s := range []string{c.KeyID, c.JobID, c.AttemptID, c.SessionKey, c.OwnerKey, c.OriginalModel, c.Model, c.ProviderID, c.Nonce} {
		if strings.TrimSpace(s) != s || s == "" || len(s) > 256 || strings.ContainsAny(s, "\r\n\x00") {
			return ErrRejected
		}
	}
	for _, digest := range []string{c.SessionKey, c.OwnerKey, c.SourceDigest, c.RequestDigest} {
		raw, err := hex.DecodeString(digest)
		if err != nil || len(raw) != 32 || strings.ToLower(digest) != digest {
			return ErrRejected
		}
	}
	if len(c.Nonce) < 16 || (c.Pool != "owned" && c.Pool != "virtual") {
		return ErrRejected
	}
	switch c.Kind {
	case "astra":
		if c.Model != "gpt-6-astra" || c.ReasoningEffort != "high" {
			return ErrRejected
		}
	case "original_model_fallback":
		if c.Model != c.OriginalModel {
			return ErrRejected
		}
	default:
		return ErrRejected
	}
	// Accept only the server's bounded text summarization shape. Unknown keys,
	// tools, previous_response_id, encrypted histories and streaming are denied.
	var request struct {
		Model        string `json:"model"`
		Instructions string `json:"instructions"`
		Input        string `json:"input"`
		Reasoning    *struct {
			Effort string `json:"effort"`
		} `json:"reasoning,omitempty"`
		MaxOutputTokens int  `json:"max_output_tokens"`
		Stream          bool `json:"stream"`
		Store           bool `json:"store"`
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&request) != nil || decoder.Decode(&struct{}{}) != io.EOF || request.Model != c.Model || request.MaxOutputTokens != c.MaxOutputTokens || request.Stream || request.Store || strings.TrimSpace(request.Instructions) == "" || strings.TrimSpace(request.Input) == "" || len(request.Input)+len(request.Instructions) > 512<<10 {
		return ErrRejected
	}
	effort := ""
	if request.Reasoning != nil {
		effort = request.Reasoning.Effort
	}
	if effort != c.ReasoningEffort {
		return ErrRejected
	}
	return nil
}

func (g *Gate) SignReceipt(c Claims, receipt Receipt) (string, error) {
	if g == nil || c.KeyID != g.keyID {
		return "", ErrRejected
	}
	receipt.Version, receipt.KeyID, receipt.JobID, receipt.AttemptID = 1, g.keyID, c.JobID, c.AttemptID
	receipt.RequestDigest, receipt.SourceDigest = c.RequestDigest, c.SourceDigest
	receipt.Pool, receipt.ProviderID, receipt.Model, receipt.Funding = c.Pool, c.ProviderID, c.Model, "platform"
	receipt.IssuedAt = time.Now().Unix()
	return sign(ReceiptDomain, receipt, g.key)
}

func VerifyReceipt(token string, key []byte) (Receipt, error) {
	var r Receipt
	err := verify(ReceiptDomain, token, &r, key)
	return r, err
}
