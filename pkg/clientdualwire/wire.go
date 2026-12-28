// Package clientdualwire mirrors CLIProxyAPI's client-native-dual-v1 contract.
// It signs alternatives and verifies completed-result attestations only. It
// loads no credential, sends no request and grants no billing/dispatch authority.
package clientdualwire

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const (
	Field         = "_codexpp_client_native_dual"
	Capability    = "client-native-dual-v1"
	ReceiptHeader = "X-AiOpenTool-Client-Native-Attestation"
	ReceiptField  = "_codexpp_client_native_attestation"
	MaxBodyBytes  = 16 << 20
	MaxTokenBytes = 16 << 10
	offerDomain   = "aiopentool/client-native-dual/offer/v1\x00"
	receiptDomain = "aiopentool/client-native-dual/attestation/v1\x00"
)

var ErrContract = errors.New("client_native_dual_contract_invalid")

// Field order is part of the canonical signed JSON shared with CLIProxyAPI.
type Scope struct {
	OwnerID       string `json:"owner_id"`
	SessionSHA256 string `json:"session_sha256"`
	Branch        string `json:"branch"`
	Epoch         int64  `json:"epoch"`
	CycleID       string `json:"cycle_id"`
	SourceSHA256  string `json:"source_sha256"`
}

type Claims struct {
	Version           int    `json:"version"`
	KeyID             string `json:"key_id"`
	Scope             Scope  `json:"scope"`
	RequestID         string `json:"request_id"`
	CommonInputSHA256 string `json:"common_input_sha256"`
	NativeInputSHA256 string `json:"native_input_sha256,omitempty"`
	ExpectedDomain    string `json:"expected_domain,omitempty"`
	RequireDomain     string `json:"require_domain,omitempty"`
	NonInputSHA256    string `json:"non_input_sha256"`
	Method            string `json:"method"`
	Path              string `json:"path"`
	IdentityNonce     string `json:"identity_nonce"`
	IssuedAt          int64  `json:"issued_at"`
	ExpiresAt         int64  `json:"expires_at"`
}

type envelope struct {
	Token       string          `json:"token"`
	NativeInput json.RawMessage `json:"native_input,omitempty"`
}

// PreparedRequest belongs to one frozen internal invocation. Body is a fresh
// allocation; the host binds its actual sent bytes to its own dispatch ledger.
// IngressDeliverySHA256 includes the signed offer, not the physical projection.
type PreparedRequest struct {
	Body                  []byte
	Claims                Claims
	OfferSHA256           string
	IngressDeliverySHA256 string
}

func (PreparedRequest) String() string     { return "[prepared client native alternatives redacted]" }
func (p PreparedRequest) GoString() string { return p.String() }
func (PreparedRequest) MarshalJSON() ([]byte, error) {
	return []byte(`"[prepared client native alternatives redacted]"`), nil
}

// BuildRequest preserves the ordinary readable input and adds an independently
// signed alternative. Empty nativeInput is capture-only, never an inferred cache
// match. Supplied input/non-input hashes are replaced by actual canonical hashes.
func BuildRequest(c Claims, commonBody, nativeInput, key []byte) (PreparedRequest, error) {
	var empty PreparedRequest
	fields, ok := responseJSON(commonBody)
	if !ok || !readableInput(fields["input"]) || len(nativeInput) > 0 && !validInput(nativeInput) ||
		(len(nativeInput) > 0) != (c.ExpectedDomain != "") {
		return empty, ErrContract
	}
	if len(nativeInput) > 0 {
		normalized, err := common.Marshal(json.RawMessage(nativeInput))
		if err != nil {
			return empty, ErrContract
		}
		nativeInput = normalized
	}
	c.CommonInputSHA256, c.NonInputSHA256 = Digest(fields["input"]), nonInputDigest(fields)
	c.NativeInputSHA256 = ""
	if len(nativeInput) > 0 {
		c.NativeInputSHA256 = Digest(nativeInput)
	}
	if !validClaims(c, time.Unix(c.IssuedAt, 0)) {
		return empty, ErrContract
	}
	token, err := sign(c, offerDomain, key)
	if err != nil {
		return empty, err
	}
	raw, err := common.Marshal(envelope{Token: token, NativeInput: bytes.Clone(nativeInput)})
	if err != nil {
		return empty, ErrContract
	}
	body, err := sjson.SetRawBytes(commonBody, Field, raw)
	if err != nil || len(body) > MaxBodyBytes {
		return empty, ErrContract
	}
	return PreparedRequest{Body: body, Claims: c, OfferSHA256: Digest([]byte(token)), IngressDeliverySHA256: Digest(body)}, nil
}

