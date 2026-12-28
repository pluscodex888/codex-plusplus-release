package nativehistory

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

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// This independent contract does not change the old portable or pool Claims.
// It is not consumed by existing handlers until the host explicitly wires it.
const (
	ClientDualField         = "_codexpp_client_native_dual"
	ClientDualCapability    = "client-native-dual-v1"
	clientDualOfferDomain   = "aiopentool/client-native-dual/offer/v1\x00"
	clientDualReceiptDomain = "aiopentool/client-native-dual/attestation/v1\x00"
)

var ErrClientDual = errors.New("client_native_dual_contract_invalid")

type ClientDualScope struct {
	OwnerID       string `json:"owner_id"`
	SessionSHA256 string `json:"session_sha256"`
	Branch        string `json:"branch"`
	Epoch         int64  `json:"epoch"`
	CycleID       string `json:"cycle_id"`
	SourceSHA256  string `json:"source_sha256"`
}

type ClientDualClaims struct {
	Version           int             `json:"version"`
	KeyID             string          `json:"key_id"`
	Scope             ClientDualScope `json:"scope"`
	RequestID         string          `json:"request_id"`
	CommonInputSHA256 string          `json:"common_input_sha256"`
	NativeInputSHA256 string          `json:"native_input_sha256,omitempty"`
	ExpectedDomain    string          `json:"expected_domain,omitempty"`
	RequireDomain     string          `json:"require_domain,omitempty"`
	NonInputSHA256    string          `json:"non_input_sha256"`
	Method            string          `json:"method"`
	Path              string          `json:"path"`
	IdentityNonce     string          `json:"identity_nonce"`
	IssuedAt          int64           `json:"issued_at"`
	ExpiresAt         int64           `json:"expires_at"`
}

type ClientDualEnvelope struct {
	Token       string          `json:"token"`
	NativeInput json.RawMessage `json:"native_input,omitempty"`
}

// Identity comes from verified service identity and the current pool request,
// never directly from client headers. The host still owns billing admission.
type ClientDualIdentity struct {
	Verified                                               bool
	OwnerID, SessionSHA256, RequestID, Nonce, Method, Path string
}

type VerifiedClientDual struct {
	claims               ClientDualClaims
	claimsV2             *ClientDualClaimsV2
	candidates           []ClientDualCandidateInput
	deliveryCandidates   []ClientDualCandidateInput
	candidateOverhead    int
	nativeInput          []byte
	offerSHA, ingressSHA string
	key                  []byte
	// Set only on a private per-attempt copy by the trusted executor translator.
	deliveryCommonSHA string
	deliveryNative    []byte
	commonManagement  []byte
}

func (*VerifiedClientDual) String() string     { return "[verified client native alternatives redacted]" }
func (v *VerifiedClientDual) GoString() string { return v.String() }
func (*VerifiedClientDual) MarshalJSON() ([]byte, error) {
	return []byte(`"[verified client native alternatives redacted]"`), nil
}

// BuildClientDualRequest keeps the ordinary input readable. A missing native
// input is a capture-only offer for a new compact call. No key is loaded here.
func BuildClientDualRequest(c ClientDualClaims, commonBody, nativeInput, key []byte) ([]byte, error) {
	fields, _, ok := clientDualResponseJSON(commonBody)
	if !ok || !clientDualReadable(fields["input"]) {
		return nil, ErrClientDual
	}
	if len(nativeInput) > 0 && !clientDualInput(nativeInput) {
		return nil, ErrClientDual
	}
	if (len(nativeInput) > 0) != (c.ExpectedDomain != "") {
		return nil, ErrClientDual
	}
	// RawMessage marshaling compacts JSON, so bind those exact embedded bytes.
	if len(nativeInput) > 0 {
		normalized, err := json.Marshal(json.RawMessage(nativeInput))
		if err != nil {
			return nil, ErrClientDual
		}
		nativeInput = normalized
	}
	c.CommonInputSHA256 = Digest(fields["input"])
	c.NonInputSHA256 = clientDualNonInputDigest(fields)
	c.NativeInputSHA256 = ""
	if len(nativeInput) > 0 {
		c.NativeInputSHA256 = Digest(nativeInput)
	}
	if !validClientDualClaims(c, time.Unix(c.IssuedAt, 0)) {
		return nil, ErrClientDual
	}
	token, err := clientDualSign(c, clientDualOfferDomain, key)
	if err != nil {
		return nil, err
	}
	envelope, err := json.Marshal(ClientDualEnvelope{Token: token, NativeInput: bytes.Clone(nativeInput)})
	if err != nil {
		return nil, ErrClientDual
	}
	body, err := sjson.SetRawBytes(commonBody, ClientDualField, envelope)
	if err != nil || len(body) > MaxBodyBytes {
		return nil, ErrClientDual
	}
	return body, nil
}

