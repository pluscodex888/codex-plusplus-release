package nativehistory

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"strings"
	"sync"
	"time"
)

const AssistantNativeControlHeader = "X-AiOpenTool-Assistant-Native-Control"
const AssistantNativeProofHeader = "X-AiOpenTool-Assistant-Native-Proof"
const assistantNativeControlDomain = "aiopentool/server-assistant-native/control/v1\x00"
const assistantNativeProofDomain = "aiopentool/server-assistant-native/proof/v1\x00"

type assistantNativePoolKey struct{}

// WithAssistantNativePool binds only the already authorized stage. It neither
// grants a call nor changes settlement; every physical retry gets a fresh offer.
func WithAssistantNativePool(ctx context.Context, pool ClientDualPoolBinding) context.Context {
	if ctx == nil || !validClientDualPool(pool) {
		return ctx
	}
	return context.WithValue(ctx, assistantNativePoolKey{}, pool)
}

type AssistantNativeClaims struct {
	Version           int                   `json:"version"`
	Kind              string                `json:"kind"`
	RequestID         string                `json:"request_id"`
	IngressSHA256     string                `json:"ingress_sha256"`
	OfferSHA256       string                `json:"offer_sha256"`
	IdentityNonce     string                `json:"identity_nonce"`
	Scope             ClientDualScope       `json:"scope"`
	Pool              ClientDualPoolBinding `json:"pool"`
	Model             string                `json:"model"`
	BodySHA256        string                `json:"body_sha256"`
	CommonInputSHA256 string                `json:"common_input_sha256"`
	NativeInputSHA256 string                `json:"native_input_sha256,omitempty"`
	ExpectedDomain    string                `json:"expected_domain,omitempty"`
	RequireDomain     string                `json:"require_domain,omitempty"`
	IssuedAt          int64                 `json:"issued_at"`
	ExpiresAt         int64                 `json:"expires_at"`
}

// AssistantNativeProof is a private completed-operation receipt. The service
// token authenticates this hop, never the actual official credential domain.
type AssistantNativeProof struct {
	Version                   int    `json:"version"`
	Kind                      string `json:"kind"`
	RequestID                 string `json:"request_id"`
	ControlSHA256             string `json:"control_sha256"`
	BodySHA256                string `json:"body_sha256"`
	PhysicalSHA256            string `json:"physical_sha256"`
	InputSHA256               string `json:"input_sha256"`
	SelectedSourceInputSHA256 string `json:"selected_source_input_sha256"`
	Domain                    string `json:"domain"`
	Model                     string `json:"model"`
	Selected                  string `json:"selected"`
	OutputSHA256              string `json:"output_sha256"`
	ProviderOutputSHA256      string `json:"provider_output_sha256,omitempty"`
	RunID                     string `json:"run_id,omitempty"`
	TurnID                    string `json:"turn_id,omitempty"`
	IssuedAt                  int64  `json:"issued_at"`
	ExpiresAt                 int64  `json:"expires_at"`
}

type AssistantNativeAttempt struct {
	mu         sync.Mutex
	attempt    *ClientDualAttempt
	claims     AssistantNativeClaims
	claimsV2   *AssistantNativeClaimsV2
	candidates []AssistantNativeCandidate
	native     string
	controlSHA string
	key        []byte
	consumed   bool
}

func (*AssistantNativeAttempt) String() string     { return "[assistant native alternatives redacted]" }
func (a *AssistantNativeAttempt) GoString() string { return a.String() }
func (*AssistantNativeAttempt) MarshalJSON() ([]byte, error) {
	return []byte(`"[assistant native alternatives redacted]"`), nil
}

