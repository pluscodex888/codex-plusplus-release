package nativehistory

import (
	"encoding/json"
	"time"

	"github.com/tidwall/sjson"
)

// V2 is an explicit API only. No capability or production writer is enabled by
// adding these types. Never add fields to the signed v1 structs.
const (
	ClientDualCapabilityV2    = "client-native-dual-v2"
	clientDualOfferDomainV2   = "aiopentool/client-native-dual/offer/v2\x00"
	clientDualReceiptDomainV2 = "aiopentool/client-native-dual/attestation/v2\x00"
)

type ClientDualCandidateClaim struct {
	ID          string `json:"id"`
	Domain      string `json:"domain"`
	InputSHA256 string `json:"input_sha256"`
}

type ClientDualCandidateInput struct {
	ID    string          `json:"id"`
	Input json.RawMessage `json:"input"`
}

type ClientDualClaimsV2 struct {
	Version           int                        `json:"version"`
	KeyID             string                     `json:"key_id"`
	Scope             ClientDualScope            `json:"scope"`
	RequestID         string                     `json:"request_id"`
	CommonInputSHA256 string                     `json:"common_input_sha256"`
	NativeCandidates  []ClientDualCandidateClaim `json:"native_candidates"`
	RequireDomain     string                     `json:"require_domain,omitempty"`
	NonInputSHA256    string                     `json:"non_input_sha256"`
	Method            string                     `json:"method"`
	Path              string                     `json:"path"`
	IdentityNonce     string                     `json:"identity_nonce"`
	IssuedAt          int64                      `json:"issued_at"`
	ExpiresAt         int64                      `json:"expires_at"`
}

type clientDualEnvelopeV2 struct {
	Token            string                     `json:"token"`
	NativeCandidates []ClientDualCandidateInput `json:"native_candidates"`
}

type PreparedClientDualRequestV2 struct {
	Body                  []byte
	Claims                ClientDualClaimsV2
	OfferSHA256           string
	IngressDeliverySHA256 string
}

func (PreparedClientDualRequestV2) String() string {
	return "[prepared client native alternatives v2 redacted]"
}
func (p PreparedClientDualRequestV2) GoString() string { return p.String() }
func (PreparedClientDualRequestV2) MarshalJSON() ([]byte, error) {
	return []byte(`"[prepared client native alternatives v2 redacted]"`), nil
}

// BuildClientDualRequestV2 requires both an explicitly enabled writer and
// negotiated v2 support; the writer is disabled by default. No failure permits replay.
func BuildClientDualRequestV2(c ClientDualClaimsV2, commonBody []byte, inputs []ClientDualCandidateInput, key []byte) (PreparedClientDualRequestV2, error) {
	var empty PreparedClientDualRequestV2
	fields, _, ok := clientDualResponseJSON(commonBody)
	if !ok || !clientDualReadable(fields["input"]) || len(inputs) > 2 || len(inputs) != len(c.NativeCandidates) {
		return empty, ErrClientDual
	}
	// Enforce the aggregate bound before allocating canonical candidate copies.
	total := len(commonBody)
	for _, input := range inputs {
		if len(input.Input) > MaxBodyBytes-total {
			return empty, ErrClientDual
		}
		total += len(input.Input)
	}
	c.NativeCandidates = append([]ClientDualCandidateClaim{}, c.NativeCandidates...)
	normalized := make([]ClientDualCandidateInput, 0, len(inputs))
	for i, input := range inputs {
		if input.ID != c.NativeCandidates[i].ID || !clientDualInput(input.Input) {
			return empty, ErrClientDual
		}
		raw, err := json.Marshal(input.Input)
		if err != nil {
			return empty, ErrClientDual
		}
		c.NativeCandidates[i].InputSHA256 = Digest(raw)
		normalized = append(normalized, ClientDualCandidateInput{ID: input.ID, Input: raw})
	}
	c.CommonInputSHA256, c.NonInputSHA256 = Digest(fields["input"]), clientDualNonInputDigest(fields)
	if !validClientDualClaimsV2(c, time.Unix(c.IssuedAt, 0)) {
		return empty, ErrClientDual
	}
	token, err := clientDualSign(c, clientDualOfferDomainV2, key)
	if err != nil {
		return empty, err
	}
	raw, err := json.Marshal(clientDualEnvelopeV2{Token: token, NativeCandidates: normalized})
	if err != nil {
		return empty, ErrClientDual
	}
	body, err := sjson.SetRawBytes(commonBody, ClientDualField, raw)
	if err != nil || len(body) > MaxBodyBytes {
		return empty, ErrClientDual
	}
	return PreparedClientDualRequestV2{Body: body, Claims: c, OfferSHA256: Digest([]byte(token)), IngressDeliverySHA256: Digest(body)}, nil
}

