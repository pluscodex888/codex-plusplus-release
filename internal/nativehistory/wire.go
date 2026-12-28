// Package nativehistory authenticates a request-local portable input copy.
// It does not persist history, execute tools, or grant model-call authority.
package nativehistory

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/levelwire"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const (
	Field         = "_codexpp_native_history"
	Domain        = "aiopentool/native-checkpoint/portable/v1\x00"
	MetadataKey   = "__verified_native_history"
	Capability    = "native-checkpoint-portable-v1"
	MaxInputBytes = 2 << 20
	MaxTokenBytes = 16 << 10
	MaxBodyBytes  = 16 << 20
)

var ErrRejected = errors.New("native_history_contract_rejected")

// Claims field order is shared with the New API sender. The MAC covers the
// base64url encoding of this exact canonical JSON under its independent domain.
type Claims struct {
	Version             int    `json:"version"`
	KeyID               string `json:"key_id"`
	OwnerID             string `json:"owner_id"`
	SessionID           string `json:"session_id"`
	Branch              string `json:"branch"`
	Epoch               int64  `json:"epoch"`
	SourceRevision      int64  `json:"source_revision"`
	SourceDigest        string `json:"source_digest"`
	OriginalInputDigest string `json:"original_input_digest"`
	PortableInputDigest string `json:"portable_input_digest"`
	Method              string `json:"method"`
	Path                string `json:"path"`
	IssuedAt            int64  `json:"issued_at"`
	ExpiresAt           int64  `json:"expires_at"`
	IdentityNonce       string `json:"identity_nonce"`
}

type Envelope struct {
	Token string          `json:"token"`
	Input json.RawMessage `json:"input"`
}

type Identity struct {
	Verified                                bool
	OwnerID, SessionID, Nonce, Method, Path string
}

// Verified keeps source text private even when generic metadata is formatted.
// It can only be constructed by Verify after all bindings have been checked.
type Verified struct {
	claims       Claims
	input        []byte
	tokenDigest  string
	rejectionKey []byte
}

func (*Verified) String() string     { return "[verified native history redacted]" }
func (v *Verified) GoString() string { return v.String() }
func (*Verified) MarshalJSON() ([]byte, error) {
	return []byte(`"[verified native history redacted]"`), nil
}

func Digest(raw []byte) string { d := sha256.Sum256(raw); return hex.EncodeToString(d[:]) }

func Sign(c Claims, key []byte) (string, error) {
	if len(key) < 32 || len(key) > 4096 {
		return "", ErrRejected
	}
	raw, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	encoded := base64.RawURLEncoding.EncodeToString(raw)
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(Domain + encoded))
	token := encoded + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if len(token) > MaxTokenBytes {
		return "", ErrRejected
	}
	return token, nil
}

func LoadKey() (string, []byte, error) {
	id, path := os.Getenv("CONTEXT_SUMMARY_RELAY_KEY_ID"), os.Getenv("CONTEXT_SUMMARY_RELAY_KEY_FILE")
	// Only wholly absent summary configuration uses the already mounted
	// identity key. A partial or unreadable explicit pair must fail closed.
	if id == "" && path == "" {
		id = "levelwire-v1"
		path = strings.TrimSpace(os.Getenv(levelwire.KeyFileEnv))
	}
	if !validText(id, 128) || path == "" {
		return "", nil, ErrRejected
	}
	f, err := os.Open(path)
	if err != nil {
		return "", nil, ErrRejected
	}
	defer f.Close()
	key, err := io.ReadAll(io.LimitReader(f, 4097))
	if err != nil || len(key) > 4096 {
		return "", nil, ErrRejected
	}
	key = bytes.TrimSpace(key)
	if len(key) < 32 {
		return "", nil, ErrRejected
	}
	return id, key, nil
}

func HasField(body []byte) bool {
	// Inspect decodable keys even when a malformed suffix makes the whole
	// document invalid; escaped private keys must not bypass rejection.
	found := !gjson.ValidBytes(body) && bytes.Contains(body, []byte(Field))
	gjson.ParseBytes(body).ForEach(func(k, v gjson.Result) bool {
		if k.String() == Field {
			found = true
		}
		return true
	})
	return found
}