// PrepareAssistantNative verifies the assistant's independent raw input before
// exporting a typed offer. A missing/mismatched offer remains an ordinary common
// request. It cannot manufacture authority from request headers or the card.
func PrepareAssistantNative(ctx context.Context, commonBody []byte, model, kind string) *AssistantNativeAttempt {
	if ctx == nil || ctx.Err() != nil || !clientDualText(model, 256) || kind != "reply" && kind != "compact" {
		return nil
	}
	a, _ := ctx.Value(clientDualAttemptKey{}).(*ClientDualAttempt)
	pool, ok := ctx.Value(assistantNativePoolKey{}).(ClientDualPoolBinding)
	if a == nil || !ok || !validClientDualPool(pool) {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	v := a.verified
	if v == nil {
		return nil
	}
	commonSHA := v.claims.CommonInputSHA256
	// Ordinary replies require their own assistant-scoped registration. A
	// generic compact projection cannot authorize an unrelated reply input.
	derived := v.deliveryCommonSHA != "" && (kind == "compact" || a.assistantProjectionKind == kind)
	if derived {
		commonSHA = v.deliveryCommonSHA
	}
	var fields map[string]json.RawMessage
	if v == nil || !validClientDualClaims(v.claims, time.Now()) || decodeGapJSON(commonBody, &fields) != nil ||
		Digest(fields["input"]) != commonSHA || !clientDualReadable(fields["input"]) || pool.RequestDigest != v.ingressSHA {
		return nil
	}
	if kind == "compact" && (len(v.nativeInput) != 0 || len(v.candidates) != 0) {
		return nil // Compact's header-only control is capture-only.
	}
	// The source used by the ordinary raw hop must be the same signed common
	// input. Non-input options are bound again by the complete hop body digest.
	claims := AssistantNativeClaims{Version: 1, Kind: kind, RequestID: v.claims.RequestID,
		IngressSHA256: v.ingressSHA, OfferSHA256: v.offerSHA, IdentityNonce: v.claims.IdentityNonce,
		Scope: v.claims.Scope, Pool: pool, Model: model, CommonInputSHA256: commonSHA,
		NativeInputSHA256: v.claims.NativeInputSHA256, ExpectedDomain: v.claims.ExpectedDomain, RequireDomain: v.claims.RequireDomain}
	nativeInput := v.nativeInput
	if derived && len(v.deliveryNative) > 0 {
		nativeInput = v.deliveryNative
		claims.NativeInputSHA256 = Digest(nativeInput)
	}
	hop := &AssistantNativeAttempt{attempt: a, claims: claims, native: base64.RawURLEncoding.EncodeToString(nativeInput)}
	if v.claimsV2 != nil {
		hop.claimsV2 = &AssistantNativeClaimsV2{Version: 2, Kind: kind, RequestID: claims.RequestID, IngressSHA256: claims.IngressSHA256, OfferSHA256: claims.OfferSHA256, IdentityNonce: claims.IdentityNonce, Scope: claims.Scope, Pool: pool, Model: model, CommonInputSHA256: claims.CommonInputSHA256, NativeCandidates: append([]ClientDualCandidateClaim{}, v.claimsV2.NativeCandidates...), RequireDomain: claims.RequireDomain}
		hop.candidates = make([]AssistantNativeCandidate, 0, len(v.candidates))
		candidates := v.candidates
		if derived && v.deliveryCandidates != nil {
			candidates = v.deliveryCandidates
		}
		for i, candidate := range candidates {
			hop.candidates = append(hop.candidates, AssistantNativeCandidate{ID: candidate.ID, Input: base64.RawURLEncoding.EncodeToString(candidate.Input)})
			hop.claimsV2.NativeCandidates[i].InputSHA256 = Digest(candidate.Input)
		}
	}
	return hop
}

func (a *AssistantNativeAttempt) NativeInput() string {
	if a == nil {
		return ""
	}
	return a.native
}

// Control signs the complete, final hop bytes, avoiding JSON canonicalization
// differences between Go and the assistant. It never sends OAuth credentials.
func (a *AssistantNativeAttempt) Control(body []byte, token string) string {
	return a.controlAt(body, token, time.Now())
}

func (a *AssistantNativeAttempt) controlAt(body []byte, token string, now time.Time) string {
	if a == nil || len(body) == 0 || len(body) > MaxBodyBytes || len(token) < 32 || strings.ContainsAny(token, "\r\n") {
		return ""
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.controlSHA != "" || a.consumed {
		return ""
	}
	if a.claimsV2 != nil {
		return a.controlV2Locked(body, token, now)
	}
	a.claims.BodySHA256 = Digest(body)
	a.claims.IssuedAt = now.Unix()
	a.claims.ExpiresAt = a.claims.IssuedAt + 120
	encoded, err := json.Marshal(a.claims)
	if err != nil {
		return ""
	}
	a.key = []byte(token)
	value := assistantNativeSign(encoded, assistantNativeControlDomain, a.key)
	a.controlSHA = Digest([]byte(value))
	return value
}

func assistantNativeSign(payload []byte, domain string, key []byte) string {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(domain))
	_, _ = mac.Write(payload)
	return base64.RawURLEncoding.EncodeToString(payload) + "." + hex.EncodeToString(mac.Sum(nil))
}

// AcceptCompleted is called only after the existing HTTP compact or committed
// stream checks. Its evidence cannot settle usage: the original pool owner
// independently joins this final identity to its actual paid receipt/output.
// Absence/invalid proof is a cache miss, not a model retry or a business failure.
func (a *AssistantNativeAttempt) AcceptCompleted(token, outputSHA, runID, turnID string) (AssistantNativeProof, bool) {
	return a.acceptCompletedAt(token, outputSHA, runID, turnID, time.Now())
}

func (a *AssistantNativeAttempt) acceptCompletedAt(token, outputSHA, runID, turnID string, observed time.Time) (AssistantNativeProof, bool) {
	var proof AssistantNativeProof
	if a == nil || token == "" || len(token) > 16384 || !clientDualDigest(outputSHA) {
		return proof, false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.consumed || a.controlSHA == "" || len(a.key) < 32 {
		return proof, false
	}
	if proof, ok := a.acceptStdioCompletedLocked(token, outputSHA, runID, turnID, observed); ok {
		return proof, true
	}
	if a.claimsV2 != nil {
		return a.acceptCompletedV2Locked(token, outputSHA, runID, turnID, observed)
	}
	parts := strings.Split(token, ".")
	if len(parts) != 2 {
		return proof, false
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil || base64.RawURLEncoding.EncodeToString(payload) != parts[0] {
		return proof, false
	}
	want := assistantNativeSign(payload, assistantNativeProofDomain, a.key)
	if !hmac.Equal([]byte(want), []byte(token)) || decodeGapJSON(payload, &proof) != nil {
		return AssistantNativeProof{}, false
	}
	c := a.claims
	selectedSource := c.CommonInputSHA256
	if proof.Selected == "native" {
		selectedSource = c.NativeInputSHA256
	}
	now := observed.Unix()
	if proof.Version != 1 || proof.Kind != c.Kind || proof.RequestID != c.RequestID || proof.ControlSHA256 != a.controlSHA ||
		proof.BodySHA256 != c.BodySHA256 || proof.Model != c.Model || proof.OutputSHA256 != outputSHA ||
		proof.SelectedSourceInputSHA256 != selectedSource || !clientDualDigest(selectedSource) ||
		proof.RunID != runID || proof.TurnID != turnID || !clientDualDigest(proof.PhysicalSHA256) || !clientDualDigest(proof.InputSHA256) ||
		!clientDualDigest(proof.Domain) || proof.ProviderOutputSHA256 != "" && !clientDualDigest(proof.ProviderOutputSHA256) ||
		proof.Selected != "common" && proof.Selected != "native" || proof.IssuedAt < c.IssuedAt || proof.IssuedAt > now+30 ||
		proof.ExpiresAt <= now || proof.ExpiresAt <= proof.IssuedAt || proof.ExpiresAt-proof.IssuedAt > 120 ||
		c.Kind == "reply" && (runID == "" || turnID == "") || c.Kind == "compact" && (runID != "" || turnID != "") ||
		c.RequireDomain != "" && c.RequireDomain != proof.Domain ||
		proof.Selected == "native" && (a.native == "" || c.ExpectedDomain != proof.Domain) {
		return AssistantNativeProof{}, false
	}
	a.attempt.mu.Lock()
	defer a.attempt.mu.Unlock()
	v := a.attempt.verified
	if v == nil || v.offerSHA != c.OfferSHA256 || v.ingressSHA != c.IngressSHA256 || v.claims.RequestID != c.RequestID {
		return AssistantNativeProof{}, false
	}
	a.attempt.final = &ClientDualFinal{offerSHA: v.offerSHA, meta: ClientDualFinalMetadata{RequestID: c.RequestID,
		IngressDeliverySHA256: c.IngressSHA256, PhysicalDeliverySHA256: proof.PhysicalSHA256,
		Domain: proof.Domain, Model: proof.Model, EndpointFamily: "codex-responses", Selected: proof.Selected}}
	a.attempt.assistantPool = &c.Pool
	a.consumed = true
	return proof, true
}