type PoolBinding struct {
	RequestDigest string `json:"request_digest"`
	PlanRevision  string `json:"plan_revision"`
	StageIndex    int    `json:"stage_index"`
	Nonce         string `json:"nonce"`
}

type Attestation struct {
	Version                int         `json:"version"`
	KeyID                  string      `json:"key_id"`
	Scope                  Scope       `json:"scope"`
	RequestID              string      `json:"request_id"`
	OfferSHA256            string      `json:"offer_sha256"`
	IngressDeliverySHA256  string      `json:"ingress_delivery_sha256"`
	PhysicalDeliverySHA256 string      `json:"physical_delivery_sha256"`
	Domain                 string      `json:"domain"`
	Model                  string      `json:"model"`
	EndpointFamily         string      `json:"endpoint_family"`
	Selected               string      `json:"selected"`
	OutputSHA256           string      `json:"output_sha256"`
	Pool                   PoolBinding `json:"pool"`
	IssuedAt               int64       `json:"issued_at"`
	ExpiresAt              int64       `json:"expires_at"`
}

type Expectation struct {
	Scope                                                       Scope
	RequestID, OfferSHA256, IngressDeliverySHA256, OutputSHA256 string
	Pool                                                        PoolBinding
}

// VerifyAttestation binds the complete actual response bytes and the existing
// pool stage identity. The host must separately join the authentic SETTLED pool
// receipt, actual billed model and final attempt, and check current scope/epoch.
// This proof alone cannot settle/refund an invocation or authorize native reuse.
func VerifyAttestation(token, keyID string, key []byte, expected Expectation, now time.Time) (Attestation, error) {
	var c Attestation
	if verify(token, receiptDomain, key, &c) != nil || c.Version != 1 || c.KeyID != keyID || !validTime(c.IssuedAt, c.ExpiresAt, now) || !validScope(c.Scope) || !validPool(c.Pool) ||
		!validDigest(c.IngressDeliverySHA256) || !validDigest(c.PhysicalDeliverySHA256) || !validDigest(c.OfferSHA256) || !validDigest(c.Domain) || !validDigest(c.OutputSHA256) || !validText(c.Model, 256) ||
		!validEndpointFamily(c.EndpointFamily) || (c.Selected != "common" && c.Selected != "native") ||
		c.Scope != expected.Scope || c.RequestID != expected.RequestID || c.OfferSHA256 != expected.OfferSHA256 || c.IngressDeliverySHA256 != expected.IngressDeliverySHA256 ||
		c.OutputSHA256 != expected.OutputSHA256 || c.Pool != expected.Pool || c.Pool.RequestDigest != c.IngressDeliverySHA256 {
		return Attestation{}, ErrContract
	}
	return c, nil
}

func Digest(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func validScope(s Scope) bool {
	return validText(s.OwnerID, 128) && validDigest(s.SessionSHA256) && validText(s.Branch, 128) && s.Epoch > 0 && validText(s.CycleID, 128) && validDigest(s.SourceSHA256)
}

func validClaims(c Claims, now time.Time) bool {
	return c.Version == 1 && validText(c.KeyID, 128) && validScope(c.Scope) && validText(c.RequestID, 128) && validDigest(c.CommonInputSHA256) && validDigest(c.NonInputSHA256) &&
		(c.RequireDomain == "" || validDigest(c.RequireDomain) && c.Path == "/v1/responses/compact") &&
		((c.ExpectedDomain == "" && c.NativeInputSHA256 == "") || (validDigest(c.ExpectedDomain) && validDigest(c.NativeInputSHA256))) && c.Method == http.MethodPost &&
		(c.Path == "/v1/responses" || c.Path == "/v1/responses/compact" || c.Path == "/v1/server-assistant/responses") && validText(c.IdentityNonce, 256) && validTime(c.IssuedAt, c.ExpiresAt, now)
}

func validTime(issued, expires int64, now time.Time) bool {
	return issued > 0 && expires > issued && expires-issued <= 300 && now.Unix() >= issued-5 && now.Unix() < expires
}

func validPool(p PoolBinding) bool {
	return validDigest(p.RequestDigest) && validText(p.PlanRevision, 128) && p.StageIndex >= 0 && p.StageIndex <= 16 && validText(p.Nonce, 256)
}

func sign(value any, domain string, key []byte) (string, error) {
	if len(key) < 32 || len(key) > 4096 {
		return "", ErrContract
	}
	raw, err := common.Marshal(value)
	if err != nil {
		return "", ErrContract
	}
	encoded := base64.RawURLEncoding.EncodeToString(raw)
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(domain + encoded))
	token := encoded + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if len(token) > MaxTokenBytes {
		return "", ErrContract
	}
	return token, nil
}