// ConsumeClientDual is a pure verifier. The caller must retain original bytes
// for the full-wire pool proof BEFORE consuming this independent sidecar.
// A malformed present contract is rejected; absence is an unchanged no-op.
func ConsumeClientDual(body []byte, id ClientDualIdentity, keyID string, key []byte, now time.Time) ([]byte, *VerifiedClientDual, error) {
	present := false
	gjson.ParseBytes(body).ForEach(func(k, v gjson.Result) bool {
		if k.String() == ClientDualField {
			present = true
		}
		return true
	})
	if !present && !bytes.Contains(body, []byte(ClientDualField)) {
		return body, nil, nil
	}
	var fields map[string]json.RawMessage
	if decodeGapJSON(body, &fields) != nil || fields == nil {
		return nil, nil, ErrClientDual
	}
	raw, exists := fields[ClientDualField]
	if !exists {
		return body, nil, nil
	}
	// Presence routes parsing only; the v2 MAC, strict schema and verified
	// identity are still mandatory. V2 capture-only carries an explicit [].
	if gjson.GetBytes(raw, "native_candidates").Exists() {
		return consumeClientDualV2(body, raw, id, keyID, key, now)
	}
	var envelope ClientDualEnvelope
	if decodeGapJSON(raw, &envelope) != nil {
		return nil, nil, ErrClientDual
	}
	var claims ClientDualClaims
	if clientDualVerify(envelope.Token, clientDualOfferDomain, key, &claims) != nil || claims.KeyID != keyID || !validClientDualClaims(claims, now) {
		return nil, nil, ErrClientDual
	}
	if !id.Verified || claims.Scope.OwnerID != id.OwnerID || claims.Scope.SessionSHA256 != id.SessionSHA256 || claims.RequestID != id.RequestID || claims.IdentityNonce != id.Nonce || claims.Method != id.Method || claims.Path != id.Path {
		return nil, nil, ErrClientDual
	}
	clean, err := sjson.DeleteBytes(body, ClientDualField)
	common, _, ok := clientDualResponseJSON(clean)
	if err != nil || !ok || !clientDualReadable(common["input"]) || Digest(common["input"]) != claims.CommonInputSHA256 || clientDualNonInputDigest(common) != claims.NonInputSHA256 {
		return nil, nil, ErrClientDual
	}
	if claims.ExpectedDomain != "" {
		if !clientDualInput(envelope.NativeInput) || Digest(envelope.NativeInput) != claims.NativeInputSHA256 {
			return nil, nil, ErrClientDual
		}
	} else if len(envelope.NativeInput) != 0 {
		return nil, nil, ErrClientDual
	}
	v := &VerifiedClientDual{claims: claims, nativeInput: bytes.Clone(envelope.NativeInput), offerSHA: Digest([]byte(envelope.Token)), ingressSHA: Digest(body), key: bytes.Clone(key)}
	if clientDualInlineManagement(common["context_management"]) {
		v.commonManagement = bytes.Clone(common["context_management"])
	}
	return clean, v, nil
}

