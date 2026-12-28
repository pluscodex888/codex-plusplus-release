package nativehistory

import (
	"crypto/hmac"
	"encoding/base64"
	"encoding/json"
	"strings"
	"time"
)

const assistantNativeControlDomainV2 = "aiopentool/server-assistant-native/control/v2\x00"
const assistantNativeProofDomainV2 = "aiopentool/server-assistant-native/proof/v2\x00"

type AssistantNativeClaimsV2 struct {
	Version           int                        `json:"version"`
	Kind              string                     `json:"kind"`
	RequestID         string                     `json:"request_id"`
	IngressSHA256     string                     `json:"ingress_sha256"`
	OfferSHA256       string                     `json:"offer_sha256"`
	IdentityNonce     string                     `json:"identity_nonce"`
	Scope             ClientDualScope            `json:"scope"`
	Pool              ClientDualPoolBinding      `json:"pool"`
	Model             string                     `json:"model"`
	BodySHA256        string                     `json:"body_sha256"`
	CommonInputSHA256 string                     `json:"common_input_sha256"`
	NativeCandidates  []ClientDualCandidateClaim `json:"native_candidates"`
	RequireDomain     string                     `json:"require_domain,omitempty"`
	IssuedAt          int64                      `json:"issued_at"`
	ExpiresAt         int64                      `json:"expires_at"`
}

// Input is unpadded base64url of the already authenticated canonical JSON array.
type AssistantNativeCandidate struct {
	ID    string `json:"id"`
	Input string `json:"input"`
}

type AssistantNativeProofV2 struct {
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
	SelectedCandidateID       string `json:"selected_candidate_id"`
	OutputSHA256              string `json:"output_sha256"`
	ProviderOutputSHA256      string `json:"provider_output_sha256,omitempty"`
	RunID                     string `json:"run_id,omitempty"`
	TurnID                    string `json:"turn_id,omitempty"`
	IssuedAt                  int64  `json:"issued_at"`
	ExpiresAt                 int64  `json:"expires_at"`
}

// Nil is a legacy hop; a nonnil empty slice is an explicit v2 capture-only hop.
func (a *AssistantNativeAttempt) NativeCandidates() []AssistantNativeCandidate {
	if a == nil || a.claimsV2 == nil {
		return nil
	}
	return append([]AssistantNativeCandidate{}, a.candidates...)
}

// Called while the private hop mutex is held. Control owns these exact bytes
// once; overflow is an optional sidecar miss and never permits a second send.
func (a *AssistantNativeAttempt) controlV2Locked(body []byte, token string, now time.Time) string {
	c := *a.claimsV2
	c.BodySHA256 = Digest(body)
	c.IssuedAt = now.Unix()
	c.ExpiresAt = c.IssuedAt + 120
	raw, err := json.Marshal(c)
	if err != nil {
		return ""
	}
	value := assistantNativeSign(raw, assistantNativeControlDomainV2, []byte(token))
	if len(value) > MaxTokenBytes || len(body) > MaxBodyBytes-len(value) {
		return ""
	}
	a.claimsV2 = &c
	a.claims.BodySHA256 = c.BodySHA256
	a.claims.IssuedAt = c.IssuedAt
	a.claims.ExpiresAt = c.ExpiresAt
	a.key = []byte(token)
	a.controlSHA = Digest([]byte(value))
	return value
}