func verify(token, domain string, key []byte, target any) error {
	if len(key) < 32 || len(key) > 4096 || len(token) == 0 || len(token) > MaxTokenBytes {
		return ErrContract
	}
	parts := strings.Split(token, ".")
	if len(parts) != 2 {
		return ErrContract
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return ErrContract
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return ErrContract
	}
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(domain + parts[0]))
	if !hmac.Equal(mac.Sum(nil), sig) || decode(raw, target) != nil {
		return ErrContract
	}
	canonical, err := common.Marshal(target)
	if err != nil || !bytes.Equal(canonical, raw) {
		return ErrContract
	}
	return nil
}

func decode(raw []byte, target any) error {
	if len(raw) > MaxBodyBytes || !utf8.Valid(raw) || common.DecodeJsonStrict(raw, target) != nil {
		return ErrContract
	}
	return nil
}

func responseJSON(raw []byte) (map[string]json.RawMessage, bool) {
	var fields map[string]json.RawMessage
	if decode(raw, &fields) != nil || fields == nil {
		return nil, false
	}
	for name := range fields {
		switch name {
		case "model", "input", "include", "instructions", "max_output_tokens", "top_logprobs", "metadata", "parallel_tool_calls", "reasoning", "service_tier", "store", "prompt_cache_key", "prompt_cache_retention", "safety_identifier", "stream", "stream_options", "temperature", "text", "tool_choice", "tools", "top_p", "truncation", "user", "max_tool_calls", "context_management", "client_metadata", "background", "compaction":
		default:
			return nil, false
		}
	}
	if raw, exists := fields["compaction"]; exists && !validClaudeCompactionConfig(raw) {
		return nil, false
	}
	var model string
	if common.Unmarshal(fields["model"], &model) != nil || !validText(model, 256) || !validInput(fields["input"]) {
		return nil, false
	}
	return fields, true
}

func nonInputDigest(fields map[string]json.RawMessage) string {
	copy := make(map[string]json.RawMessage, len(fields))
	for name, value := range fields {
		if name != "input" {
			copy[name] = value
		}
	}
	raw, _ := common.Marshal(copy)
	return Digest(raw)
}

func validInput(raw []byte) bool {
	var items []map[string]json.RawMessage
	if decode(raw, &items) != nil || len(items) == 0 || len(items) > 32768 {
		return false
	}
	for _, item := range items {
		if len(item) == 0 {
			return false
		}
	}
	return true
}

func readableInput(raw []byte) bool {
	if !validInput(raw) {
		return false
	}
	var walk func(gjson.Result) bool
	walk = func(r gjson.Result) bool {
		if !r.IsObject() && !r.IsArray() {
			return true
		}
		ok := true
		r.ForEach(func(key, value gjson.Result) bool {
			switch key.String() {
			case "encrypted_content", "encrypted_reasoning", "thought_signature", "thoughtSignature", "reasoning_signature":
				ok = false
				return false
			}
			if key.String() == "type" && (value.String() == "compaction" || value.String() == "item_reference") {
				ok = false
				return false
			}
			ok = walk(value)
			return ok
		})
		return ok
	}
	return walk(gjson.ParseBytes(raw))
}

func validDigest(value string) bool {
	raw, err := hex.DecodeString(value)
	return err == nil && len(raw) == sha256.Size && value == strings.ToLower(value)
}

func validText(value string, maximum int) bool {
	if value == "" || len(value) > maximum {
		return false
	}
	for _, char := range value {
		if char < 0x21 || char > 0x7e {
			return false
		}
	}
	return true
}