// Extract removes the internal field from a copy, never the caller's wire
// bytes. The original body must remain available until any pool proof passes.
func Extract(body []byte) ([]byte, *Envelope, error) {
	if !HasField(body) {
		return body, nil, nil
	}
	if len(body) > MaxBodyBytes || !gjson.ValidBytes(body) || !gjson.ParseBytes(body).IsObject() {
		return nil, nil, ErrRejected
	}
	fields, inputs := 0, 0
	var envelopeRaw string
	gjson.ParseBytes(body).ForEach(func(k, v gjson.Result) bool {
		switch k.String() {
		case Field:
			fields++
			envelopeRaw = v.Raw
		case "input":
			inputs++
		}
		return true
	})
	if fields != 1 || inputs != 1 || len(envelopeRaw) > MaxInputBytes+MaxTokenBytes+128 {
		return nil, nil, ErrRejected
	}
	var e Envelope
	decoder := json.NewDecoder(strings.NewReader(envelopeRaw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&e) != nil || decoder.Decode(&struct{}{}) != io.EOF || len(e.Token) > MaxTokenBytes || len(e.Input) == 0 || len(e.Input) > MaxInputBytes || !gjson.ParseBytes(e.Input).IsArray() {
		return nil, nil, ErrRejected
	}
	seen := map[string]bool{}
	duplicate := false
	gjson.Parse(envelopeRaw).ForEach(func(k, v gjson.Result) bool {
		if seen[k.String()] {
			duplicate = true
		}
		seen[k.String()] = true
		return true
	})
	if duplicate {
		return nil, nil, ErrRejected
	}
	clean, err := sjson.DeleteBytes(body, Field)
	if err != nil {
		return nil, nil, ErrRejected
	}
	return clean, &e, nil
}

// SanitizeLog never returns an unparseable body. Rejected malformed/duplicate
// contracts must not reach full-body error logs, even before authentication.
func SanitizeLog(body []byte) []byte {
	if len(body) == 0 {
		return nil
	}
	if !gjson.ValidBytes(body) {
		return nil
	}
	if !HasPrivateField(body) {
		return body
	}
	if HasGapField(body) {
		clean, _, err := ExtractGap(body)
		if err != nil {
			return nil
		}
		return clean
	}
	clean, _, err := Extract(body)
	if err != nil {
		return nil
	}
	return clean
}

func Verify(e *Envelope, originalInput []byte, id Identity, keyID string, key []byte, now time.Time) (*Verified, error) {
	reject := func() (*Verified, error) { return nil, ErrRejected }
	if e == nil || !id.Verified || len(e.Token) > MaxTokenBytes || len(e.Input) == 0 || len(e.Input) > MaxInputBytes || len(originalInput) == 0 || len(originalInput) > MaxBodyBytes || len(key) < 32 || len(key) > 4096 {
		return reject()
	}
	parts := strings.Split(e.Token, ".")
	if len(parts) != 2 {
		return reject()
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return reject()
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return reject()
	}
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(Domain + parts[0]))
	if !hmac.Equal(mac.Sum(nil), sig) {
		return reject()
	}
	var c Claims
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&c) != nil || decoder.Decode(&struct{}{}) != io.EOF {
		return reject()
	}
	canonical, err := json.Marshal(c)
	if err != nil || !bytes.Equal(raw, canonical) {
		return reject()
	}
	owner, err := strconv.ParseInt(c.OwnerID, 10, 64)
	if err != nil || owner <= 0 || strconv.FormatInt(owner, 10) != c.OwnerID || c.OwnerID != id.OwnerID || c.SessionID != id.SessionID || c.IdentityNonce != id.Nonce || c.Version != 1 || c.KeyID != keyID || c.Epoch < 1 || c.SourceRevision < 1 || !validText(c.KeyID, 128) || !validText(c.SessionID, 128) || !validText(c.Branch, 128) || !validText(c.IdentityNonce, 128) {
		return reject()
	}
	if c.Method != http.MethodPost || c.Method != id.Method || c.Path != id.Path || !allowedPath(c.Path) || c.ExpiresAt <= now.Unix() || c.IssuedAt > now.Unix()+5 || c.ExpiresAt <= c.IssuedAt || c.ExpiresAt-c.IssuedAt > 60 {
		return reject()
	}
	for _, d := range []string{c.SourceDigest, c.OriginalInputDigest, c.PortableInputDigest} {
		raw, err := hex.DecodeString(d)
		if err != nil || len(raw) != sha256.Size || strings.ToLower(d) != d {
			return reject()
		}
	}
	if c.OriginalInputDigest != Digest(originalInput) || c.PortableInputDigest != Digest(e.Input) || !gjson.ValidBytes(e.Input) || !gjson.ParseBytes(e.Input).IsArray() || hasOpaqueInput(e.Input) {
		return reject()
	}
	return &Verified{claims: c, input: bytes.Clone(e.Input), tokenDigest: Digest([]byte(e.Token)), rejectionKey: bytes.Clone(key)}, nil
}

func validText(s string, n int) bool {
	return s != "" && len(s) <= n && strings.TrimSpace(s) == s && !strings.ContainsAny(s, "\x00\r\n")
}
func allowedPath(path string) bool {
	switch path {
	case "/v1/responses", "/backend-api/codex/responses", "/v1/glm-gateway/responses", "/v1/glm-gateway/private-round/responses":
		return true
	}
	return false
}

// Project replaces input in a fresh copy only when this exact signed original
// is still present. Repeated leaves can reuse the same immutable authorization.
func (v *Verified) Project(body []byte) ([]byte, bool) {
	if v == nil || Digest([]byte(gjson.GetBytes(body, "input").Raw)) != v.claims.OriginalInputDigest {
		return body, false
	}
	out, err := sjson.SetRawBytes(bytes.Clone(body), "input", v.input)
	if err != nil {
		return body, false
	}
	// The authenticated projection is a complete readable prefix. Keeping a
	// provider continuation reference could reinsert the old opaque prefix or
	// attach this derived request to a different provider's conversation.
	for _, field := range []string{"previous_response_id", "conversation"} {
		out, err = sjson.DeleteBytes(out, field)
		// DeleteBytes removes one occurrence. A duplicate (including an
		// escaped spelling) must not leave a hidden provider-state reference.
		if err != nil || gjson.GetBytes(out, field).Exists() {
			return body, false
		}
	}
	return out, true
}

var _ fmt.GoStringer = (*Verified)(nil)

// Portable input must already be readable. A valid MAC cannot turn another
// provider's unresolved checkpoint into a portable history representation.
func hasOpaqueInput(input []byte) bool {
	for _, item := range gjson.ParseBytes(input).Array() {
		if item.Get("type").String() == "compaction" || item.Get("encrypted_content").Exists() || item.Get("encrypted_reasoning").Exists() {
			return true
		}
	}
	return false
}