// Called while the hop mutex is held, before any legacy decoding. The v2
// source join must survive F's output remapping and the original Pool boundary.
func (a *AssistantNativeAttempt) acceptCompletedV2Locked(token, outputSHA, runID, turnID string, observed time.Time) (AssistantNativeProof, bool) {
	var p AssistantNativeProofV2
	parts := strings.Split(token, ".")
	if len(parts) != 2 {
		return AssistantNativeProof{}, false
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil || base64.RawURLEncoding.EncodeToString(payload) != parts[0] || !hmac.Equal([]byte(assistantNativeSign(payload, assistantNativeProofDomainV2, a.key)), []byte(token)) || decodeGapJSON(payload, &p) != nil {
		return AssistantNativeProof{}, false
	}
	c := a.claimsV2
	source := c.CommonInputSHA256
	validSelection := p.Selected == "common" && p.SelectedCandidateID == ""
	if p.Selected == "native" {
		for _, candidate := range c.NativeCandidates {
			if p.SelectedCandidateID == candidate.ID && p.Domain == candidate.Domain {
				source = candidate.InputSHA256
				validSelection = true
				break
			}
		}
	}
	now := observed.Unix()
	if p.Version != 2 || p.Kind != c.Kind || p.RequestID != c.RequestID || p.ControlSHA256 != a.controlSHA || p.BodySHA256 != c.BodySHA256 || p.Model != c.Model || p.OutputSHA256 != outputSHA ||
		!validSelection || p.SelectedSourceInputSHA256 != source || !clientDualDigest(source) || p.RunID != runID || p.TurnID != turnID || !clientDualDigest(p.PhysicalSHA256) || !clientDualDigest(p.InputSHA256) || !clientDualDigest(p.Domain) ||
		p.ProviderOutputSHA256 != "" && !clientDualDigest(p.ProviderOutputSHA256) || p.IssuedAt < c.IssuedAt || p.IssuedAt > now+30 || p.ExpiresAt <= now || p.ExpiresAt <= p.IssuedAt || p.ExpiresAt-p.IssuedAt > 120 ||
		c.Kind == "reply" && (runID == "" || turnID == "") || c.Kind == "compact" && (runID != "" || turnID != "") || c.RequireDomain != "" && c.RequireDomain != p.Domain {
		return AssistantNativeProof{}, false
	}
	a.attempt.mu.Lock()
	defer a.attempt.mu.Unlock()
	v := a.attempt.verified
	if v == nil || v.claimsV2 == nil || v.offerSHA != c.OfferSHA256 || v.ingressSHA != c.IngressSHA256 || v.claims.RequestID != c.RequestID {
		return AssistantNativeProof{}, false
	}
	poolSource := p.SelectedSourceInputSHA256
	if p.Selected == "common" && v.deliveryCommonSHA != "" && poolSource == v.deliveryCommonSHA {
		// The private hop proves the registered delivery projection. The outer
		// pool attestation must name its authenticated pre-projection source.
		poolSource = v.claims.CommonInputSHA256
	}
	if p.Selected == "native" {
		for _, candidate := range v.claimsV2.NativeCandidates {
			if candidate.ID == p.SelectedCandidateID && candidate.Domain == p.Domain {
				poolSource = candidate.InputSHA256
				break
			}
		}
	}
	a.attempt.final = &ClientDualFinal{offerSHA: v.offerSHA, meta: ClientDualFinalMetadata{RequestID: c.RequestID, IngressDeliverySHA256: c.IngressSHA256, PhysicalDeliverySHA256: p.PhysicalSHA256, Domain: p.Domain, Model: p.Model, EndpointFamily: "codex-responses", Selected: p.Selected, SelectedCandidateID: p.SelectedCandidateID, SelectedSourceInputSHA256: poolSource, PhysicalInputSHA256: p.InputSHA256}}
	a.attempt.assistantPool = &c.Pool
	a.consumed = true
	return AssistantNativeProof{Version: p.Version, Kind: p.Kind, RequestID: p.RequestID, ControlSHA256: p.ControlSHA256, BodySHA256: p.BodySHA256, PhysicalSHA256: p.PhysicalSHA256, InputSHA256: p.InputSHA256, SelectedSourceInputSHA256: p.SelectedSourceInputSHA256, Domain: p.Domain, Model: p.Model, Selected: p.Selected, OutputSHA256: p.OutputSHA256, ProviderOutputSHA256: p.ProviderOutputSHA256, RunID: p.RunID, TurnID: p.TurnID, IssuedAt: p.IssuedAt, ExpiresAt: p.ExpiresAt}, true
}