// The v1 base validation is reused without changing its wire or domain. This
// projection is internal only; it is never serialized as an authenticated offer.
func (c ClientDualClaimsV2) base() ClientDualClaims {
	return ClientDualClaims{Version: 1, KeyID: c.KeyID, Scope: c.Scope, RequestID: c.RequestID,
		CommonInputSHA256: c.CommonInputSHA256, RequireDomain: c.RequireDomain,
		NonInputSHA256: c.NonInputSHA256, Method: c.Method, Path: c.Path,
		IdentityNonce: c.IdentityNonce, IssuedAt: c.IssuedAt, ExpiresAt: c.ExpiresAt}
}

func validClientDualCandidates(c []ClientDualCandidateClaim) bool {
	if c == nil || len(c) > 2 {
		return false
	}
	previous := 0
	domains := make(map[string]bool, len(c))
	for _, candidate := range c {
		rank := 0
		switch candidate.ID {
		case "original":
			rank = 1
		case "rebind":
			rank = 2
		}
		if rank <= previous || !clientDualDigest(candidate.Domain) || !clientDualDigest(candidate.InputSHA256) || domains[candidate.Domain] {
			return false
		}
		previous, domains[candidate.Domain] = rank, true
	}
	return true
}

func validClientDualClaimsV2(c ClientDualClaimsV2, now time.Time) bool {
	return c.Version == 2 && validClientDualClaims(c.base(), now) && validClientDualCandidates(c.NativeCandidates) &&
		(c.Path != "/v1/responses/compact" || len(c.NativeCandidates) == 0)
}

type ClientDualAttestationV2 struct {
	Version                   int                   `json:"version"`
	KeyID                     string                `json:"key_id"`
	Scope                     ClientDualScope       `json:"scope"`
	RequestID                 string                `json:"request_id"`
	OfferSHA256               string                `json:"offer_sha256"`
	IngressDeliverySHA256     string                `json:"ingress_delivery_sha256"`
	PhysicalDeliverySHA256    string                `json:"physical_delivery_sha256"`
	Domain                    string                `json:"domain"`
	Model                     string                `json:"model"`
	EndpointFamily            string                `json:"endpoint_family"`
	Selected                  string                `json:"selected"`
	SelectedCandidateID       string                `json:"selected_candidate_id"`
	SelectedSourceInputSHA256 string                `json:"selected_source_input_sha256"`
	PhysicalInputSHA256       string                `json:"physical_input_sha256"`
	OutputSHA256              string                `json:"output_sha256"`
	Pool                      ClientDualPoolBinding `json:"pool"`
	IssuedAt                  int64                 `json:"issued_at"`
	ExpiresAt                 int64                 `json:"expires_at"`
}

type ClientDualAttestationExpectationV2 struct {
	ClientDualAttestationExpectation
	CommonInputSHA256 string
	NativeCandidates  []ClientDualCandidateClaim
}

func VerifyClientDualAttestationV2(token, keyID string, key []byte, expected ClientDualAttestationExpectationV2, now time.Time) (ClientDualAttestationV2, error) {
	var c ClientDualAttestationV2
	if clientDualVerify(token, clientDualReceiptDomainV2, key, &c) != nil || c.Version != 2 || c.KeyID != keyID || !clientDualTime(c.IssuedAt, c.ExpiresAt, now) || !validClientDualScope(c.Scope) || !validClientDualPool(c.Pool) ||
		!clientDualDigest(c.IngressDeliverySHA256) || !clientDualDigest(c.PhysicalDeliverySHA256) || !clientDualDigest(c.OfferSHA256) || !clientDualDigest(c.Domain) || !clientDualDigest(c.OutputSHA256) || !clientDualText(c.Model, 256) ||
		!clientDualFamily(c.EndpointFamily) ||
		c.Scope != expected.Scope || c.RequestID != expected.RequestID || c.OfferSHA256 != expected.OfferSHA256 || c.IngressDeliverySHA256 != expected.IngressDeliverySHA256 ||
		c.OutputSHA256 != expected.OutputSHA256 || c.Pool != expected.Pool || c.Pool.RequestDigest != c.IngressDeliverySHA256 ||
		!clientDualDigest(c.PhysicalInputSHA256) || !clientDualDigest(expected.CommonInputSHA256) || !validClientDualCandidates(expected.NativeCandidates) {
		return ClientDualAttestationV2{}, ErrClientDual
	}
	if c.Selected == "common" && c.SelectedCandidateID == "" && c.SelectedSourceInputSHA256 == expected.CommonInputSHA256 {
		return c, nil
	}
	if c.Selected == "native" {
		for _, candidate := range expected.NativeCandidates {
			if c.SelectedCandidateID == candidate.ID && c.Domain == candidate.Domain && c.SelectedSourceInputSHA256 == candidate.InputSHA256 {
				return c, nil
			}
		}
	}
	return ClientDualAttestationV2{}, ErrClientDual
}
