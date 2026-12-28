package nativehistory

import (
	"crypto/hmac"
	"encoding/base64"
	"strings"
	"time"
)

const assistantNativeStdioProofDomain = "aiopentool/server-assistant-native/proof/v3\x00"

type assistantStdioExecution struct {
	CLI        string   `json:"cli_sha256"`
	Process    string   `json:"process_identity_sha256"`
	Transcript string   `json:"rpc_transcript_sha256"`
	Input      string   `json:"rpc_input_sha256"`
	Thread     string   `json:"thread_id"`
	Turn       string   `json:"turn_id"`
	Responses  []string `json:"response_ids"`
}

type assistantStdioProof struct {
	Version    int                     `json:"version"`
	Transport  string                  `json:"transport"`
	Kind       string                  `json:"kind"`
	RequestID  string                  `json:"request_id"`
	ControlSHA string                  `json:"control_sha256"`
	BodySHA    string                  `json:"body_sha256"`
	SourceSHA  string                  `json:"selected_source_input_sha256"`
	Domain     string                  `json:"domain"`
	Model      string                  `json:"model"`
	Selected   string                  `json:"selected"`
	Candidate  string                  `json:"selected_candidate_id"`
	OutputSHA  string                  `json:"output_sha256"`
	RunID      string                  `json:"run_id,omitempty"`
	TurnID     string                  `json:"turn_id,omitempty"`
	IssuedAt   int64                   `json:"issued_at"`
	ExpiresAt  int64                   `json:"expires_at"`
	Execution  assistantStdioExecution `json:"execution"`
}

// v3 proves the pinned official process's acknowledged stdio execution, not an
// observed provider HTTP request. Keep its transcript and typed-input digests
// distinct and verify the same source/account/pool join as the legacy hops.
// Called with the hop mutex held. A rejected proof cannot modify the attempt.
func (a *AssistantNativeAttempt) acceptStdioCompletedLocked(token, outputSHA, runID, turnID string, observed time.Time) (AssistantNativeProof, bool) {
	var empty AssistantNativeProof
	parts := strings.Split(token, ".")
	if len(parts) != 2 {
		return empty, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil || base64.RawURLEncoding.EncodeToString(raw) != parts[0] || !hmac.Equal([]byte(assistantNativeSign(raw, assistantNativeStdioProofDomain, a.key)), []byte(token)) {
		return empty, false
	}
	var p assistantStdioProof
	if decodeGapJSON(raw, &p) != nil {
		return empty, false
	}
	c := a.claims
	source := c.CommonInputSHA256
	validSelection := p.Selected == "common" && p.Candidate == ""
	if a.claimsV2 != nil {
		v := a.claimsV2
		c = AssistantNativeClaims{Kind: v.Kind, RequestID: v.RequestID, BodySHA256: v.BodySHA256, CommonInputSHA256: v.CommonInputSHA256, Model: v.Model, RequireDomain: v.RequireDomain, IssuedAt: v.IssuedAt, OfferSHA256: v.OfferSHA256, IngressSHA256: v.IngressSHA256, Pool: v.Pool}
		source = c.CommonInputSHA256
		if p.Selected == "native" {
			for _, candidate := range v.NativeCandidates {
				if p.Candidate == candidate.ID && p.Domain == candidate.Domain {
					source = candidate.InputSHA256
					validSelection = true
					break
				}
			}
		}
	} else if p.Selected == "native" && p.Candidate == "original" && a.native != "" && p.Domain == c.ExpectedDomain {
		source = c.NativeInputSHA256
		validSelection = true
	}
	now, x := observed.Unix(), p.Execution
	if p.Version != 3 || p.Transport != "official_app_server_stdio" || p.Kind != c.Kind || p.RequestID != c.RequestID || p.ControlSHA != a.controlSHA || p.BodySHA != c.BodySHA256 || p.Model != c.Model || p.OutputSHA != outputSHA || !validSelection || p.SourceSHA != source || !clientDualDigest(source) || !clientDualDigest(p.Domain) || c.RequireDomain != "" && c.RequireDomain != p.Domain || p.RunID != runID || p.TurnID != turnID || p.IssuedAt < c.IssuedAt || p.IssuedAt > now+30 || p.ExpiresAt <= now || p.ExpiresAt <= p.IssuedAt || p.ExpiresAt-p.IssuedAt > 120 {
		return empty, false
	}
	if !clientDualDigest(x.CLI) || !clientDualDigest(x.Process) || !clientDualDigest(x.Transcript) || !clientDualDigest(x.Input) || !clientDualText(x.Thread, 256) || !clientDualText(x.Turn, 256) || len(x.Responses) == 0 || len(x.Responses) > 64 {
		return empty, false
	}
	seen := make(map[string]bool, len(x.Responses))
	for _, id := range x.Responses {
		if !clientDualText(id, 256) || seen[id] {
			return empty, false
		}
		seen[id] = true
	}
	if c.Kind == "compact" && (runID != "" || turnID != "" || len(x.Responses) != 1 || p.Selected != "common") || c.Kind == "reply" && (runID == "" || turnID == "") {
		return empty, false
	}
	a.attempt.mu.Lock()
	defer a.attempt.mu.Unlock()
	v := a.attempt.verified
	if v == nil || v.offerSHA != c.OfferSHA256 || v.ingressSHA != c.IngressSHA256 || v.claims.RequestID != c.RequestID {
		return empty, false
	}
	poolSource := source
	if p.Selected == "common" && v.deliveryCommonSHA != "" && source == v.deliveryCommonSHA {
		poolSource = v.claims.CommonInputSHA256
	}
	if p.Selected == "native" && v.claimsV2 != nil {
		for _, candidate := range v.claimsV2.NativeCandidates {
			if candidate.ID == p.Candidate && candidate.Domain == p.Domain {
				poolSource = candidate.InputSHA256
				break
			}
		}
	}
	a.attempt.final = &ClientDualFinal{offerSHA: v.offerSHA, meta: ClientDualFinalMetadata{RequestID: c.RequestID, IngressDeliverySHA256: c.IngressSHA256, PhysicalDeliverySHA256: x.Transcript, PhysicalInputSHA256: x.Input, Domain: p.Domain, Model: p.Model, EndpointFamily: "codex-responses", Selected: p.Selected, SelectedCandidateID: p.Candidate, SelectedSourceInputSHA256: poolSource}}
	a.attempt.assistantPool = &c.Pool
	a.consumed = true
	return AssistantNativeProof{Version: 3, Kind: p.Kind, RequestID: p.RequestID, ControlSHA256: p.ControlSHA, BodySHA256: p.BodySHA, PhysicalSHA256: x.Transcript, InputSHA256: x.Input, SelectedSourceInputSHA256: source, Domain: p.Domain, Model: p.Model, Selected: p.Selected, OutputSHA256: p.OutputSHA, RunID: p.RunID, TurnID: p.TurnID, IssuedAt: p.IssuedAt, ExpiresAt: p.ExpiresAt}, true
}