func validClientDualScope(s ClientDualScope) bool {
	return clientDualText(s.OwnerID, 128) && clientDualDigest(s.SessionSHA256) && clientDualText(s.Branch, 128) && s.Epoch > 0 && clientDualText(s.CycleID, 128) && clientDualDigest(s.SourceSHA256)
}
func validClientDualClaims(c ClientDualClaims, now time.Time) bool {
	return c.Version == 1 && clientDualText(c.KeyID, 128) && validClientDualScope(c.Scope) && clientDualText(c.RequestID, 128) && clientDualDigest(c.CommonInputSHA256) && clientDualDigest(c.NonInputSHA256) &&
		(c.RequireDomain == "" || clientDualDigest(c.RequireDomain) && c.Path == "/v1/responses/compact") &&
		((c.ExpectedDomain == "" && c.NativeInputSHA256 == "") || (clientDualDigest(c.ExpectedDomain) && clientDualDigest(c.NativeInputSHA256))) && c.Method == http.MethodPost &&
		(c.Path == "/v1/responses" || c.Path == "/v1/responses/compact" || c.Path == "/v1/server-assistant/responses") && clientDualText(c.IdentityNonce, 256) && clientDualTime(c.IssuedAt, c.ExpiresAt, now)
}
func clientDualTime(issued, expires int64, now time.Time) bool {
	return issued > 0 && expires > issued && expires-issued <= 300 && now.Unix() >= issued-5 && now.Unix() < expires
}
func clientDualSign(value any, domain string, key []byte) (string, error) {
	if len(key) < 32 || len(key) > 4096 {
		return "", ErrClientDual
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return "", ErrClientDual
	}
	encoded := base64.RawURLEncoding.EncodeToString(raw)
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(domain + encoded))
	token := encoded + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if len(token) > MaxTokenBytes {
		return "", ErrClientDual
	}
	return token, nil
}
func clientDualVerify(token, domain string, key []byte, target any) error {
	if len(key) < 32 || len(key) > 4096 || len(token) == 0 || len(token) > MaxTokenBytes {
		return ErrClientDual
	}
	parts := strings.Split(token, ".")
	if len(parts) != 2 {
		return ErrClientDual
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return ErrClientDual
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return ErrClientDual
	}
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(domain + parts[0]))
	if !hmac.Equal(mac.Sum(nil), sig) {
		return ErrClientDual
	}
	if decodeGapJSON(raw, target) != nil {
		return ErrClientDual
	}
	canonical, err := json.Marshal(target)
	if err != nil || !bytes.Equal(canonical, raw) {
		return ErrClientDual
	}
	return nil
}
func clientDualNonInputDigest(fields map[string]json.RawMessage) string {
	copy := make(map[string]json.RawMessage, len(fields))
	for k, v := range fields {
		if k != "input" {
			copy[k] = v
		}
	}
	raw, _ := json.Marshal(copy)
	return Digest(raw)
}
func clientDualInput(raw []byte) bool {
	var items []map[string]json.RawMessage
	if decodeGapJSON(raw, &items) != nil || len(items) == 0 || len(items) > 32768 {
		return false
	}
	for _, item := range items {
		if len(item) == 0 {
			return false
		}
	}
	return true
}
func clientDualReadable(raw []byte) bool {
	if !clientDualInput(raw) {
		return false
	}
	var walk func(gjson.Result) bool
	walk = func(r gjson.Result) bool {
		if !r.IsObject() && !r.IsArray() {
			return true
		}
		ok := true
		r.ForEach(func(k, v gjson.Result) bool {
			switch k.String() {
			case "encrypted_content", "encrypted_reasoning", "thought_signature", "thoughtSignature", "reasoning_signature":
				ok = false
				return false
			}
			if k.String() == "type" && (v.String() == "compaction" || v.String() == "item_reference") {
				ok = false
				return false
			}
			ok = walk(v)
			return ok
		})
		return ok
	}
	return walk(gjson.ParseBytes(raw))
}

// The ingress digest includes the signed offer. The physical digest hashes the
// actual final provider JSON; they are intentionally distinct authorities.
type ClientDualPoolBinding struct {
	RequestDigest string `json:"request_digest"`
	PlanRevision  string `json:"plan_revision"`
	StageIndex    int    `json:"stage_index"`
	Nonce         string `json:"nonce"`
}
type ClientDualAttestation struct {
	Version                int                   `json:"version"`
	KeyID                  string                `json:"key_id"`
	Scope                  ClientDualScope       `json:"scope"`
	RequestID              string                `json:"request_id"`
	OfferSHA256            string                `json:"offer_sha256"`
	IngressDeliverySHA256  string                `json:"ingress_delivery_sha256"`
	PhysicalDeliverySHA256 string                `json:"physical_delivery_sha256"`
	Domain                 string                `json:"domain"`
	Model                  string                `json:"model"`
	EndpointFamily         string                `json:"endpoint_family"`
	Selected               string                `json:"selected"`
	OutputSHA256           string                `json:"output_sha256"`
	Pool                   ClientDualPoolBinding `json:"pool"`
	IssuedAt               int64                 `json:"issued_at"`
	ExpiresAt              int64                 `json:"expires_at"`
}
type ClientDualAttestationExpectation struct {
	Scope                                                       ClientDualScope
	RequestID, OfferSHA256, IngressDeliverySHA256, OutputSHA256 string
	Pool                                                        ClientDualPoolBinding
}

// A host calls this only for a completed response, then separately requires the
// existing settled pool receipt. The token never grants a call or a refund.
func AttestClientDualCompleted(v *VerifiedClientDual, final *ClientDualFinal, pool ClientDualPoolBinding, output []byte, now time.Time) (string, error) {
	if v == nil || final == nil || final.offerSHA != v.offerSHA || final.meta.RequestID != v.claims.RequestID || final.meta.IngressDeliverySHA256 != v.ingressSHA || pool.RequestDigest != v.ingressSHA || !validClientDualPool(pool) {
		return "", ErrClientDual
	}
	if final.meta.EndpointFamily == ClientDualClaudeFamily {
		if !clientDualClaudeCompleted(output, final.claudeCompaction || v.claimsV2 == nil) {
			return "", ErrClientDual
		}
		if v.claimsV2 != nil {
			return attestClientDualCompletedV2(v, final, pool, output, now)
		}
	} else if v.claimsV2 != nil {
		if !clientDualCompletedV2(output) {
			return "", ErrClientDual
		}
		return attestClientDualCompletedV2(v, final, pool, output, now)
	}
	if final.meta.EndpointFamily != ClientDualClaudeFamily && !clientDualCompleted(output) {
		return "", ErrClientDual
	}
	m := final.meta
	c := ClientDualAttestation{Version: 1, KeyID: v.claims.KeyID, Scope: v.claims.Scope, RequestID: m.RequestID, OfferSHA256: v.offerSHA, IngressDeliverySHA256: m.IngressDeliverySHA256, PhysicalDeliverySHA256: m.PhysicalDeliverySHA256, Domain: m.Domain, Model: m.Model, EndpointFamily: m.EndpointFamily, Selected: m.Selected, OutputSHA256: Digest(output), Pool: pool, IssuedAt: now.Unix(), ExpiresAt: now.Unix() + 60}
	return clientDualSign(c, clientDualReceiptDomain, v.key)
}
func VerifyClientDualAttestation(token, keyID string, key []byte, expected ClientDualAttestationExpectation, now time.Time) (ClientDualAttestation, error) {
	var c ClientDualAttestation
	if clientDualVerify(token, clientDualReceiptDomain, key, &c) != nil || c.Version != 1 || c.KeyID != keyID || !clientDualTime(c.IssuedAt, c.ExpiresAt, now) || !validClientDualScope(c.Scope) || !validClientDualPool(c.Pool) ||
		!clientDualDigest(c.IngressDeliverySHA256) || !clientDualDigest(c.PhysicalDeliverySHA256) || !clientDualDigest(c.OfferSHA256) || !clientDualDigest(c.Domain) || !clientDualDigest(c.OutputSHA256) || !clientDualText(c.Model, 256) ||
		!clientDualFamily(c.EndpointFamily) || (c.Selected != "common" && c.Selected != "native") ||
		c.Scope != expected.Scope || c.RequestID != expected.RequestID || c.OfferSHA256 != expected.OfferSHA256 || c.IngressDeliverySHA256 != expected.IngressDeliverySHA256 || c.OutputSHA256 != expected.OutputSHA256 || c.Pool != expected.Pool || c.Pool.RequestDigest != c.IngressDeliverySHA256 {
		return ClientDualAttestation{}, ErrClientDual
	}
	return c, nil
}
func validClientDualPool(p ClientDualPoolBinding) bool {
	return clientDualDigest(p.RequestDigest) && clientDualText(p.PlanRevision, 128) && p.StageIndex >= 0 && p.StageIndex <= 16 && clientDualText(p.Nonce, 256)
}
func clientDualCompleted(raw []byte) bool {
	var body map[string]json.RawMessage
	if decodeGapJSON(raw, &body) != nil || body == nil {
		return false
	}
	var object, status string
	if json.Unmarshal(body["object"], &object) != nil {
		return false
	}
	if rawStatus, exists := body["status"]; exists {
		if bytes.Equal(bytes.TrimSpace(rawStatus), []byte("null")) || json.Unmarshal(rawStatus, &status) != nil || status != "completed" {
			return false
		}
	}
	if !(object == "response.compaction" && (status == "" || status == "completed") || object == "response" && status == "completed") {
		return false
	}
	if value, exists := body["error"]; exists && !bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
		return false
	}
	if value, exists := body["incomplete_details"]; exists && !bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
		return false
	}
	var output []map[string]json.RawMessage
	if json.Unmarshal(body["output"], &output) != nil || len(output) == 0 || len(output) > 32768 {
		return false
	}
	found := false
	for _, item := range output {
		if len(item) == 0 {
			return false
		}
		var kind, cipher string
		_ = json.Unmarshal(item["type"], &kind)
		if kind == "compaction" {
			if json.Unmarshal(item["encrypted_content"], &cipher) != nil || strings.TrimSpace(cipher) == "" {
				return false
			}
			found = true
		}
	}
	return found
}

func clientDualDigest(s string) bool {
	d, e := hex.DecodeString(s)
	return e == nil && len(d) == sha256.Size && s == strings.ToLower(s)
}
func clientDualText(s string, max int) bool {
	if s == "" || len(s) > max {
		return false
	}
	for _, c := range s {
		if c < 0x21 || c > 0x7e {
			return false
		}
	}
	return true
}
